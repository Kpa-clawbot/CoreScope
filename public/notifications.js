/* Node notifications client (docs/specs/2026-10-07-node-notifications-design.md).
 * window.CSNotify: the "Notify me" toggle on the node side pane and full
 * page, and the account page's Notifications section. Inert unless
 * /api/config/client advertises userManagement.notifications (roles.js sets
 * window.MC_USER_MGMT). One GET /api/account/notifications per user, cached;
 * every change answers the full state, which replaces the cache. Every
 * dynamic value in HTML goes through escapeHtml; messages use textContent. */
(function () {
  'use strict';
  var cache = { userId: null, promise: null };

  function enabled() { return !!(window.MC_USER_MGMT && window.MC_USER_MGMT.notifications); }
  function currentUser() { return window.CSAuth ? window.CSAuth.user() : null; }

  // load resolves to the caller's state (the GET body) or null.
  function load() {
    var u = currentUser();
    if (!enabled() || !u) return Promise.resolve(null);
    if (!cache.promise || cache.userId !== u.id) {
      cache.userId = u.id;
      cache.promise = window.CSAuth.request('GET', '/api/account/notifications').then(function (r) {
        if (!r.ok) { cache.promise = null; return null; }
        return r.data;
      }, function () { cache.promise = null; return null; });
    }
    return cache.promise;
  }

  // store makes data (the answer of a change) the cached state.
  function store(data) {
    var u = currentUser();
    cache.userId = u ? u.id : null;
    cache.promise = Promise.resolve(data);
    return data;
  }

  function isWatched(data, pubkey) {
    var pk = String(pubkey || '').toLowerCase();
    return !!(data && data.watches && data.watches.some(function (w) { return w.pubkey === pk; }));
  }

  // toggleState: 'hidden' (no state), 'on', 'off' or 'full' (limit reached).
  function toggleState(data, pubkey) {
    if (!data) return 'hidden';
    if (isWatched(data, pubkey)) return 'on';
    return (data.watches || []).length >= Number(data.limits && data.limits.maxWatches) ? 'full' : 'off';
  }

  // toggleHtml: the node page's Notify me button. opts.watch draws it as
  // the account page's Watch / Watching button beside Unclaim, in the words
  // of the watched-nodes list; opts.name names the node for screen readers.
  // After a change, the button calls opts.onChange(state, slot).
  function toggleHtml(state, data, opts) {
    if (state === 'hidden') return '';
    var on = state === 'on', watch = !!(opts && opts.watch);
    var title = on ? 'You get a mail when this node goes offline, comes back or reports a low battery. Click to stop.'
                   : 'Get a mail when this node goes offline, comes back or reports a low battery.';
    var icon = watch ? (on ? 'ph-check' : 'ph-eye') : 'ph-envelope-simple';
    var label = watch ? (on ? 'Watching' : 'Watch') : (on ? 'Notifying' : 'Notify me');
    var html = '<button type="button" class="' + (watch ? 'account-btn account-btn-secondary account-btn-sm account-watch-btn' : 'btn-primary') +
      ' node-notify-btn" data-notify-toggle aria-pressed="' + (on ? 'true' : 'false') + '"' +
      (state === 'full' ? ' disabled' : '') + ' title="' + escapeHtml(title) + '"' +
      (watch && opts.name ? ' aria-label="' + escapeHtml(label + ' ' + opts.name) + '"' : '') +
      '><svg class="ph-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#' + icon + '"/></svg> ' +
      escapeHtml(label) + '</button>';
    // The account page shows the limit once above its list (opts.watch).
    if (state === 'full' && !watch) {
      html += ' <small class="node-notify-hint">' +
        escapeHtml('You watch the maximum of ' + data.limits.maxWatches + ' nodes; remove one on your account page.') + '</small>';
    }
    return html + ' <small class="node-notify-hint" data-notify-msg role="status" aria-live="polite"></small>';
  }

  function say(slot, text) {
    var m = slot.querySelector('[data-notify-msg]');
    if (m) m.textContent = text;
  }

  function render(slot, pubkey, data, opts) {
    var state = toggleState(data, pubkey);
    slot.innerHTML = toggleHtml(state, data, opts);
    var btn = slot.querySelector('[data-notify-toggle]');
    if (!btn) return;
    btn.addEventListener('click', function () {
      var on = btn.getAttribute('aria-pressed') === 'true';
      btn.disabled = true;
      var path = '/api/account/notifications/watches/' + encodeURIComponent(String(pubkey).toLowerCase());
      return window.CSAuth.request(on ? 'DELETE' : 'PUT', path).then(function (r) {
        if (!r.ok) { btn.disabled = false; say(slot, window.CSAuth.errText(r)); return; }
        render(slot, pubkey, store(r.data), opts);
        if (opts && opts.onChange) opts.onChange(r.data, slot);
      }, function () { btn.disabled = false; say(slot, 'Network error, try again.'); });
    });
  }

  // mount fills slot with the toggle for pubkey; empty when the feature is
  // off or nobody is logged in. opts as for toggleHtml.
  function mount(slot, pubkey, opts) {
    if (!slot) return Promise.resolve();
    slot.innerHTML = '';
    var ready = window.CSAuth && window.CSAuth.ready ? window.CSAuth.ready() : Promise.resolve();
    return Promise.resolve(ready).then(function () {
      if (!enabled() || !currentUser()) return;
      return load().then(function (data) { render(slot, pubkey, data, opts); });
    });
  }

  var EVENT_LABELS = {
    'node.offline': 'A watched node goes offline or comes back',
    'node.battery': 'A watched node reports a low battery or recovers',
    'foreign.new': 'A new foreign node appears (admin)',
    'observer.offline': 'An observer goes offline or comes back (admin)',
    'observer.offline.own': 'My observers go offline',
    'repeater.claim_request': 'Someone asks to help maintain a repeater I can approve requests for'
  };

  function eventLabel(e, data) {
    if (e === 'node.external') return 'A watched node gets a ' + (data.externalLabel || 'external') + ' alert or it clears';
    return EVENT_LABELS[e] || e;
  }

  function eventsHtml(data) {
    var ownOn = !!(window.MC_USER_MGMT && window.MC_USER_MGMT.observerLogins);
    return (data.availableEvents || []).filter(function (e) {
      return e !== 'observer.offline.own' || ownOn;
    }).map(function (e) {
      var id = 'notifyEv-' + e.replace(/\./g, '-');
      return '<label class="account-check" for="' + escapeHtml(id) + '"><input type="checkbox" id="' + escapeHtml(id) +
        '" data-notify-event="' + escapeHtml(e) + '"' + ((data.events || []).indexOf(e) !== -1 ? ' checked' : '') + '> ' +
        escapeHtml(eventLabel(e, data)) + '</label>';
    }).join('');
  }

  // watchesHtml lists the watched nodes; opts.isOwned(pubkey) marks the ones
  // the account claimed, linking to the account page's My nodes tab.
  function watchesHtml(data, opts) {
    var isOwned = (opts && opts.isOwned) || function () { return false; };
    if (!data.watches.length) return '<p class="account-hint">You watch no nodes yet. Use Notify me on a node page, or Watch my nodes below.</p>';
    return '<ul class="account-watches">' + data.watches.map(function (w) {
      return '<li data-pubkey="' + escapeHtml(w.pubkey) + '"><span><a href="#/nodes/' + encodeURIComponent(w.pubkey) + '">' +
        escapeHtml(w.name || w.pubkey.slice(0, 12)) + '</a>' + (w.known ? '' : ' <small>(no longer in the database)</small>') +
        (isOwned(w.pubkey) ? ' <a class="um-chip account-owned" href="#/account?tab=nodes" data-tab="nodes" title="You claimed this repeater">yours</a>' : '') + '</span>' +
        '<button type="button" class="account-btn account-btn-danger account-btn-sm" data-unwatch="' + escapeHtml(w.pubkey) + '">Remove</button></li>';
    }).join('') + '</ul>';
  }

  // pushoverHtml is the Pushover block, shown only while the instance
  // offers it: a field for the user key, or the saved key's controls.
  function pushoverHtml(data) {
    var po = data.pushover;
    if (!po) return '';
    var html = '<section class="notify-group" aria-labelledby="notifyGroupPushover"><h4 id="notifyGroupPushover">Pushover</h4>';
    if (!po.configured) {
      html += '<p class="account-hint">Get these alerts in the Pushover app too. Pushover uses the events chosen under Mail and has its own on and off.</p>';
      if (po.subscribe) {
        html += '<div class="account-actions"><button type="button" class="account-btn account-btn-primary" id="notifyPushoverConnect">Connect Pushover</button></div>' +
          '<p class="account-hint">Or paste the user key from your pushover.net dashboard:</p>';
      } else {
        html += '<p class="account-hint">Enter the user key shown on your pushover.net dashboard.</p>';
      }
      return html + '<form id="notifyPushoverForm" class="account-form" novalidate>' +
        '<label class="account-field" for="notifyPushoverKey">Pushover user key' +
        '<input type="text" id="notifyPushoverKey" autocomplete="off" spellcheck="false" maxlength="30" inputmode="text"></label>' +
        '<button type="submit" class="account-btn ' + (po.subscribe ? 'account-btn-secondary' : 'account-btn-primary') + '">Save key</button></form></section>';
    }
    return html + '<p class="account-hint">' + escapeHtml('Pushover user key ending in ' + (po.keyHint || '…') + '.') + '</p>' +
      '<label class="account-check" for="notifyPushoverEnabled"><input type="checkbox" id="notifyPushoverEnabled"' + (po.enabled ? ' checked' : '') +
      '> Send alerts to Pushover</label>' +
      '<div class="account-actions">' +
      '<button type="button" class="account-btn account-btn-secondary" id="notifyPushoverTest"' + (po.enabled ? '' : ' disabled') + '>Send test</button>' +
      '<button type="button" class="account-btn account-btn-danger" id="notifyPushoverRemove">Remove key</button></div></section>';
  }

  function sectionHtml(data, opts) {
    var lim = data.limits || {};
    return '<section class="notify-group" aria-labelledby="notifyGroupMail"><h4 id="notifyGroupMail">Mail</h4>' +
      '<form id="notifyForm" class="account-form" novalidate>' +
      '<label class="account-check" for="notifyEnabled"><input type="checkbox" id="notifyEnabled"' + (data.enabled ? ' checked' : '') + '> Send me notification mails</label>' +
      '<fieldset class="account-fieldset"><legend>Events</legend>' + eventsHtml(data) + '</fieldset>' +
      '<p class="account-hint">' + escapeHtml('At most ' + lim.perUserPerDay + ' mails per 24 hours; sent in the last 24 hours: ' + lim.mailsLast24h + '.') + '</p>' +
      '<button type="submit" class="account-btn account-btn-primary">Save</button></form></section>' +
      pushoverHtml(data) +
      '<section class="notify-group" aria-labelledby="notifyGroupWatches"><h4 id="notifyGroupWatches">' +
      escapeHtml('Watched nodes (' + data.watches.length + ' of ' + lim.maxWatches + ')') + '</h4>' +
      '<div id="notifyWatches">' + watchesHtml(data, opts) + '</div>' +
      '<button type="button" class="account-btn account-btn-secondary" id="notifyMyNodes">Watch my nodes</button></section>';
  }

  function sayIn(msgId, text, ok) { window.CSAuth.say(msgId, text, ok); }
  function failed(msgId) { return function () { sayIn(msgId, 'Network error, try again.', false); }; }

  // draw renders the section from data and binds its controls. Controls are
  // found by id: they are unique on the account page. busy guards against a
  // second request while one is in flight. opts goes to sectionHtml.
  function draw(el, msgId, data, opts) {
    var busy = false;
    function guarded(fn) {
      if (busy) return Promise.resolve();
      busy = true;
      return fn().then(function () { busy = false; }, function () { busy = false; });
    }
    el.innerHTML = sectionHtml(data, opts);
    document.getElementById('notifyForm').addEventListener('submit', function (e) {
      e.preventDefault();
      var events = (data.availableEvents || []).filter(function (ev) {
        var box = document.getElementById('notifyEv-' + ev.replace(/\./g, '-'));
        return !!(box && box.checked);
      });
      var en = document.getElementById('notifyEnabled');
      return guarded(function () {
        return window.CSAuth.request('PUT', '/api/account/notifications', { enabled: !!(en && en.checked), events: events }).then(function (r) {
          if (!r.ok) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
          draw(el, msgId, store(r.data), opts);
          sayIn(msgId, 'Saved.', true);
        }, failed(msgId));
      });
    });
    document.getElementById('notifyWatches').addEventListener('click', function (e) {
      var pk = e.target && e.target.getAttribute && e.target.getAttribute('data-unwatch');
      if (!pk) return;
      return guarded(function () {
        return window.CSAuth.request('DELETE', '/api/account/notifications/watches/' + encodeURIComponent(pk)).then(function (r) {
          if (!r.ok) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
          draw(el, msgId, store(r.data), opts);
          sayIn(msgId, 'Removed.', true);
        }, failed(msgId));
      });
    });
    if (data.pushover) bindPushover(el, msgId, data, guarded, opts);
    document.getElementById('notifyMyNodes').addEventListener('click', function () {
      return guarded(function () {
        return window.CSAuth.request('POST', '/api/account/notifications/watch-my-nodes').then(function (r) {
          if (!r.ok) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
          var d = r.data;
          draw(el, msgId, store(d.account), opts);
          sayIn(msgId, (d.added + d.already + d.skipped) === 0
            ? 'Your synced My nodes list is empty. Add nodes to My nodes on the Nodes page and turn on settings sync.'
            : 'Added ' + d.added + ', already watched ' + d.already + ', skipped ' + d.skipped + '.', true);
        }, failed(msgId));
      });
    });
  }

  function bindPushover(el, msgId, data, guarded, opts) {
    var path = '/api/account/notifications/pushover';
    function update(method, body, done) {
      return guarded(function () {
        return window.CSAuth.request(method, path, body).then(function (r) {
          if (!r.ok) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
          draw(el, msgId, store(r.data), opts);
          sayIn(msgId, done, true);
        }, failed(msgId));
      });
    }
    if (!data.pushover.configured) {
      if (data.pushover.subscribe) {
        document.getElementById('notifyPushoverConnect').addEventListener('click', function () {
          return guarded(function () {
            return window.CSAuth.request('POST', path + '/subscribe').then(function (r) {
              if (!r.ok || !r.data || !/^https:\/\//.test(r.data.url || '')) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
              window.location.assign(r.data.url);
            }, failed(msgId));
          });
        });
      }
      document.getElementById('notifyPushoverForm').addEventListener('submit', function (e) {
        e.preventDefault();
        var key = document.getElementById('notifyPushoverKey');
        var value = key ? String(key.value || '').trim() : '';
        if (!/^[A-Za-z0-9]{30}$/.test(value)) {
          sayIn(msgId, 'A Pushover user key is 30 letters and digits.', false);
          return;
        }
        return update('PUT', { userKey: value }, 'Pushover is on. Send a test to check it.');
      });
      return;
    }
    document.getElementById('notifyPushoverEnabled').addEventListener('change', function (e) {
      var on = !!e.target.checked;
      return update('PUT', { enabled: on }, on ? 'Pushover is on.' : 'Pushover is off.');
    });
    document.getElementById('notifyPushoverRemove').addEventListener('click', function () {
      return update('DELETE', undefined, 'Pushover key removed.');
    });
    document.getElementById('notifyPushoverTest').addEventListener('click', function () {
      return guarded(function () {
        return window.CSAuth.request('POST', path + '/test').then(function (r) {
          if (!r.ok) {
            sayIn(msgId, window.CSAuth.errText(r), false);
            // A rejected key is turned off on the server; show that.
            return mountSection(el, msgId, opts);
          }
          sayIn(msgId, 'Test sent. It should arrive in Pushover in a few seconds.', true);
        }, failed(msgId));
      });
    });
  }

  // The account page is opened with ?pushover=<outcome> after the
  // "Connect Pushover" round trip; say how it went, once.
  var PUSHOVER_OUTCOMES = {
    connected: ['Pushover is connected. Send a test to check it.', true],
    disconnected: ['Pushover is disconnected: you unsubscribed on pushover.net.', true],
    cancelled: ['Pushover wasn\'t connected: the subscription was cancelled on pushover.net.', false],
    expired: ['That Pushover connection link expired or was already used. Try Connect Pushover again.', false],
    signin: ['Sign in, then try Connect Pushover again.', false],
    busy: ['Too many Pushover attempts. Try again later.', false],
    failed: ['Pushover didn\'t confirm the subscription. Try again, or paste your user key.', false]
  };
  // pushoverOutcome takes a return from pushover.net out of the address:
  // [message, ok], or null. The notification section reports it; for a
  // signed-out browser the server sends it to the login page instead.
  function pushoverOutcome() {
    var hash = (window.location && window.location.hash) || '';
    var m = /[?&]pushover=([a-z]+)/.exec(hash);
    if (!m || !PUSHOVER_OUTCOMES[m[1]]) return null;
    try {
      window.history.replaceState(null, '', hash.replace(/([?&])pushover=[a-z]+&?/, '$1').replace(/[?&]$/, ''));
    } catch (_) { /* the message still shows */ }
    return PUSHOVER_OUTCOMES[m[1]];
  }

  // refreshWatches redraws only the watched-nodes list and its count from
  // the cached state, so unsaved input in the rest of the section stays.
  // Resolves to false when the section is not drawn yet. opts as for
  // watchesHtml.
  function refreshWatches(opts) {
    var list = document.getElementById('notifyWatches'), head = document.getElementById('notifyGroupWatches');
    if (!list || !head) return Promise.resolve(false);
    return load().then(function (data) {
      if (!data) return false;
      list.innerHTML = watchesHtml(data, opts);
      head.textContent = 'Watched nodes (' + data.watches.length + ' of ' + (data.limits || {}).maxWatches + ')';
      return true;
    });
  }

  // mountSection loads the caller's state (always fresh) into el; opts as
  // for watchesHtml.
  function mountSection(el, msgId, opts) {
    if (!el || !enabled() || !currentUser()) return Promise.resolve();
    var outcome = pushoverOutcome();
    return window.CSAuth.request('GET', '/api/account/notifications').then(function (r) {
      if (!r.ok) { sayIn(msgId, window.CSAuth.errText(r), false); return; }
      draw(el, msgId, store(r.data), opts);
      if (outcome) sayIn(msgId, outcome[0], outcome[1]);
    }, failed(msgId));
  }

  window.addEventListener('cs-auth-changed', function () { cache.userId = null; cache.promise = null; });

  window.CSNotify = { enabled: enabled, load: load, store: store, toggleState: toggleState, toggleHtml: toggleHtml, mount: mount,
    sectionHtml: sectionHtml, mountSection: mountSection, refreshWatches: refreshWatches, pushoverOutcome: pushoverOutcome };
})();
