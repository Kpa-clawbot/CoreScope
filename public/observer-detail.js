/* === CoreScope — observer-detail.js === */
'use strict';

// Issue #1869 — every radio setting the observer reported, so a retune shows
// as a change instead of silently relabelling everything heard before it.
// Only rendered once there is more than one stretch to list. Window global
// like the banner below, so the XSS sink test can call it directly; every
// field is observer-published (MQTT status) and escaped here.
window.ObserverDetailRadioHistory = {
  render: function (history) {
    if (!Array.isArray(history) || history.length < 2) return '';
    var cell = 'padding:3px 8px';
    var radioText = function (r) {
      return window.RfParams && window.RfParams.radioText ? window.RfParams.radioText(r) : escapeHtml(r || '');
    };
    var when = function (t) {
      var d = new Date(t);
      return escapeHtml(isNaN(d.getTime()) ? String(t || '') : d.toLocaleString());
    };
    var rows = history.slice().reverse().map(function (h) {
      return '<tr><td style="' + cell + '">' + radioText(h.radio) + '</td>' +
        '<td style="' + cell + '">' + (h.radio_id ? escapeHtml(h.radio_id) : '<span class="text-muted">main</span>') + '</td>' +
        '<td style="' + cell + '">' + when(h.first_seen) + '</td>' +
        '<td style="' + cell + '">' + when(h.last_seen) + '</td></tr>';
    }).join('');
    return '<div class="node-full-card" data-testid="observer-radio-history" style="margin-bottom:20px;padding:12px">' +
      '<h4 style="margin:0 0 6px">Radio history</h4>' +
      '<table style="border-collapse:collapse;font-size:0.85em"><thead><tr>' +
      '<th style="' + cell + ';text-align:left">Setting</th><th style="' + cell + ';text-align:left">Radio</th>' +
      '<th style="' + cell + ';text-align:left">From</th><th style="' + cell + ';text-align:left">Last reported</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table>' +
      '<div class="text-muted" style="font-size:12px;margin-top:6px">Packets carry the setting the observer was on when it heard them.</div>' +
      '</div>';
  },
};

// Issue #1478 — naive-clock banner for observer detail page.
// Chart labels for the analytics timelines, from each bucket's start
// (RFC3339): hours in the viewer's local time; day buckets are UTC days, so
// they keep their UTC date (a local date would be a day off west of UTC).
// The server's own label is the fallback. A label that repeats (the window's
// partial first bucket and the current one share hour and weekday) gets its
// date; one that still repeats (the doubled hour when DST ends) gets UTC.
window.ObserverDetailBucketLabels = {
  labels: function (series, days) {
    var DOW = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
    var MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    function pad(n) { return (n < 10 ? '0' : '') + n; }
    function hm(d) { return pad(d.getHours()) + ':' + pad(d.getMinutes()); }
    function date(d) { return MON[d.getMonth()] + ' ' + pad(d.getDate()); }
    function utcDate(d) { return MON[d.getUTCMonth()] + ' ' + pad(d.getUTCDate()); }
    function utcHm(d) { return utcDate(d) + ' ' + pad(d.getUTCHours()) + ':' + pad(d.getUTCMinutes()) + ' UTC'; }
    var dates = (series || []).map(function (b) {
      var t = b && b.bucket ? Date.parse(b.bucket) : NaN;
      return isNaN(t) ? null : new Date(t);
    });
    var out = dates.map(function (d, i) {
      if (!d) return series[i] && series[i].label != null ? String(series[i].label) : '';
      if (days <= 1) return hm(d);
      if (days <= 7) return DOW[d.getDay()] + ' ' + hm(d);
      return utcDate(d);
    });
    function count(list) {
      var seen = {};
      list.forEach(function (l) { seen[l] = (seen[l] || 0) + 1; });
      return seen;
    }
    var seen = count(out);
    var dated = out.map(function (l, i) {
      var d = dates[i];
      return seen[l] > 1 && d && days <= 7 ? date(d) + ' ' + hm(d) : l;
    });
    var again = count(dated);
    return dated.map(function (l, i) {
      return again[l] > 1 && dates[i] && days <= 7 ? utcHm(dates[i]) : l;
    });
  }
};

