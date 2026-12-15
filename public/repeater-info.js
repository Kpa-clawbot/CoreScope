/* Repeater info section on the node detail views: community-maintained
 * details (antenna height and gain, status, power, notes) plus the claim
 * button, and the pending requests to maintain it for those who review them. window.CSRepeaterInfo.mount(el, node) is inert unless the node is a
 * repeater and user management is enabled. Every dynamic value in HTML goes
 * through escapeHtml; status messages use textContent. */
(function () {
  'use strict';
  var STATUSES = ['active', 'maintenance', 'decommissioned'];
  var POWERS = ['mains', 'battery', 'solar'];

  function esc(s) { return escapeHtml(String(s)); }
  function has(v) { return v !== null && v !== undefined && v !== ''; }

  function row(label, valueHtml) {
    return '<div class="repeater-info-row"><dt>' + esc(label) + '</dt><dd>' + valueHtml + '</dd></div>';
  }

  function fmtDate(s) {
    var d = new Date(s);
    return isNaN(d.getTime()) ? String(s) : d.toLocaleDateString();
  }

  // detailRows renders the stored details as <dl> rows ('' when none).
  function detailRows(info) {
    var rows = '';
    if (has(info.heightM)) rows += row('Antenna height above ground', esc(info.heightM + ' m'));
    if (info.updatedAt) rows += row('Antenna gain', esc(Number(info.gainDbi || 0) + ' dBi'));
    if (has(info.status)) rows += row('Status', esc(info.status));
    if (has(info.power)) rows += row('Power', esc(info.power));
    if (has(info.notes)) rows += row('Notes', '<span class="repeater-info-notes">' + esc(info.notes) + '</span>');
    return rows;
  }

  function viewHtml(info, user) {
    var rows = detailRows(info);
    var claimers = info.claimers || [];
    if (claimers.length) rows += row('Maintained by', claimers.map(function (c) { return esc(c.displayName); }).join(', '));
    if (info.updatedAt) {
      rows += has(info.updatedBy)
        ? row('Last edited by', esc(info.updatedBy) + ', ' + esc(fmtDate(info.updatedAt)))
        : row('Last edited', esc(fmtDate(info.updatedAt)));
    }
    var html = rows ? '<dl class="repeater-info-list">' + rows + '</dl>' : '<p class="text-muted repeater-info-empty">No details yet.</p>';
    if (user) {
      // A request left pending after the last maintainer left: a claim now
      // lands at once, so offer it next to Withdraw.
      var orphaned = info.claimPending && !claimers.length;
      if (orphaned) {
        html += '<p class="repeater-info-pending" data-ri-pending>Your request to maintain this repeater is still pending, but nobody maintains it now, so you can claim it directly.</p>';
      } else if (info.claimPending) {
        html += '<p class="repeater-info-pending" data-ri-pending>Your request to maintain this repeater is waiting for approval.</p>';
      }
      html += '<div class="repeater-info-actions">';
      if (info.canEdit) html += '<button type="button" class="btn-primary" data-ri-edit>Edit</button> ';
      if (info.claimedByMe) html += '<button type="button" class="btn-primary" data-ri-unclaim>Unclaim</button>';
      else if (info.claimPending) {
        if (orphaned) html += '<button type="button" class="btn-primary" data-ri-claim>Claim</button> ';
        html += '<button type="button" class="btn-primary" data-ri-unclaim>Withdraw request</button>';
      }
      else if (info.claimNeedsApproval) html += '<button type="button" class="btn-primary" data-ri-claim>Request to maintain</button>';
      else html += '<button type="button" class="btn-primary" data-ri-claim>Claim</button>';
      html += '</div>' + requestsHtml(info.claimRequests);
    } else {
      html += '<p class="text-muted repeater-info-login">Log in to claim or edit this repeater.</p>';
    }
    return html + '<small class="repeater-info-msg" data-ri-msg role="status" aria-live="polite"></small>';
  }

  // requestsHtml lists the pending requests to maintain the repeater, each
  // with Approve and Decline. The API sends them only to those who may
  // review them.
  function requestsHtml(reqs) {
    if (!reqs || !reqs.length) return '';
    return '<div class="repeater-info-requests" data-ri-requests><p>Requests to maintain this repeater:</p><ul>' +
      reqs.map(function (q) {
        var id = esc(q.userId);
        return '<li>' + esc(q.displayName) + ', asked ' + esc(fmtDate(q.requestedAt)) + ' ' +
          '<button type="button" class="btn-primary" data-ri-approve="' + id + '" aria-label="Approve ' + esc(q.displayName) + '">Approve</button> ' +
          '<button type="button" class="btn-primary" data-ri-decline="' + id + '" aria-label="Decline ' + esc(q.displayName) + '">Decline</button></li>';
      }).join('') + '</ul></div>';
  }

  function options(values, current) {
    return '<option value="">\u2014</option>' + values.map(function (v) {
      return '<option value="' + v + '"' + (current === v ? ' selected' : '') + '>' + v + '</option>';
    }).join('');
  }

  // formHtml renders the edit form filled from info. theirs, when set, is
  // the record someone else saved meanwhile (a 409), shown under the form
  // so the typed values stay and can be compared with it.
  function formHtml(info, theirs) {
    var saved = '';
    if (theirs) {
      var rows = detailRows(theirs);
      saved = '<div class="repeater-info-theirs" data-ri-theirs><p>Saved meanwhile' +
        (has(theirs.updatedBy) ? ' by ' + esc(theirs.updatedBy) : '') + ':</p>' +
        (rows ? '<dl class="repeater-info-list">' + rows + '</dl>' : '<p class="text-muted">No details.</p>') + '</div>';
    }
    return '<form class="repeater-info-form" data-ri-form novalidate>' +
      '<label>Antenna height above ground (m)<input type="number" name="heightM" min="0" max="300" step="0.1" value="' + (has(info.heightM) ? esc(info.heightM) : '') + '"></label>' +
      '<label>Antenna gain (dBi)<input type="number" name="gainDbi" min="-10" max="30" step="0.1" value="' + esc(has(info.gainDbi) ? info.gainDbi : 0) + '"></label>' +
      '<label>Status<select name="status">' + options(STATUSES, info.status) + '</select></label>' +
      '<label>Power<select name="power">' + options(POWERS, info.power) + '</select></label>' +
      '<label>Notes<textarea name="notes" maxlength="500" rows="3">' + esc(info.notes || '') + '</textarea></label>' +
      saved +
      '<p class="repeater-info-notice">Your display name will be shown publicly as the last editor of this repeater.</p>' +
      '<div class="repeater-info-actions"><button type="submit" name="save" class="btn-primary" data-ri-save>Save</button> ' +
      '<button type="button" name="cancel" class="btn-primary" data-ri-cancel>Cancel</button></div>' +
      '<small class="repeater-info-msg" data-ri-msg role="status" aria-live="polite"></small></form>';
  }

  // confirmHtml asks before a claim, or before a request when the repeater's
  // claimers (or an admin) must approve it first.
  function confirmHtml(request) {
    var text = request
      ? 'This repeater already has maintainers, so your request goes to them (or an admin) for approval. Once approved, your display name will be shown publicly as a maintainer.'
      : 'Your display name will be shown publicly as a maintainer of this repeater.';
    return '<div class="repeater-info-confirm"><p>' + esc(text) + '</p>' +
      '<div class="repeater-info-actions"><button type="button" class="btn-primary" data-ri-confirm>' + (request ? 'Send request' : 'Confirm') + '</button> ' +
      '<button type="button" class="btn-primary" data-ri-cancel>Cancel</button></div>' +
      '<small class="repeater-info-msg" data-ri-msg role="status" aria-live="polite"></small></div>';
  }

  function readForm(root) {
    function val(n) { var c = root.querySelector('[name="' + n + '"]'); return c ? String(c.value) : ''; }
    var h = val('heightM').trim();
    var g = val('gainDbi').trim();
    return {
      heightM: h === '' ? null : Number(h),
      gainDbi: g === '' ? 0 : Number(g),
      status: val('status'),
      power: val('power'),
      notes: val('notes')
    };
  }

  // formError returns why the height or gain input cannot be sent, or ''.
  // An empty height is "unknown" and fine; a gain left empty means 0.
  function formError(root) {
    function bad(n, empty) {
      var c = root.querySelector('[name="' + n + '"]');
      if (!c) return false;
      if (c.validity && c.validity.badInput) return true;
      var v = String(c.value).trim();
      return v === '' ? !empty : !isFinite(Number(v));
    }
    if (bad('heightM', true)) return 'Antenna height must be a number.';
    if (bad('gainDbi', true)) return 'Antenna gain must be a number.';
    return '';
  }

  // drafts keeps an open edit form per section slot (element id) across a
  // re-render of the node page, which mounts a fresh element (theme-refresh
  // does that). At most one entry per slot; any navigation drops them all.
  var drafts = {};
  function currentUserId() {
    var user = window.CSAuth && window.CSAuth.user();
    return user && Number.isSafeInteger(user.id) && user.id > 0 ? user.id : null;
  }

  if (window.addEventListener) {
    window.addEventListener('hashchange', function () { drafts = {}; });
    window.addEventListener('cs-auth-changed', function () {
      var id = currentUserId();
      Object.keys(drafts).forEach(function (slot) {
        var draft = drafts[slot];
        if (!draft.expired && id !== null && draft.userId === id) return;
        var el = document.getElementById(slot);
        // A 401 clears the user before the Save promise settles. Only a
        // signed-out redraw on this page may show the draft for copying.
        if (window.CSAuth.user() === null) {
          draft.expired = true;
          clearFocus(slot);
          lockDraft(el);
          return;
        }
        delete drafts[slot];
        // Recheck the active account's permissions before displaying the section.
        if (!el || !el.querySelector('[data-ri-form]')) return;
        var fresh = el.cloneNode(false);
        fresh.hidden = true;
        el.replaceWith(fresh);
        mount(fresh, { role: 'repeater', public_key: draft.pk });
      });
    });
  }

  function rawForm(root) {
    var out = {};
    ['heightM', 'gainDbi', 'status', 'power', 'notes'].forEach(function (n) {
      var c = root.querySelector('[name="' + n + '"]');
      out[n] = c ? String(c.value) : '';
    });
    return out;
  }

  function say(el, text) {
    var m = el.querySelector('[data-ri-msg]');
    if (m) m.textContent = text;
  }

  // Keep notes selectable after a 401, without allowing changes or resubmission.
  function lockDraft(el) {
    var form = el && el.querySelector('[data-ri-form]');
    if (!form) return;
    for (var i = 0; i < form.length; i++) {
      var control = form.elements[i];
      if (control.tagName === 'TEXTAREA' || control.tagName === 'INPUT') control.readOnly = true;
      else control.disabled = true;
    }
    say(el, 'Your session ended. Copy your changes before leaving this page, then sign in again to save them.');
  }

  function clearFocus(slot) {
    if (drafts[slot]) delete drafts[slot].focus;
  }

  // The new section may be mounted after another redraw has already removed
  // the old controls. Carry the focused field on the same node's open draft.
  function captureFocus(container, slot, pubkey) {
    var draft = drafts[slot];
    if (!draft || draft.expired || !container || !container.isConnected) return;
    if (draft.userId !== currentUserId()) { delete drafts[slot]; return; }
    if (draft.pk !== String(pubkey).toLowerCase()) { clearFocus(slot); return; }
    var field = container.ownerDocument.activeElement;
    if (!field || field === container.ownerDocument.body) return;
    var form = field.closest('[data-ri-form]');
    draft.focus = form && form.parentElement.id === slot && container.contains(form) && field.name
      ? { name: field.name, start: field.selectionStart, end: field.selectionEnd, direction: field.selectionDirection }
      : null;
  }

  function restoreFocus(el, draft) {
    if (!draft.focus || !el.isConnected) return;
    var saved = draft.focus;
    delete draft.focus;
    if (el.ownerDocument.activeElement !== el.ownerDocument.body) return;
    var field = el.querySelector('[data-ri-form]').elements.namedItem(saved.name);
    if (!field) return;
    field.focus({ preventScroll: true });
    if (saved.start != null) field.setSelectionRange(saved.start, saved.end, saved.direction);
  }

  function mount(el, node) {
    if (!el || !node || node.role !== 'repeater') return Promise.resolve();
    var auth = window.CSAuth;
    if (!auth) return Promise.resolve();
    var pk = String(node.public_key || '').toLowerCase();
    var base = '/api/repeaters/' + encodeURIComponent(pk);
    var slot = el.id || '';
    var info = null;
    var ownerId;
    // editRev is the revision the open form was loaded from, sent as
    // baseRevision so a save made meanwhile (another tab, the app) answers
    // 409 instead of being overwritten. undefined: unconditional save.
    var editRev;
    // editTheirs is the record saved meanwhile that the open form shows
    // under it after a 409, or null; a restored draft shows it again.
    var editTheirs = null;

    function keep() {
      var form = el.querySelector('[data-ri-form]');
      if (!form || ownerId === null || ownerId !== currentUserId()) return;
      var draft = drafts[slot];
      if (!draft || draft.pk !== pk || draft.userId !== ownerId) draft = drafts[slot] = { pk: pk, userId: ownerId };
      draft.values = rawForm(form);
      draft.rev = editRev;
      draft.theirs = editTheirs;
    }
    // shown is the mode on screen, or '' while nothing is (the view before
    // the GET answered).
    var shown = '';
    function show(mode, values, theirs) {
      var user = ownerId === null ? null : auth.user();
      if (mode !== 'edit') delete drafts[slot];
      if (mode === 'view' && !info) { shown = ''; el.innerHTML = ''; el.hidden = true; return; }
      shown = mode;
      editTheirs = mode === 'edit' && theirs ? theirs : null;
      el.innerHTML = '<h4>Repeater info</h4>' +
        (mode === 'edit' ? formHtml(values || info, theirs) : mode === 'confirm' ? confirmHtml(!!(info && info.claimNeedsApproval)) : viewHtml(info, user));
      if (mode === 'edit' && !values) {
        editRev = info && typeof info.revision === 'number' ? info.revision : undefined;
        keep();
      }
    }
    var busy = false;
    function send(btn, method, path, body, done) {
      if (busy) return Promise.resolve();
      busy = true;
      if (btn) btn.disabled = true;
      function settle() { busy = false; if (btn && ownerId === currentUserId()) btn.disabled = false; }
      return auth.request(method, path, body).then(function (r) {
        settle();
        if (el.isConnected === false || ownerId !== currentUserId()) return;
        if (r.status === 409 && method === 'PUT' && r.data && typeof r.data === 'object') {
          // Someone saved since the form opened. Keep what the user typed,
          // show the stored record under it, and base the next save on the
          // stored revision, so Save then replaces it on purpose.
          var form = el.querySelector('[data-ri-form]');
          var typed = form ? rawForm(form) : null;
          info = r.data;
          if (info.canEdit) {
            editRev = typeof info.revision === 'number' ? info.revision : undefined;
            if (typed) {
              show('edit', typed, info);
              keep();
              say(el, 'Someone else saved these details while you were editing. Your changes are still in the form and their saved values are below it. Save again to replace them, or Cancel to keep theirs.');
            } else {
              show('edit');
              say(el, 'Someone else saved these details while you were editing. The form now shows the saved values; make your change again and save.');
            }
          } else {
            show('view');
            say(el, 'Someone else saved these details while you were editing, and this account can no longer edit this repeater. These are the saved values.');
          }
          return;
        }
        if (!r.ok) { say(el, auth.errText(r)); return; }
        info = r.data;
        done();
      }, function () {
        settle();
        if (ownerId === currentUserId()) say(el, 'Network error, try again.');
      });
    }

    function bind() {
      el.addEventListener('click', function (ev) {
        var t = ev.target && ev.target.closest ? ev.target.closest('button') : null;
        if (!t || busy || ownerId === null || ownerId !== currentUserId()) return;
        var back = function () { show('view'); };
        // backSay returns to the view with a status message.
        var backSay = function (text) { return function () { show('view'); say(el, text); }; };
        if (t.hasAttribute('data-ri-edit')) show('edit');
        else if (t.hasAttribute('data-ri-claim')) show('confirm');
        else if (t.hasAttribute('data-ri-cancel')) show('view');
        else if (t.hasAttribute('data-ri-confirm')) {
          send(t, 'POST', base + '/claim', undefined, function () {
            show('view');
            if (info && info.claimPending) say(el, 'Request sent. You can edit this repeater once a maintainer or an admin approves it.');
          });
        } else if (t.hasAttribute('data-ri-unclaim')) {
          send(t, 'DELETE', base + '/claim', undefined, info && info.claimPending ? backSay('Request withdrawn.') : back);
        } else if (t.hasAttribute('data-ri-approve')) {
          send(t, 'POST', base + '/claim-requests/' + encodeURIComponent(t.getAttribute('data-ri-approve')) + '/approve', undefined, backSay('Request approved.'));
        } else if (t.hasAttribute('data-ri-decline')) {
          send(t, 'POST', base + '/claim-requests/' + encodeURIComponent(t.getAttribute('data-ri-decline')) + '/decline', undefined,
            backSay('Request declined. They can ask again in 7 days.'));
        }
        else if (t.hasAttribute('data-ri-save')) {
          ev.preventDefault();
          var form = el.querySelector('[data-ri-form]');
          var err = formError(form);
          if (err) { say(el, err); return; }
          var body = readForm(form);
          if (typeof editRev === 'number') body.baseRevision = editRev;
          send(t, 'PUT', base + '/info', body, back);
        }
      });
      el.addEventListener('submit', function (ev) { ev.preventDefault(); });
      el.addEventListener('input', keep);
      el.addEventListener('change', keep);
    }

    return Promise.resolve(auth.ready()).then(function () {
      if (!auth.isEnabled()) return;
      ownerId = currentUserId();
      bind();
      // An open draft comes back at once, in the same task as the re-render:
      // waiting for the GET would empty the section for a round trip.
      var d = drafts[slot];
      if (d && d.expired && d.pk === pk && auth.user() === null) {
        show('edit', d.values);
        el.hidden = false;
        lockDraft(el);
        return;
      }
      if (d && (d.expired || ownerId === null || d.userId !== ownerId)) {
        delete drafts[slot];
      } else if (d && d.pk === pk) {
        editRev = d.rev;
        show('edit', d.values, d.theirs);
        el.hidden = false;
        restoreFocus(el, d);
      }
      return auth.request('GET', base + '/info').then(function (r) {
        // A section the node page already replaced must not touch the draft
        // its successor owns.
        if (!r.ok || el.isConnected === false || ownerId !== currentUserId()) return;
        if (info) return; // a save on the early form already brought newer data
        info = r.data;
        if (shown !== 'edit' || !info.canEdit) show('view');
        el.hidden = false;
        var hash = String(window.location.hash || '');
        if (hash.indexOf('section=node-repeater-info') !== -1 && el.scrollIntoView) el.scrollIntoView();
      }, function () {});
    });
  }

  window.CSRepeaterInfo = { mount: mount, captureFocus: captureFocus, clearFocus: clearFocus, _test: { viewHtml: viewHtml, formHtml: formHtml, confirmHtml: confirmHtml, requestsHtml: requestsHtml, readForm: readForm, formError: formError } };
})();
