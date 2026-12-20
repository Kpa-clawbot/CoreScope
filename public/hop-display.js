/* === CoreScope — hop-display.js === */
/* Shared hop rendering with conflict info for all pages */
'use strict';

window.HopDisplay = (function() {
  function escapeHtml(s) {
    return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;').replace(/'/g,'&#39;');
  }

  // Dismiss any open conflict popover
  function dismissPopover() {
    const old = document.querySelector('.hop-conflict-popover');
    if (old) old.remove();
  }

  // Global click handler to dismiss popovers
  let _listenerAttached = false;
  function ensureGlobalListener() {
    if (_listenerAttached) return;
    _listenerAttached = true;
    document.addEventListener('click', (e) => {
      if (!e.target.closest('.hop-conflict-popover') && !e.target.closest('.hop-conflict-btn')) {
        dismissPopover();
      }
    });
  }

  function showConflictPopover(btn, h, candidates) {
    dismissPopover();
    ensureGlobalListener();

    let html = `<div class="hop-conflict-header">${escapeHtml(h)} — ${plural(candidates.length, 'candidate')}</div>`;
    html += '<div class="hop-conflict-list">';
    for (const c of candidates) {
      const name = escapeHtml(c.name || c.pubkey?.slice(0, 16) || '?');
      // Only the detail view ranks the candidates (HopResolver.inferPath).
      const metric = c.usedAt != null ? 'hop ' + c.usedAt : c.located === false ? 'no GPS'
        : c.confidence != null ? Math.round(c.confidence * 100) + '%' : '';
      const dist = metric ? `<span class="hop-conflict-dist">${metric}</span>` : '';
      const pk = c.pubkey ? c.pubkey.slice(0, 12) + '…' : '';
      html += `<a href="#/nodes/${encodeURIComponent(c.pubkey || '')}" class="hop-conflict-item">
        <span class="hop-conflict-name">${name}</span>
        ${dist}
        <span class="hop-conflict-pk">${pk}</span>
      </a>`;
    }
    html += '</div>';

    const popover = document.createElement('div');
    popover.className = 'hop-conflict-popover';
    popover.innerHTML = html;
    document.body.appendChild(popover);

    // Position near the button
    const rect = btn.getBoundingClientRect();
    popover.style.top = (rect.bottom + window.scrollY + 4) + 'px';
    popover.style.left = Math.max(8, Math.min(rect.left + window.scrollX - 60, window.innerWidth - 280)) + 'px';
  }

  function plural(n, word) {
    return n + ' ' + word + (n === 1 ? '' : 's');
  }

  /**
   * Render one hop: the name of its node when that is certain, else its prefix
   * with a badge to the nodes it could be.
   *
   * @param {string} h - the hop's prefix
   * @param {Object} [entry] - its HopResolver entry; without one, only the prefix
   * @param {Object} [opts] - hexMode: prefix instead of name; badge: false
   *   leaves the badge out
   */
  function renderHop(h, entry, opts) {
    opts = opts || {};
    if (!entry || !entry.pubkey) return renderUnnamedHop(h, entry, opts);
    const unreliable = entry.unreliable || false;
    const title = h + (unreliable ? ' — unreliable' : '');
    const pill = `<a class="hop hop-named${unreliable ? ' hop-unreliable' : ''} hop-link" href="#/nodes/${encodeURIComponent(entry.pubkey)}" title="${escapeHtml(title)}" data-hop-link="true">${opts.hexMode || !entry.name ? escapeHtml(h) : escapeHtml(entry.name)}</a>`;
    return withBadge(pill, unreliable && opts.badge !== false
      ? ' <button class="hop-unreliable-btn status-warn" aria-label="Unreliable name resolution" title="Unreliable name resolution — the one known node with this prefix is too far from the hops around it. The hop is probably a node missing from the list."><svg class="ph-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#ph-warning"/></svg></button>'
      : '');
  }

  function renderUnnamedHop(h, entry, opts) {
    const candidates = (entry && entry.candidates) || [];
    const n = candidates.length;
    let title = h;
    if (n > 1) title += ` — ${n} known nodes share this prefix`;
    else if (n === 1) title += ' — one known node has this prefix, but the hop may be another one';
    else if (entry && entry.candidates) title += ' — no known node has this prefix';
    const pill = `<span class="hop hop-unlisted${n ? ' hop-ambiguous' : ''}" title="${escapeHtml(title)}">${escapeHtml(h)}</span>`;
    if (!n || opts.badge === false) return pill;
    const data = escapeHtml(JSON.stringify({ h, candidates }));
    return withBadge(pill, ` <button class="hop-conflict-btn status-warn" data-conflict='${data}' title="${plural(n, 'candidate')} — click for details"><svg class="ph-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#ph-warning"/></svg>${n}</button>`);
  }

  // #2097 — a badge is a sibling of its pill, so in "A [8] → B [6]" nothing
  // said which hop the 8 belonged to. Wrapping the pair keeps them together
  // and puts the separator clearly outside. Only when there is a badge:
  // wrapping every hop would change the layout of every path for nothing.
  function withBadge(pill, badge) {
    return badge ? `<span class="hop-group">${pill}${badge}</span>` : pill;
  }

  // Capture native clicks (including Enter and Space) before enclosing rows handle them.
  if (typeof document !== 'undefined' && document.addEventListener) {
    document.addEventListener('click', (e) => {
      const btn = e.target.closest?.('button.hop-conflict-btn[data-conflict]');
      if (!btn) return;
      e.preventDefault();
      e.stopPropagation();
      _showFromBtn(btn);
    }, true);
  }

  function _showFromBtn(btn) {
    try {
      const data = JSON.parse(btn.dataset.conflict);
      showConflictPopover(btn, data.h, data.candidates);
    } catch (e) { console.error('Conflict popover error:', e); }
  }

  // #1504 — Path symbols legend (shared by Packets + Nodes pages).
  // Tufte: integrate words and graphics — small, on-data, dismissible.
  // PATH_SYMBOLS_LEGEND mirrors what renderHop() emits (prefix, yellow
  // warning+N button, bare warning button). Glyphs are
  // pre-rendered Phosphor sprite HTML so the legend visually matches the
  // actual hop chrome (#1648 M3).
  const WARN_PH = '<svg class="ph-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#ph-warning"/></svg>';
  const PATH_SYMBOLS_LEGEND = [
    { glyphHtml: '<span class="hop-unlisted">5E</span>',
      description: 'Hex prefix instead of a name \u2014 it is not certain which node this hop is. Dashed underline: known nodes have the prefix.' },
    { glyphHtml: '<span class="status-warn">' + WARN_PH + 'N</span>',
      description: 'Yellow button next to a prefix \u2014 N known nodes have it. Click for the list (in a packet\u2019s detail, with how well each fits the path).' },
    { glyphHtml: '<span class="status-warn">' + WARN_PH + '</span>',
      description: 'Warning icon alone (no number) \u2014 unreliable: the one known node with this prefix is too far from the hops around it.' },
  ];

  function renderPathSymbolsLegend() {
    const items = PATH_SYMBOLS_LEGEND.map(function(e) {
      // glyphHtml is trusted (constant strings above), description is escaped.
      return '<li><span class="path-legend-glyph">' + e.glyphHtml + '</span> — ' + escapeHtml(e.description) + '</li>';
    }).join('');
    return '<details class="path-symbols-legend"><summary>Path symbols</summary>' +
           '<ul class="path-legend-list">' + items + '</ul></details>';
  }

  return { renderHop, _showFromBtn, PATH_SYMBOLS_LEGEND, renderPathSymbolsLegend };
})();