// Exposed as a window global so a jsdom-style test can call it directly.
// Returns the banner HTML when clock_naive is true, or "" when clean.
window.ObserverDetailNaiveBanner = {
  render: function (obs) {
    if (!obs || obs.clock_naive !== true) return '';
    var sec = Number(obs.clock_skew_seconds || 0);
    var absSec = Math.abs(sec);
    var magnitude;
    if (absSec >= 3600) {
      magnitude = (absSec / 3600).toFixed(absSec >= 36000 ? 0 : 1) + 'h';
    } else if (absSec >= 60) {
      magnitude = Math.round(absSec / 60) + 'm';
    } else {
      magnitude = absSec + 's';
    }
    var dir = sec < 0 ? 'behind' : 'ahead of';
    var count = Number(obs.clock_skew_count_24h || 0);
    var lastAt = obs.clock_last_naive_at ? new Date(obs.clock_last_naive_at).toLocaleString() : '';
    // The ingestor counts the events of one UTC day: the day of the last one.
    var day = obs.clock_last_naive_at ? String(obs.clock_last_naive_at).slice(0, 10) : '';
    // Neutral inline notice (toned down from the original alert card per #1478 follow-up).
    // clock_naive / clamped kept in code comments only — not shown to operators.
    return '<div class="obs-clock-naive-banner" role="note" style="'
      + 'padding:6px 10px;margin-bottom:12px;font-size:13px;line-height:1.4;'
      + 'color:var(--text-muted, #666)">'
      + 'Observer clock is currently <strong>' + magnitude + ' ' + dir + ' UTC</strong>; '
      + 'rxTime is normalized to ingest time.'
      + (count > 0 ? ' (' + count + ' occurrence' + (count === 1 ? '' : 's') + (day ? ' on ' + day + ' UTC' : '') + ')' : '')
      + ' <details style="display:inline;font-size:12px"><summary>How to fix</summary>'
      + '<span style="display:block;margin-top:4px">'
      + 'Set the observer host clock to UTC, or emit Z-suffixed '
      + '(<code>datetime.now(timezone.utc).isoformat()</code>) or offset-aware timestamps. '
      + 'If your observer build is older, upgrading to the latest release usually fixes this — '
      + 'newer builds emit offset-aware timestamps by default. '
      + 'This notice clears automatically after 24 hours with no new events.'
      + '</span></details>'
      + '</div>';
  },
};

(function () {
  const CHART_COLORS = ['#4a9eff', '#ff6b6b', '#51cf66', '#fcc419', '#cc5de8', '#20c997', '#ff922b', '#845ef7', '#f06595', '#339af0'];

  let charts = [];
  let currentDays = 7;
  let currentId = null;
  let detailGeneration = 0;

  function destroyCharts() {
    charts.forEach(c => { try { c.destroy(); } catch {} });
    charts = [];
  }

  function chartDefaults() {
    const style = getComputedStyle(document.documentElement);
    Chart.defaults.color = style.getPropertyValue('--text-muted').trim() || '#6b7280';
    Chart.defaults.borderColor = style.getPropertyValue('--border').trim() || '#e2e5ea';
  }

  function formatDuration(secs) {
    if (!secs) return '—';
    const d = Math.floor(secs / 86400);
    const h = Math.floor((secs % 86400) / 3600);
    const m = Math.floor((secs % 3600) / 60);
    if (d > 0) return d + 'd ' + h + 'h';
    if (h > 0) return h + 'h ' + m + 'm';
    return m + 'm';
  }

  function init(app, routeParam) {
    currentDays = 7;
    currentId = routeParam;
    if (!currentId) {
      app.innerHTML = '<div class="text-center text-muted" style="padding:40px">No observer ID specified.</div>';
      return;
    }

    app.innerHTML = `
      <div class="observer-detail-page" style="padding:16px">
        <div class="page-header" style="display:flex;align-items:center;gap:12px;margin-bottom:16px">
          <a href="#/observers" class="btn-icon" title="Back to Observers" aria-label="Back">←</a>
          <h2 style="margin:0" id="obsTitle">Observer Detail</h2>
          <a href="#/nodes/${encodeURIComponent(currentId.toLowerCase())}" class="btn-secondary" title="View this pubkey as a node" style="text-decoration:none;font-size:12px;padding:4px 10px">View node detail →</a>
          <div style="margin-left:auto;display:flex;gap:8px;align-items:center;flex-wrap:wrap;max-width:100%">
            <span class="compare-with-group">
              <label class="sr-only" for="obsCompareWithPicker">Compare with another observer</label>
              <select id="obsCompareWithPicker" data-action="compare-with-picker"
                      aria-label="Compare with another observer"
                      title="Pick another observer to compare against"
                      class="time-range-select">
                <option value="">Compare with…</option>
              </select>
              <button type="button" data-action="compare-with-go" class="btn-secondary" disabled aria-disabled="true"
                      title="Open side-by-side comparison">
                <svg class="ph-icon" aria-hidden="true" focusable="false"><use href="/icons/phosphor-sprite.svg#ph-magnifying-glass"></use></svg><span>Compare</span>
              </button>
            </span>
            <select id="obsDaysSelect" class="time-range-select" aria-label="Time range">
              <option value="1">24 Hours</option>
              <option value="3">3 Days</option>
              <option value="7" selected>7 Days</option>
              <option value="30">30 Days</option>
            </select>
          </div>
        </div>
        <div id="obsDetailContent"><div class="text-center text-muted" style="padding:40px">Loading…</div></div>
      </div>`;

    if (window.limitWindowsToRetention) window.limitWindowsToRetention(document.getElementById('obsDaysSelect'), v => v * 24);
    document.getElementById('obsDaysSelect').addEventListener('change', function (e) {
      currentDays = parseInt(e.target.value);
      loadDetail();
    });

    // #1640 — "Compare with…" picker. Fetches the observer list once,
    // populates options excluding the current observer, enables the
    // Compare button only when a target is selected.
    populateCompareWithPicker(currentId);
    var picker = document.getElementById('obsCompareWithPicker');
    var goBtn = document.querySelector('[data-action="compare-with-go"]');
    if (picker && goBtn) {
      picker.addEventListener('change', function () {
        var enabled = !!picker.value;
        goBtn.disabled = !enabled;
        goBtn.setAttribute('aria-disabled', enabled ? 'false' : 'true');
      });
      goBtn.addEventListener('click', function () {
        if (!picker.value || !currentId) return;
        location.hash = '#/compare?a=' + encodeURIComponent(currentId) +
                        '&b=' + encodeURIComponent(picker.value);
      });
    }

    loadDetail();
  }

  function destroy() {
    detailGeneration++;
    destroyCharts();
    currentId = null;
  }

  async function loadDetail() {
    const generation = ++detailGeneration;
    const observerId = currentId;
    const days = currentDays;
    try {
      destroyCharts();
      // Start all requests together, but only identity gates the first render.
      // Capture analytics errors immediately, even if identity is still pending.
      const observerRequest = api('/observers/' + encodeURIComponent(observerId));
      const analyticsRequest = api('/observers/' + encodeURIComponent(observerId) + '/analytics?days=' + days)
        .then(data => ({ data }), error => ({ error }));
      const skewRequest = api('/observers/clock-skew', { ttl: 30000 }).catch(function() { return []; });
      const obs = await observerRequest;
      // Only the latest load of the current visit owns the detail view.
      if (generation !== detailGeneration) return;
      renderDetail(obs);
      analyticsRequest.then(result => {
        if (generation !== detailGeneration) return;
        const el = document.getElementById('obsAnalytics');
        if (!el) return;
        try {
          if (result.error) throw result.error;
          renderAnalytics(result.data);
        } catch (error) {
          destroyCharts();
          el.innerHTML = '<div class="text-muted" role="status"></div>';
          el.firstChild.textContent = 'Error: ' + error.message;
        }
        el.setAttribute('aria-busy', 'false');
      });
      skewRequest.then(obsSkewArr => {
        if (generation !== detailGeneration) return;
        // Preserve the last matching calibration from the bulk response.
        var obsSkew = null;
        (Array.isArray(obsSkewArr) ? obsSkewArr : []).forEach(function(s) {
          if (s && s.observerID === observerId) obsSkew = s;
        });
        renderClockOffset(obsSkew);
      }).catch(() => {
        if (generation !== detailGeneration) return;
        renderClockOffset(null);
      });
    } catch (e) {
      if (generation !== detailGeneration) return;
      // SECURITY (OBS-2, PR #1539): use textContent for error messages.
      // Error.message is JS-controlled and shouldn't normally carry attacker
      // strings, but textContent is a one-line defense against an upstream
      // bug that surfaces user-supplied input via thrown errors.
      const errEl = document.getElementById('obsDetailContent');
      if (errEl) {
        errEl.innerHTML = '<div class="text-muted" style="padding:40px"></div>';
        errEl.firstChild.textContent = 'Error: ' + e.message;
      }
    }
  }

  function renderDetail(obs) {
    const el = document.getElementById('obsDetailContent');
    if (!el) return;

    const title = document.getElementById('obsTitle');
    if (title) title.textContent = obs.name || obs.id.substring(0, 16) + '…';

    // SECURITY (OBS-1, post-#1537 sweep): every MQTT-controlled string from
    // the observer's `status` topic (extractObserverMeta) must be escaped at
    // the render sink. Use the global 5-char OWASP escapeHtml from app.js.
    // Hard-fail if the helper is missing — never identity-passthrough
    // (see #1537: map.js safeEsc identity-fallback bug).
    if (typeof escapeHtml !== 'function') {
      throw new Error('observer-detail.js: global escapeHtml missing — refusing to render unescaped MQTT-controlled input');
    }

    // Parse radio string. obs.radio is observer-published — split parts must
    // be escaped before being injected into HTML.
    let radioHtml = '—';
    if (obs.radio) {
      const rp = String(obs.radio).split(',');
      radioHtml = escapeHtml(rp[0] || '?') + ' MHz · SF' + escapeHtml(rp[2] || '?')
        + ' · BW' + escapeHtml(rp[1] || '?') + ' · CR' + escapeHtml(rp[3] || '?');
    }

    // Health status — Issue #1552: thresholds are operator-configurable via
    // window.HEALTH_THRESHOLDS.observerOnlineMs / observerStaleMs (defaults
    // 60 min / 1440 min (24h), matching node thresholds — #1552).
    const ago = obs.last_seen ? Date.now() - new Date(obs.last_seen).getTime() : Infinity;
    const _obsOnlineMs = (HEALTH_THRESHOLDS && HEALTH_THRESHOLDS.observerOnlineMs) || 3600000;
    const _obsStaleMs = (HEALTH_THRESHOLDS && HEALTH_THRESHOLDS.observerStaleMs) || 86400000;
    const statusCls = ago < _obsOnlineMs ? 'health-green' : ago < _obsStaleMs ? 'health-yellow' : 'health-red';
    const statusLabel = ago < _obsOnlineMs ? 'Online' : ago < _obsStaleMs ? 'Stale' : 'Offline';

    el.innerHTML = `
      ${window.ObserverDetailNaiveBanner.render(obs)}
      <div class="obs-info-grid" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:12px;margin-bottom:20px">
        <div class="stat-card">
          <div class="stat-label">Status</div>
          <div class="stat-value"><span class="health-dot ${statusCls}"><svg class="ph-icon" aria-hidden="true" focusable="false"><use href="/icons/phosphor-sprite.svg#ph-circle-fill"></use></svg></span> ${statusLabel}</div>
        </div>
        <div class="stat-card" data-testid="obs-detail-role">
          <div class="stat-label" title="Firmware role from the observer's last status message that named one">Role</div>
          <div class="stat-value">${obs.role ? escapeHtml(observerRoleLabel(obs.role)) : '<span class="text-muted">Unknown</span>'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Relay</div>
          <div class="stat-value">${obs.can_relay === false ? '<span class="badge-listener" title="Firmware reported repeat:off — excluded from path-hop disambiguator (#1290)">listener</span>' : (obs.can_relay === true ? '<span class="badge-repeater" title="Firmware reported repeat:on — eligible as a path hop">repeater</span>' : '<span class="text-muted" title="No repeat field received yet — unknown until firmware publishes a /status">—</span>')}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Region</div>
          <div class="stat-value">${obs.iata ? '<span class="badge-region">' + escapeHtml(obs.iata) + '</span>' : '—'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Model</div>
          <div class="stat-value">${escapeHtml(obs.model || '—')}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Firmware</div>
          <div class="stat-value" style="font-size:0.8em;word-break:break-all">${escapeHtml(obs.firmware || '—')}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Client</div>
          <div class="stat-value" style="font-size:0.8em;word-break:break-all">${escapeHtml(obs.client_version || '—')}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Radio</div>
          <div class="stat-value" style="font-size:0.85em">${radioHtml}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Battery</div>
          <!-- SECURITY (OBS-2, PR #1539): Number() coercion is defense-in-depth.
               Backend extractObserverMeta types this *int (cmd/ingestor), so a
               malicious string SHOULD never reach here. If the API contract
               loosens in the future (e.g. interface{}), Number() strips any
               XSS payload to NaN, which renders as '—'. Same for uptime_secs
               and noise_floor below. Do NOT remove without auditing the
               backend type contract. -->
          <div class="stat-value">${Number.isFinite(Number(obs.battery_mv)) && Number(obs.battery_mv) ? Number(obs.battery_mv) + ' mV' : '—'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label" title="Device uptime from its last status message">Uptime</div>
          <div class="stat-value">${formatDuration(Number.isFinite(Number(obs.uptime_secs)) ? Number(obs.uptime_secs) : 0)}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Noise Floor</div>
          <div class="stat-value">${obs.noise_floor != null && Number.isFinite(Number(obs.noise_floor)) ? Number(obs.noise_floor) + ' dBm' : '—'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Total Packets</div>
          <div class="stat-value">${(obs.packet_count || 0).toLocaleString()}</div>
          <div class="text-muted" style="font-size:12px;margin-top:4px">CoreScope’s running count of packet reports, independent of the selected window.</div>
        </div>
        <div class="stat-card">
          <div class="stat-label" title="Reports in the last hour: a packet heard over two paths counts twice, and the observer's own transmissions count too">Reports/Hour</div>
          <div class="stat-value">${(obs.packetsLastHour || 0).toLocaleString()}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">First Seen</div>
          <div class="stat-value" style="font-size:0.85em">${obs.first_seen ? new Date(obs.first_seen).toLocaleDateString() : '—'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label" title="Last message of any kind from this observer: a status message or a packet">Last Message</div>
          <div class="stat-value" style="font-size:0.85em">${obs.last_seen ? timeAgo(obs.last_seen) + '<br><span style="font-size:0.8em;color:var(--text-muted)">' + new Date(obs.last_seen).toLocaleString() + '</span>' : '—'}</div>
        </div>
        <div class="stat-card" data-testid="obs-stat-neighbors-report">
          <div class="stat-label">Neighbors Report</div>
          <div class="stat-value" style="font-size:0.85em">${obs.neighbors_report_at && window.ObserverNeighbors ? window.ObserverNeighbors.since(obs.neighbors_report_at, Date.now()) : '<span style="color:var(--text-muted)">never</span>'}</div>
        </div>
        <div class="stat-card" data-testid="obs-stat-neighbors-count">
          <div class="stat-label">Neighbors</div>
          <div class="stat-value">${obs.neighbors_count != null && isFinite(Number(obs.neighbors_count)) ? Number(obs.neighbors_count) : '—'}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">Last Packet Observation</div>
          <div class="stat-value" style="font-size:0.85em">${obs.last_packet_at ? timeAgo(obs.last_packet_at) + '<br><span style="font-size:0.8em;color:var(--text-muted)">' + new Date(obs.last_packet_at).toLocaleString() + '</span>' : '<span style="color:var(--text-muted)">never</span>'}</div>
        </div>
      </div>
      <div class="mono" style="font-size:0.75em;color:var(--text-muted);margin-bottom:20px;word-break:break-all">
        ID: ${escapeHtml(obs.id)}
      </div>
      <div id="obsClockOffset" aria-busy="true"><div class="text-muted" role="status" style="margin-bottom:20px">Loading clock calibration…</div></div>
      ${window.ObserverDetailRadioHistory ? window.ObserverDetailRadioHistory.render(obs.radio_history) : ''}
      ${window.ObserverNeighbors ? window.ObserverNeighbors.detailHtml(obs.neighbor_report, Date.now()) : ''}
      <div id="obsAnalytics" aria-busy="true"><div class="text-muted" role="status">Loading analytics…</div></div>`;
  }

  function renderClockOffset(obsSkew) {
    const el = document.getElementById('obsClockOffset');
    if (!el) return;
    el.innerHTML = obsSkew && obsSkew.samples > 0 ? `
      <div class="node-full-card skew-detail-section" style="margin-bottom:20px;padding:12px">
        <h4 style="margin:0 0 6px"><svg class="ph-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#ph-clock"/></svg> Clock Offset</h4>
        <div style="display:flex;align-items:center;gap:12px;flex-wrap:wrap">
          <span style="font-size:18px;font-weight:700;font-family:var(--mono)">${formatSkew(obsSkew.offsetSec)}</span>
          ${renderSkewBadge(observerSkewSeverity(obsSkew.offsetSec), obsSkew.offsetSec)}
          <span class="text-muted" style="font-size:12px">${obsSkew.samples} sample${obsSkew.samples !== 1 ? 's' : ''}</span>
        </div>
        <div style="font-size:12px;color:var(--text-muted);margin-top:8px;max-width:600px">
          <strong>How this is computed:</strong> when this observer and another observer see the same packet, we compare their receive timestamps. The median deviation across all multi-observer packets is this observer's offset.
        </div>
      </div>` : '';
    el.setAttribute('aria-busy', 'false');
  }

  function renderDirectionCounts(reports) {
    // Older servers have no breakdown. Never infer totals from the 20 recent rows.
    if (!reports) return '';
    const counts = [reports.rx, reports.tx, reports.unknown].map(value =>
      typeof value === 'string' && value.trim() ? Number(value) : value);
    if (!counts.every(n => Number.isSafeInteger(n) && n >= 0)) return '';
    const [rx, tx, unknown] = counts;
    const summary = `<div class="text-muted" id="obsDirectionCounts" style="font-size:12px;margin-bottom:8px">Retained reports in the selected window · Received (RX) ${rx.toLocaleString()} · Transmitted (TX) ${tx.toLocaleString()} · Unknown ${unknown.toLocaleString()}</div>`;
    if (!window.ObserverAirtime) return summary;
    const ratio = rx > 0 ? window.ObserverAirtime.format(100 * tx / rx) : '— (no RX reports)';
    return summary + `<div class="text-muted" id="obsDirectionRatio" style="font-size:12px;margin-bottom:8px;overflow-wrap:anywhere"
      title="Transmitted reports divided by received reports in this window. These counts cannot confirm repeats or delivery.">TX / RX report ratio ${escapeHtml(ratio)}</div>`;
  }

  function renderAnalytics(analytics) {
    const el = document.getElementById('obsAnalytics');
    if (!el) return;
    // The timeline includes transmissions. Only the histogram counts received
    // SNR readings, including those at 0 dB.
    const readings = analytics.snrDistribution?.reduce((sum, band) => sum + Number(band.count), 0);
    let summary = 'SNR readings unavailable.';
    if (readings > 0) {
      summary = readings.toLocaleString() + (readings === 1 ? ' SNR reading' : ' SNR readings');
    } else if (readings === 0 && analytics.timeline) {
      summary = analytics.timeline.some(bucket => bucket.count > 0)
        ? 'No SNR readings for the reports in this period.'
        : 'No reports in this period.';
    }
    chartDefaults();
    el.innerHTML = `
      <div class="obs-charts" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,400px),1fr));gap:16px">
        <div class="chart-card" style="padding:12px">
          <h3 style="margin:0 0 8px;font-size:0.95em">Reports Over Time</h3>
          ${renderDirectionCounts(analytics.reportsByDirection)}
          <canvas id="obsTimeChart" role="img" aria-label="Reports over time chart"></canvas>
        </div>
        <div class="chart-card" style="padding:12px">
          <h3 style="margin:0 0 8px;font-size:0.95em">Packet Types</h3>
          <div style="max-width:280px;aspect-ratio:1;margin:0 auto"><canvas id="obsTypeChart" role="img" aria-label="Packet types chart"></canvas></div>
        </div>
        <div class="chart-card" style="padding:12px">
          <h3 style="margin:0 0 4px;font-size:0.95em">Unique Nodes Heard</h3>
          <div class="text-muted" style="font-size:12px;margin-bottom:8px">Heard directly, as in a node's Heard By: the last relay when its hash is at least 2 bytes and names one node, or an advert's sender with no hops.</div>
          <canvas id="obsNodesChart" role="img" aria-label="Unique nodes heard chart"></canvas>
        </div>
        <div class="chart-card" style="padding:12px">
          <h3 style="margin:0 0 8px;font-size:0.95em">SNR Distribution</h3>
          <p class="text-muted mb-8" id="obsSnrSummary">${summary}</p>
          <canvas id="obsSnrChart" role="img" aria-label="SNR distribution chart"
            ${readings > 0 ? 'aria-describedby="obsSnrSummary"' : 'aria-hidden="true"'}></canvas>
        </div>
      </div>
      <div style="margin-top:20px">
        <h3 style="font-size:0.95em">Recent Packets</h3>
        <div id="obsRecentPackets"><div class="text-muted">Loading…</div></div>
      </div>`;

    // Render charts
    if (analytics.timeline && analytics.timeline.length > 0) {
      renderTimelineChart(analytics.timeline);
    }
    if (analytics.packetTypes) {
      renderTypeChart(analytics.packetTypes);
    }
    if (analytics.nodesTimeline && analytics.nodesTimeline.length > 0) {
      renderNodesChart(analytics.nodesTimeline);
    }
    if (readings > 0) {
      renderSnrChart(analytics.snrDistribution);
    }
    if (analytics.recentPackets) {
      renderRecentPackets(analytics.recentPackets);
    }
  }

  function renderTimelineChart(timeline) {
    const ctx = document.getElementById('obsTimeChart');
    if (!ctx) return;
    const c = new Chart(ctx, {
      type: 'bar',
      data: {
        labels: window.ObserverDetailBucketLabels.labels(timeline, currentDays),
        datasets: [{
          label: 'Reports',
          data: timeline.map(t => t.count),
          backgroundColor: CHART_COLORS[0] + '80',
          borderColor: CHART_COLORS[0],
          borderWidth: 1,
        }]
      },
      options: {
        responsive: true, maintainAspectRatio: true,
        plugins: { legend: { display: false } },
        scales: {
          x: { ticks: { maxRotation: 45, autoSkip: true, maxTicksLimit: 12 } },
          y: { beginAtZero: true, ticks: { precision: 0 } }
        }
      }
    });
    charts.push(c);
  }

  function renderTypeChart(types) {
    const ctx = document.getElementById('obsTypeChart');
    if (!ctx) return;
    const labels = Object.keys(types).map(k => window.PayloadLabels.api.displayName(k));
    const values = Object.values(types);
    const c = new Chart(ctx, {
      type: 'doughnut',
      data: {
        labels: labels,
        datasets: [{ data: values, backgroundColor: CHART_COLORS.slice(0, labels.length) }]
      },
      options: {
        responsive: true, maintainAspectRatio: true,
        plugins: { legend: { position: 'bottom', labels: { boxWidth: 12 } } }
      }
    });
    charts.push(c);
  }

  function renderNodesChart(timeline) {
    const ctx = document.getElementById('obsNodesChart');
    if (!ctx) return;
    const c = new Chart(ctx, {
      type: 'line',
      data: {
        labels: window.ObserverDetailBucketLabels.labels(timeline, currentDays),
        datasets: [{
          label: 'Unique Nodes',
          data: timeline.map(t => t.count),
          borderColor: CHART_COLORS[2],
          backgroundColor: CHART_COLORS[2] + '20',
          fill: true, tension: 0.3, pointRadius: 2,
        }]
      },
      options: {
        responsive: true, maintainAspectRatio: true,
        plugins: { legend: { display: false } },
        scales: {
          x: { ticks: { maxRotation: 45, autoSkip: true, maxTicksLimit: 12 } },
          y: { beginAtZero: true, ticks: { precision: 0 } }
        }
      }
    });
    charts.push(c);
  }

  function renderSnrChart(distribution) {
    const ctx = document.getElementById('obsSnrChart');
    if (!ctx) return;
    const c = new Chart(ctx, {
      type: 'bar',
      data: {
        labels: distribution.map(d => d.range),
        datasets: [{
          label: 'Packets',
          data: distribution.map(d => d.count),
          backgroundColor: CHART_COLORS[3] + '80',
          borderColor: CHART_COLORS[3],
          borderWidth: 1,
        }]
      },
      options: {
        responsive: true, maintainAspectRatio: true,
        plugins: { legend: { display: false } },
        scales: {
          x: { title: { display: true, text: 'SNR (dB)' } },
          y: { beginAtZero: true, ticks: { precision: 0 } }
        }
      }
    });
    charts.push(c);
  }

  function renderRecentPackets(packets) {
    const el = document.getElementById('obsRecentPackets');
    if (!el || !packets.length) { if (el) el.innerHTML = '<div class="text-muted">No recent packets.</div>'; return; }
    el.innerHTML = `<table class="data-table" style="font-size:0.85em">
      <thead><tr><th scope="col">Time</th><th scope="col">Type</th><th scope="col">Hash</th><th scope="col">SNR</th><th scope="col">RSSI</th><th scope="col">Hops</th></tr></thead>
      <tbody>${packets.map(p => {
        const direction = String(p.direction || '').trim().toLowerCase();
        const tx = direction === 'tx';
        const label = tx ? '<abbr title="Transmitted by this observer">TX</abbr>'
          : direction === 'rx' ? '<abbr title="Received by this observer">RX</abbr>'
          : '<abbr title="Direction unknown">?</abbr>';
        const rawHops = typeof p.path_json === 'string' ? JSON.parse(p.path_json) : (p.path_json || []);
        // #1689 r1 (adv #3): honor the customizer "hide 1-byte path hops"
        // toggle for the hops-count column. Counting raw hops here was
        // missed by the original PR; operators expect the count to match
        // what's displayed everywhere else when the toggle is ON.
        const hops = (typeof window !== 'undefined' && window.MC_filterPathHops)
          ? window.MC_filterPathHops(rawHops)
          : rawHops;
        const typeName = window.PayloadLabels.api.displayName(p.payload_type);
        return `<tr style="cursor:pointer" tabindex="0" role="row" data-action="navigate" data-value="#/packets/${p.hash || p.id}">
          <td>${timeAgo(p.timestamp)}</td>
          <td>${typeName}<br>${label}</td>
          <td class="mono" style="font-size:0.85em">${(p.hash || '').substring(0, 10)}</td>
          <td>${!tx && p.snr != null ? Number(p.snr).toFixed(1) : '—'}</td>
          <td>${!tx && p.rssi != null ? p.rssi : '—'}</td>
          <td>${hops.length}</td>
        </tr>`;
      }).join('')}</tbody>
    </table>`;

    // SECURITY (PR #1539, djb finding): inline onclick= is a CSP blocker and
    // an XSS-amplification path if data ever sneaks in. Replaced with a
    // single delegated click listener that reads data-value. The keydown
    // listener below already followed this pattern for #209.
    el.addEventListener('click', function (e) {
      var row = e.target.closest('tr[data-action="navigate"]');
      if (!row) return;
      location.hash = row.dataset.value;
    });

    // #209 — Keyboard accessibility for recent packet rows
    el.addEventListener('keydown', function (e) {
      var row = e.target.closest('tr[data-action="navigate"]');
      if (!row) return;
      if (e.key !== 'Enter' && e.key !== ' ') return;
      e.preventDefault();
      location.hash = row.dataset.value;
    });
  }

  // #1640 — populate the "Compare with…" dropdown with all other observers.
  // Uses the same /observers list endpoint the observers page already caches,
  // so this should hit the in-memory cache in the common case.
  async function populateCompareWithPicker(thisId) {
    var picker = document.getElementById('obsCompareWithPicker');
    if (!picker) return;
    try {
      var data = await api('/observers', { ttl: (window.CLIENT_TTL && window.CLIENT_TTL.observers) || 120000 });
      var list = (data && data.observers ? data.observers : [])
        .filter(function (o) { return String(o.id) !== String(thisId); })
        .sort(function (a, b) { return (a.name || a.id).localeCompare(b.name || b.id); });
      var opts = ['<option value="">Compare with\u2026</option>'];
      for (var i = 0; i < list.length; i++) {
        var o = list[i];
        var label = (o.name || o.id) + (o.iata ? ' (' + o.iata + ')' : '');
        opts.push('<option value="' + escapeHtml(o.id) + '">' + escapeHtml(label) + '</option>');
      }
      picker.innerHTML = opts.join('');
    } catch (e) {
      // Leave the placeholder option in place; user can still navigate via
      // the observers page Compare button.
    }
  }

  registerPage('observer-detail', { init, destroy });
})();
