/* Account pages for optional user management.
 *   #/account/login | register | activate?token= | forgot | reset?token= | confirm-email?token= | check-mail
 *   #/account?tab=<tab>          : the signed-in account in tabs (TABS below): profile | devices | nodes |
 *                                 notifications | proposals | data. The old ?section=companions|repeaters|
 *                                 observers|notifications links (mails, Pushover, apps) open the tab holding
 *                                 that section and scroll to it.
 *   #/account/unsubscribe?token= : confirm turning notification mails off (link from a notification mail)
 * Every dynamic string goes through escapeHtml; messages use textContent. */
(function () {
  'use strict';

  function query() { return new URLSearchParams(location.hash.split('?')[1] || ''); }
  // takeToken reads a link token once and strips it from the address bar, so
  // it does not linger in history or a bookmark.
  function takeToken(view) {
    var token = query().get('token') || '';
    if (token) history.replaceState(null, '', '#/account/' + view);
    return token;
  }
  // Unknown names, inherited keys included, show the profile.
  function viewName(routeParam) {
    var name = routeParam || 'profile';
    return Object.prototype.hasOwnProperty.call(views, name) ? name : 'profile';
  }
  // The view the address bar shows (null when not on an account page).
  function currentView() {
    var parts = location.hash.split('?')[0].split('/');
    return parts[1] === 'account' ? viewName(parts[2]) : null;
  }
  function val(id) { var el = document.getElementById(id); return el ? el.value : ''; }

  function shell(title, inner) {
    return '<div class="account-page"><div class="account-card"><h2>' + escapeHtml(title) + '</h2>' + inner + '</div></div>';
  }
  // Inputs carry no name attribute: a native form submission (script not
  // attached) then sends no field, so a password can never reach the URL.
  function field(id, label, type, autocomplete, extra) {
    return '<label class="account-field" for="' + id + '"><span>' + escapeHtml(label) + '</span>' +
      '<input id="' + id + '" type="' + type + '" autocomplete="' + autocomplete + '" required' + (extra || '') + '></label>';
  }
  function submitBtn(label, secondary) {
    return '<button type="submit" class="account-btn ' + (secondary ? 'account-btn-secondary' : 'account-btn-primary') + '">' + escapeHtml(label) + '</button>';
  }
  function msgBox(id) { return '<p class="account-msg" id="' + (id || 'accountMsg') + '" role="status" aria-live="polite"></p>'; }
  function onSubmit(formId, fn, msgId) {
    var f = document.getElementById(formId);
    if (!f) return;
    f.addEventListener('submit', function (e) {
      e.preventDefault();
      var btn = f.querySelector('button[type="submit"]');
      if (btn) btn.disabled = true;
      Promise.resolve(fn(f)).catch(function () { CSAuth.say(msgId || 'accountMsg', 'Network error, try again.', false); })
        .then(function () { if (btn) btn.disabled = false; });
    });
  }
  // What the check-mail view shows. Module-level, never in the URL: a refresh
  // finds it empty and shows the generic text.
  var mailSent = null;
  // location.replace swaps the form's history entry, so Back skips it, and
  // fires hashchange for the router.
  function goCheckMail(kind, email) {
    mailSent = { kind: kind, email: email };
    location.replace('#/account/check-mail');
  }
  function checkMailHtml(sent) {
    var who = sent ? '<strong>' + escapeHtml(sent.email) + '</strong>' : '';
    var intro, hint = '', links;
    if (!sent) {
      intro = 'If the address can be used, we sent you a link. Check your mailbox.';
      links = '<a href="#/account/login">Log in</a>';
    } else if (sent.kind === 'forgot') {
      intro = 'If an account exists for ' + who + ', we sent a link to reset your password. It expires in 1 hour.';
      links = '<a href="#/account/login">Back to log in</a>';
    } else {
      intro = 'If ' + who + ' can be used, we sent an activation link to it. ' +
        'The link works once and expires in 48 hours. Open it and enter the password you just chose.';
      hint = 'No mail after a few minutes? Check your spam folder, or register again to get a new link.';
      links = '<a href="#/account/login">Log in</a> · <a href="#/account/register">Register again</a>';
    }
    return '<div class="account-page"><div class="account-card account-mail">' +
      '<svg class="ph-icon account-mail-icon" aria-hidden="true"><use href="/icons/phosphor-sprite.svg#ph-envelope-simple"/></svg>' +
      '<h2 class="account-mail-title" id="mailSentHeading" tabindex="-1">Check your mailbox</h2>' +
      '<p class="account-mail-intro">' + intro + '</p>' + (hint ? '<p class="account-hint">' + hint + '</p>' : '') +
      '<p class="account-links">' + links + '</p></div></div>';
  }
  function fmtDate(iso) { try { return new Date(iso).toLocaleString(); } catch (_) { return iso; } }

  // An expired or used link answers 410: offer the way to get a new one.
  function renewLinkHtml(href, label) {
    return '<p class="account-links" id="renewLink"><a href="' + escapeHtml(href) + '">' + escapeHtml(label) + '</a></p>';
  }
  function showGone(r, href, label) {
    if (r.status !== 410) return;
    var box = document.getElementById('accountMsg');
    if (box && !document.getElementById('renewLink')) box.insertAdjacentHTML('afterend', renewLinkHtml(href, label));
  }

  function notifyOn() { return !!(window.CSNotify && window.CSNotify.enabled()); }
  function proposalsOn() { return !!(window.CSProposals && window.CSProposals.enabled()); }

  // The account page's tabs; a tab with when() shows only while it is true.
  var TABS = [
    { id: 'profile', label: 'Profile' },
    { id: 'devices', label: 'Devices' },
    { id: 'nodes', label: 'My nodes' },
    { id: 'notifications', label: 'Notifications', when: notifyOn },
    { id: 'proposals', label: 'Proposals', when: proposalsOn },
    { id: 'data', label: 'Data' }
  ];
  // Links from before the tabs name a section (?section=): the tab holding it.
  var SECTION_TAB = { companions: 'devices', repeaters: 'nodes', observers: 'nodes', notifications: 'notifications' };
  function visibleTabs() { return TABS.filter(function (t) { return !t.when || t.when(); }); }

  // readTab picks the tab for an address: ?tab=, else the tab of ?section=,
  // else the first. An unknown or hidden tab falls back to the first.
  function readTab(hash) {
    var q = new URLSearchParams(String(hash || '').split('?')[1] || '');
    var want = q.get('tab') || SECTION_TAB[q.get('section')];
    var tabs = visibleTabs();
    for (var i = 0; i < tabs.length; i++) if (tabs[i].id === want) return tabs[i];
    return tabs[0];
  }

  function tabPanel(id, active, inner) {
    return '<section class="account-tab" id="accTab-' + id + '"' + (id === active ? '' : ' hidden') + '>' + inner + '</section>';
  }

  function profileHtml(u, active) {
    active = active || readTab(location.hash).id;
    // box: one section of a tab, in a bordered group headed by its h3.
    function box(heading, inner, extra) {
      return '<section class="account-group' + (extra ? ' ' + extra : '') + '">' + heading + inner + '</section>';
    }
    var panels = {
      profile:
        box('<h3>Profile</h3>', '<form id="profileForm" class="account-form" novalidate>' +
          field('profName', 'Display name', 'text', 'nickname', ' minlength="2" maxlength="32"') +
          submitBtn('Save') + msgBox('profMsg') + '</form>') +
        box('<h3>Password</h3>', '<form id="pwForm" class="account-form" novalidate>' +
          field('pwCurrent', 'Current password', 'password', 'current-password') +
          field('pwNew', 'New password', 'password', 'new-password', ' minlength="10" maxlength="128"') +
          submitBtn('Change password') + msgBox('pwMsg') + '</form>') +
        box('<h3>Email address</h3>', '<form id="emailForm" class="account-form" novalidate>' +
          field('emailNew', 'New address', 'email', 'email') +
          field('emailPw', 'Current password', 'password', 'current-password') +
          submitBtn('Change address') + msgBox('emailMsg') + '</form>'),
      devices:
        box('<h3>Devices</h3>', '<ul class="account-sessions" id="sessList"></ul>' + msgBox('sessMsg')) +
        box('<h3 id="companions">Companions</h3>', '<ul class="account-sessions" id="compList"></ul>' + msgBox('compMsg')),
      nodes:
        box('<h3 id="repeaters">My repeaters</h3>', (notifyOn() ? '<p class="account-hint" id="myRepWatchFull" hidden></p>' : '') +
          '<ul class="account-sessions" id="myRepList"></ul>' + msgBox('myRepMsg') +
          (notifyOn() ? '<p class="account-hint">Watch a repeater to get notified when it goes offline or comes back. Your watched nodes and mail, push and Pushover settings are on the ' +
            '<a href="#/account?tab=notifications" data-tab="notifications">Notifications</a> tab.</p>' : '')) +
        (observerLoginsOn() ? box('<h3 id="observers">Observer MQTT login</h3>', '<div id="obsLoginSection"></div>' + msgBox('obsLoginMsg')) : ''),
      // The tab names the section, and the section draws its own groups
      // (notifications.js), so the heading is for screen readers and the
      // ?section=notifications links only.
      notifications: '<h3 id="notifications" class="sr-only">Notifications</h3><div id="notifySection"></div>' + msgBox('notifyMsg'),
      proposals: box('<h3>My proposals</h3>', '<div id="propList"></div>' + msgBox('propMsg')),
      data:
        (window.CSSettingsSync ? box('<h3>Settings sync</h3>', '<div id="syncSection"></div>') : '') +
        box('<h3>My data</h3>',
          '<p class="account-hint">One JSON file with everything this instance stores about your account: profile, devices, synced settings, proposals, notifications, and your account and mail history. Passwords and login tokens are not included.</p>' +
          '<div class="account-actions"><a class="account-btn account-btn-secondary" id="accountExport" href="' + escapeHtml(CSApi.url('/api/account/export')) + '" download>Download my data</a></div>') +
        box('<h3>Delete account</h3>', '<form id="delForm" class="account-form" novalidate>' +
          '<p class="account-hint">This removes your account permanently. Server backups can still hold a copy for a few days until they rotate out.</p>' +
          field('delPw', 'Current password', 'password', 'current-password') +
          submitBtn('Delete my account', true) + msgBox('delMsg') + '</form>', 'account-group-danger')
    };
    var tabs = visibleTabs();
    return '<div class="account-page"><div class="account-card account-card-tabs" id="accountCard"><h2>My account</h2>' +
      '<p class="account-hint">Signed in as ' + escapeHtml(u.email) + (u.role === 'admin' ? ' (admin)' : '') + '</p>' +
      '<div class="account-actions">' +
      '<button type="button" id="accountPageLogout" class="account-btn account-btn-secondary">Log out</button>' +
      (u.role === 'admin' ? '<a class="account-btn account-btn-secondary" href="#/admin">Admin</a>' : '') +
      '</div>' + msgBox('logoutMsg') +
      window.CSPageTabs.html(tabs, active, { base: '#/account', label: 'Account sections', id: 'accTabs', idPrefix: 'accTabLink' }) +
      tabs.map(function (t) { return tabPanel(t.id, active, panels[t.id]); }).join('') +
      '</div></div>';
  }

  // What a device token's repeater scopes allow, as shown under its name.
  var DEVICE_SCOPE_TEXT = { 'repeater:claim': 'claim repeaters', 'repeater:edit': 'edit repeater details' };

  // A device token without scopes or with rx is CoreDrive RX; any other app
  // shows its label (the device name it sent).
  function deviceName(s) {
    var scopes = s.scopes || [];
    if (!scopes.length || scopes.indexOf('rx') !== -1) return 'CoreDrive RX' + (s.label ? ' – ' + s.label : '');
    return s.label || 'App';
  }

  function deviceScopesText(s) {
    var parts = (s.scopes || []).map(function (sc) { return DEVICE_SCOPE_TEXT[sc]; }).filter(Boolean);
    return parts.length ? 'can ' + parts.join(' and ') + ' · ' : '';
  }

  // A device token (kind "device") shows its name, a marker and what it may
  // do; a browser session its user agent. Both are revoked with the same
  // button.
  function sessionsHtml(list) {
    var html = '';
    (list || []).forEach(function (s) {
      var device = s.kind === 'device';
      var name = device ? deviceName(s) : (s.userAgent || 'Unknown device');
      html += '<li' + (device ? ' data-kind="device"' : '') + '><span>' + escapeHtml(name) +
        (device ? ' <span class="um-chip um-chip-device">app</span>' : '') +
        '<br><small>' + (device ? escapeHtml(deviceScopesText(s)) : '') +
        'last seen ' + escapeHtml(fmtDate(s.lastSeenAt)) + '</small></span>' +
        (s.current ? '<span class="um-chip">this device</span>'
                   : '<button type="button" class="account-btn account-btn-secondary" data-sess="' + escapeHtml(String(s.id)) + '">Log out</button>') + '</li>';
    });
    return html;
  }

  function shortKey(pk) { return String(pk || '').slice(0, 12) + '…'; }

  // Companions linked to this account (CoreDrive RX links them by signing a
  // challenge with the companion's key). Private to the owner.
  function companionsHtml(list) {
    if (!list || !list.length) {
      return '<li class="account-empty" id="compEmpty"><span>No companions linked yet. ' +
        'To link one, log in to this site from the CoreDrive RX app while it is connected to your companion; ' +
        'it then shows up here.</span></li>';
    }
    var html = '';
    list.forEach(function (c) {
      var name = c.name || shortKey(c.pubkey);
      html += '<li><span>' + escapeHtml(name) + ' <small><code>' + escapeHtml(shortKey(c.pubkey)) + '</code></small>' +
        '<br><small>linked ' + escapeHtml(fmtDate(c.linkedAt)) + ' · last seen ' +
        escapeHtml(c.lastSeenAt ? fmtDate(c.lastSeenAt) : 'never') + '</small></span>' +
        '<button type="button" class="account-btn account-btn-secondary" data-unlink="' + escapeHtml(c.pubkey) +
        '" aria-label="Unlink ' + escapeHtml(name) + '">Unlink</button></li>';
    });
    return html;
  }

  // How a claimed repeater sounds on the mesh, with the rule the node pages
  // use (getNodeStatus from roles.js: silent past the repeater threshold is
  // stale; a silent one whose prefix still relays is uncertain). fns carries
  // getNodeStatus and timeAgo so tests can pass the real ones in.
  // An inactive repeater (retention dropped it from the node list, which is
  // also why its row has no node page to link to) says so in every state.
  function repeaterHealth(r, fns) {
    var h = repeaterHealthBase(r, fns);
    if (r.inactive && r.known) h.text += ' · no longer in the node list';
    return h;
  }
  function repeaterHealthBase(r, fns) {
    if (!r.known) return { state: 'gone', rank: 0, text: 'no longer in the database' };
    if (!r.lastHeard) return { state: 'stale', rank: 1, text: 'never heard' };
    var node = { role: r.role || 'repeater', last_heard: r.lastHeard, last_relayed: r.lastRelayed || null };
    var state = fns.getNodeStatus(node);
    var when = fns.timeAgo(r.lastHeard);
    if (state === 'active') return { state: state, rank: 3, text: 'heard ' + when };
    if (state === 'uncertain') return { state: state, rank: 2, text: 'last heard ' + when + ', its prefix still relays' };
    return { state: 'stale', rank: 1, text: 'silent, last heard ' + when };
  }

  var HEALTH_CHIP = { active: 'um-status-active', uncertain: 'um-status-pending', stale: 'um-status-disabled', gone: 'um-chip-unsubscribed' };

  // The repeaters this account claimed, silent ones first, each with its
  // saved status, the other maintainers, an Unclaim button and the pending
  // requests to join its maintainers (Approve, Decline); then the account's
  // own pending requests (requested), each with Withdraw. A repeater
  // retention moved to inactive_nodes (inactive) is listed as silent from
  // its last advert there. Inactive and unknown rows show the name as plain
  // text: /api/nodes/{pubkey} reads only nodes, so the node page would say
  // Node not found. With withNotify each row gets an empty slot
  // (data-notify-slot) for the node page's Notify me toggle.
  function myRepeatersHtml(list, fns, requested, withNotify) {
    fns = fns || { getNodeStatus: window.getNodeStatus, timeAgo: window.timeAgo };
    var pending = (requested || []).map(myRequestHtml).join('');
    if (!list || !list.length) {
      return (pending || '<li class="account-empty" id="myRepEmpty"><span>You have not claimed a repeater. ' +
        'Open a repeater\'s node page and choose Claim under Repeater info; it then shows up here.</span></li>');
    }
    var rows = list.map(function (r, i) { return { r: r, h: repeaterHealth(r, fns), i: i }; });
    rows.sort(function (a, b) { return a.h.rank - b.h.rank || a.i - b.i; });
    var html = '';
    rows.forEach(function (x) {
      var r = x.r, h = x.h;
      var name = r.name || shortKey(r.pubkey);
      var others = r.comaintainers || [];
      var linked = r.known && !r.inactive;
      html += '<li data-pubkey="' + escapeHtml(r.pubkey) + '" data-health="' + escapeHtml(h.state) + '"><span>' +
        (linked ? '<a href="#/nodes/' + encodeURIComponent(r.pubkey) + '">' + escapeHtml(name) + '</a> '
          : '<span class="account-rep-name">' + escapeHtml(name) + '</span> ') +
        '<small><code>' + escapeHtml(shortKey(r.pubkey)) + '</code></small> ' +
        '<span class="um-chip ' + HEALTH_CHIP[h.state] + '">' + escapeHtml(h.text) + '</span>' +
        '<br><small>' + escapeHtml(r.status ? 'status ' + r.status : 'no details yet') +
        ' · claimed ' + escapeHtml(fmtDate(r.claimedAt)) +
        (others.length ? ' · also maintained by ' + escapeHtml(others.join(', ')) : '') + '</small>' +
        reviewHtml(r) +
        '</span><span class="account-rep-actions">' +
        // Only a node in the node list can be watched (an unknown or inactive
        // one answers 404), the same rows that link to a node page.
        (withNotify && linked ? '<span class="account-rep-notify" data-notify-slot="' + escapeHtml(r.pubkey) + '" data-notify-name="' + escapeHtml(name) + '"></span>' : '') +
        '<button type="button" class="account-btn account-btn-secondary" data-unclaim="' + escapeHtml(r.pubkey) +
        '" aria-label="Unclaim ' + escapeHtml(name) + '">Unclaim</button></span></li>';
    });
    return html + pending;
  }

  // reviewHtml lists the pending requests to join one claimed repeater's
  // maintainers, each with Approve and Decline ('' when none).
  function reviewHtml(r) {
    var reqs = r.claimRequests || [];
    return reqs.map(function (q) {
      var attrs = ' data-pubkey="' + escapeHtml(r.pubkey) + '" data-uid="' + escapeHtml(String(q.userId)) + '"';
      return '<br><small class="account-rep-request">' + escapeHtml(q.displayName) + ' asked to maintain it on ' +
        escapeHtml(fmtDate(q.requestedAt)) + '</small> ' +
        '<button type="button" class="account-btn account-btn-secondary" data-review="approve"' + attrs +
        ' aria-label="Approve ' + escapeHtml(q.displayName) + '">Approve</button> ' +
        '<button type="button" class="account-btn account-btn-secondary" data-review="decline"' + attrs +
        ' aria-label="Decline ' + escapeHtml(q.displayName) + '">Decline</button>';
    }).join('');
  }

  // myRequestHtml is one of the account's own pending requests.
  function myRequestHtml(q) {
    var name = q.name || shortKey(q.pubkey);
    return '<li data-pubkey="' + escapeHtml(q.pubkey) + '" data-requested><span>' +
      '<a href="#/nodes/' + encodeURIComponent(q.pubkey) + '">' + escapeHtml(name) + '</a> ' +
      '<small><code>' + escapeHtml(shortKey(q.pubkey)) + '</code></small> ' +
      '<span class="um-chip">request pending</span>' +
      '<br><small>asked ' + escapeHtml(fmtDate(q.requestedAt)) + ', waiting for a maintainer or an admin to approve it</small></span>' +
      '<button type="button" class="account-btn account-btn-secondary" data-withdraw="' + escapeHtml(q.pubkey) +
      '" aria-label="Withdraw request for ' + escapeHtml(name) + '">Withdraw</button></li>';
  }

  function observerLoginsOn() { return !!(window.MC_USER_MGMT && window.MC_USER_MGMT.observerLogins); }

  // The observer MQTT login section. No API returns the password, so none is
  // rendered: it reaches the user by mail only.
  function observerLoginHtml(d, email) {
    var l = d && d.login;
    if (!l) {
      return '<p class="account-hint">Request a personal login for your observers. The credentials are sent to <strong>' +
        escapeHtml(email) + '</strong>.</p>' +
        '<div class="account-actions"><button type="button" id="obsLoginRequest" class="account-btn account-btn-primary">Request observer login</button></div>';
    }
    if (l.revoked) return '<p class="account-hint" id="obsLoginRevoked">Your observer login was revoked. Contact the administrator.</p>';
    var html = '<dl class="account-obs-login"><dt>Username</dt><dd><code id="obsLoginUser">' + escapeHtml(l.username) + '</code></dd>' +
      '<dt>Created</dt><dd>' + escapeHtml(fmtDate(l.createdAt)) + '</dd></dl><ul class="account-sessions" id="obsList">';
    var list = d.observers || [];
    if (!list.length) {
      html += '<li class="account-empty"><span>No observers linked yet. An observer is linked to you the first time it publishes with this login.</span></li>';
    }
    list.forEach(function (o) {
      html += '<li data-pubkey="' + escapeHtml(o.pubkey) + '"><span>' + escapeHtml(o.name || shortKey(o.pubkey)) +
        ' <small><code>' + escapeHtml(shortKey(o.pubkey)) + '</code></small><br><small>last seen ' +
        escapeHtml(o.lastSeenAt ? fmtDate(o.lastSeenAt) : 'never') + '</small></span></li>';
    });
    return html + '</ul><div class="account-actions">' +
      '<button type="button" id="obsLoginResend" class="account-btn account-btn-secondary">Mail my credentials again</button></div>';
  }

  // mountObserverLogin loads the section and wires Request / Mail again;
  // after either it reloads, so a 409 or 403 shows the current state.
  function mountObserverLogin(box, email) {
    function load() {
      return CSAuth.request('GET', '/api/account/observer-login').then(function (r) {
        if (!r.ok) { CSAuth.say('obsLoginMsg', CSAuth.errText(r), false); return; }
        box.innerHTML = observerLoginHtml(r.data, email);
      }).catch(function () { CSAuth.say('obsLoginMsg', 'Network error, try again.', false); });
    }
    box.addEventListener('click', function (e) {
      var btn = e.target;
      var id = btn && btn.id;
      if (id !== 'obsLoginRequest' && id !== 'obsLoginResend') return;
      btn.disabled = true;
      var path = id === 'obsLoginRequest' ? '/api/account/observer-login' : '/api/account/observer-login/resend';
      return CSAuth.request('POST', path).then(function (r) {
        CSAuth.say('obsLoginMsg', r.ok ? 'Sent. Check your mailbox at ' + email + '.' : CSAuth.errText(r), r.ok);
        return load();
      }, function () { CSAuth.say('obsLoginMsg', 'Network error, try again.', false); })
        .then(function () { btn.disabled = false; });
    });
    return load();
  }

  // scrollToSection brings the ?section= heading into view once its content loaded.
  function scrollToSection(name) {
    var h = query().get('section') === name && document.getElementById(name);
    if (h && h.scrollIntoView) h.scrollIntoView();
  }

  function tokenView(app, title, view, path, okText, renew) {
    var token = takeToken(view);
    app.innerHTML = shell(title, msgBox() + '<p class="account-links"><a href="#/account/login">Log in</a></p>');
    if (!token) { CSAuth.say('accountMsg', 'This link is incomplete. Open the link from the mail again.', false); return; }
    CSAuth.say('accountMsg', 'Working…', true);
    return CSAuth.request('POST', path, { token: token }).then(function (r) {
      if (!r.ok) { CSAuth.say('accountMsg', CSAuth.errText(r), false); if (renew) showGone(r, renew.href, renew.label); return r; }
      CSAuth.say('accountMsg', okText || (r.data && r.data.message) || 'Done.', true);
      return r;
    });
  }

  // The profile view on screen, so an auth change can redirect or re-render.
  // showTab: the profile view's tab switch, while it is on screen.
  var shown = { app: null, userId: null, showTab: null };

  var views = {
    login: function (app) {
      app.innerHTML = shell('Log in',
        '<form id="loginForm" class="account-form" novalidate>' +
        field('loginEmail', 'Email', 'email', 'username') +
        field('loginPassword', 'Password', 'password', 'current-password') +
        submitBtn('Log in') + msgBox() + '</form>' +
        '<p class="account-links"><a href="#/account/forgot">Forgot password?</a> · <a href="#/account/register">Create an account</a></p>');
      var pushover = window.CSNotify && window.CSNotify.pushoverOutcome();
      if (pushover) CSAuth.say('accountMsg', pushover[0], pushover[1]);
      onSubmit('loginForm', function () {
        return CSAuth.request('POST', '/api/auth/login', { email: val('loginEmail'), password: val('loginPassword') }).then(function (r) {
          if (!r.ok) { CSAuth.say('accountMsg', CSAuth.errText(r), false); return; }
          CSAuth.setUser(r.data);
          location.hash = '#/account';
        });
      });
    },

    register: function (app) {
      app.innerHTML = shell('Create an account',
        '<form id="registerForm" class="account-form" novalidate>' +
        field('regEmail', 'Email', 'email', 'email') +
        field('regName', 'Display name', 'text', 'nickname', ' minlength="2" maxlength="32"') +
        field('regPassword', 'Password', 'password', 'new-password', ' minlength="10" maxlength="128"') +
        '<p class="account-hint">At least 10 characters. Others see your display name, never your email.</p>' +
        submitBtn('Create account') + msgBox() + '</form>' +
        '<p class="account-links">Already registered? <a href="#/account/login">Log in</a></p>');
      onSubmit('registerForm', function () {
        var email = val('regEmail');
        return CSAuth.request('POST', '/api/auth/register', {
          email: email, displayName: val('regName'), password: val('regPassword')
        }).then(function (r) {
          if (!r.ok) { CSAuth.say('accountMsg', CSAuth.errText(r), false); return; }
          goCheckMail('register', email);
        });
      });
    },

    'check-mail': function (app) {
      app.innerHTML = checkMailHtml(mailSent);
      var h = document.getElementById('mailSentHeading');
      if (h && h.focus) h.focus();
    },

    activate: function (app) {
      var token = takeToken('activate');
      if (!token) {
        app.innerHTML = shell('Activate your account', msgBox() + '<p class="account-links"><a href="#/account/login">Log in</a></p>');
        CSAuth.say('accountMsg', 'This link is incomplete. Open the link from the mail again.', false);
        return;
      }
      app.innerHTML = shell('Activate your account',
        '<form id="activateForm" class="account-form" novalidate>' +
        '<p class="account-hint">Enter the password you chose when you registered.</p>' +
        field('actPassword', 'Your password', 'password', 'current-password') +
        submitBtn('Activate') + msgBox() + '</form>' +
        '<p class="account-links"><a href="#/account/login">Log in</a></p>');
      onSubmit('activateForm', function () {
        return CSAuth.request('POST', '/api/auth/activate', { token: token, password: val('actPassword') }).then(function (r) {
          if (r.status === 401) { CSAuth.say('accountMsg', 'Wrong password for this account', false); return; }
          if (!r.ok) {
            CSAuth.say('accountMsg', CSAuth.errText(r), false);
            // An already active account needs a login, not a new registration.
            if (!/already activated/i.test(CSAuth.errText(r))) showGone(r, '#/account/register', 'Register again to get a new link');
            return;
          }
          CSAuth.say('accountMsg', 'Your account is active. You are logged in.', true);
          CSAuth.setUser(r.data);
          location.hash = '#/account';
        });
      });
    },

    forgot: function (app) {
      app.innerHTML = shell('Forgot password',
        '<form id="forgotForm" class="account-form" novalidate>' +
        field('forgotEmail', 'Email', 'email', 'username') +
        submitBtn('Send reset link') + msgBox() + '</form>');
      onSubmit('forgotForm', function () {
        var email = val('forgotEmail');
        return CSAuth.request('POST', '/api/auth/forgot', { email: email }).then(function (r) {
          if (!r.ok) { CSAuth.say('accountMsg', CSAuth.errText(r), false); return; }
          goCheckMail('forgot', email);
        });
      });
    },

    reset: function (app) {
      var token = takeToken('reset');
      app.innerHTML = shell('Choose a new password',
        '<form id="resetForm" class="account-form" novalidate>' +
        field('resetPassword', 'New password', 'password', 'new-password', ' minlength="10" maxlength="128"') +
        field('resetPassword2', 'Repeat new password', 'password', 'new-password', ' minlength="10" maxlength="128"') +
        submitBtn('Set password') + msgBox() + '</form>' +
        '<p class="account-links"><a href="#/account/login">Log in</a></p>');
      onSubmit('resetForm', function () {
        if (val('resetPassword') !== val('resetPassword2')) { CSAuth.say('accountMsg', 'The passwords do not match.', false); return; }
        return CSAuth.request('POST', '/api/auth/reset', { token: token, password: val('resetPassword') }).then(function (r) {
          CSAuth.say('accountMsg', r.ok ? r.data.message : CSAuth.errText(r), r.ok);
          // The reset ended every session, this browser's included.
          if (r.ok) CSAuth.setUser(null);
          if (!r.ok) showGone(r, '#/account/forgot', 'Send a new link');
        });
      });
    },

    'confirm-email': function (app) {
      var p = tokenView(app, 'Confirm your new address', 'confirm-email', '/api/account/confirm-email', null,
        { href: '#/account', label: 'Send a new link from your account page' });
      if (p) p.then(function (r) { if (r && r.ok && CSAuth.user()) CSAuth.refreshMe(); });
    },

    unsubscribe: function (app) {
      var token = takeToken('unsubscribe');
      app.innerHTML = shell('Stop notification mails',
        '<p class="account-hint">This turns off all node notification mails for the account the link was sent to. You can turn them back on from your account page.</p>' +
        '<button type="button" id="unsubBtn" class="account-btn account-btn-primary">Turn notifications off</button>' + msgBox() +
        '<p class="account-links"><a href="#/account?section=notifications">Notification settings</a></p>');
      var btn = document.getElementById('unsubBtn');
      if (!token) {
        btn.disabled = true;
        CSAuth.say('accountMsg', 'This link is incomplete. Open the link from the mail again.', false);
        return;
      }
      btn.addEventListener('click', function () {
        btn.disabled = true;
        return CSAuth.request('POST', '/api/notifications/unsubscribe?token=' + encodeURIComponent(token)).then(function (r) {
          CSAuth.say('accountMsg', r.ok ? r.data.message : CSAuth.errText(r), r.ok);
          if (!r.ok) btn.disabled = false;
        }, function () { btn.disabled = false; CSAuth.say('accountMsg', 'Network error, try again.', false); });
      });
    },

    profile: function (app) {
      var u = CSAuth.user();
      if (!u) { location.hash = '#/account/login'; return; }
      shown.app = app;
      shown.userId = u.id;
      shown.showTab = null;
      // readTab returns one of the fixed TABS ids, never text from the address.
      var tab = readTab(location.hash).id;
      app.innerHTML = profileHtml(u, tab);
      document.getElementById('profName').value = u.displayName;
      if (window.CSSettingsSync) window.CSSettingsSync.mountSection(document.getElementById('syncSection'));
      if (proposalsOn()) window.CSProposals.loadMine(document.getElementById('propList'), 'propMsg');

      // The claimed repeaters (lowercase keys) of the last My repeaters load:
      // the Notifications tab marks the watched ones as yours.
      var owned = {};
      function isOwned(pk) { return Object.prototype.hasOwnProperty.call(owned, String(pk || '').toLowerCase()); }
      var notifyOpts = { isOwned: isOwned }, notifyLoading = null;
      function loadNotify() {
        if (!notifyOn()) return Promise.resolve();
        notifyLoading = window.CSNotify.mountSection(document.getElementById('notifySection'), 'notifyMsg', notifyOpts);
        return notifyLoading.then(function () { notifyLoading = null; });
      }
      // showNotify, on showing the tab again, redraws only the watched-nodes
      // list from the cached state (My nodes may have changed it), so unsaved
      // input in the rest of the section stays. An earlier message is
      // cleared. The section loads in full only if it is not drawn yet.
      function showNotify() {
        if (!notifyOn() || notifyLoading) return;
        window.CSNotify.refreshWatches(notifyOpts).then(function (drawn) {
          if (drawn) CSAuth.say('notifyMsg', '', true); else loadNotify();
        });
      }
      // mountWatchToggles fills each claimed repeater's slot with Watch /
      // Watching, and says once above the list when the watch limit is
      // reached. A change redraws the other slots, so they enable or
      // disable with it (from the cached state, no extra request); the
      // changed one keeps its button and focus.
      function mountWatchToggles(state, changed) {
        var list = document.getElementById('myRepList'), full = document.getElementById('myRepWatchFull');
        if (!notifyOn() || !list) return;
        Array.prototype.forEach.call(list.querySelectorAll('[data-notify-slot]'), function (slot) {
          if (slot === changed) return;
          window.CSNotify.mount(slot, slot.getAttribute('data-notify-slot'),
            { watch: true, name: slot.getAttribute('data-notify-name'), onChange: mountWatchToggles });
        });
        if (!full) return;
        window.CSNotify.load().then(function (data) {
          var max = data && data.limits ? Number(data.limits.maxWatches) : 0;
          var atLimit = !!max && (data.watches || []).length >= max;
          full.textContent = atLimit ? 'You watch the maximum of ' + max + ' nodes. To watch another, remove one on the Notifications tab.' : '';
          full.hidden = !atLimit;
        });
      }

      // showTab switches the panels in place (every tab's content is already
      // loaded) and, for a click, puts the tab in the address; Back and
      // Forward arrive through update with the address already set.
      // Both My nodes and Notifications change watches, so each redraws them
      // when shown.
      function showTab(id, fromAddress) {
        // Clicking the open tab does nothing: no history entry, no reload.
        if (id === tab) return;
        tab = id;
        visibleTabs().forEach(function (t) {
          var on = t.id === id;
          var panel = document.getElementById('accTab-' + t.id), link = document.getElementById('accTabLink-' + t.id);
          if (panel) panel.hidden = !on;
          if (!link) return;
          link.classList.toggle('active', on);
          if (on) link.setAttribute('aria-current', 'page'); else link.removeAttribute('aria-current');
        });
        if (!fromAddress) history.pushState(null, '', '#/account?tab=' + id);
        if (id === 'notifications') showNotify();
        if (id === 'nodes') mountWatchToggles();
      }
      shown.showTab = showTab;
      // Tab links and the links between tabs (data-tab) switch in place; a
      // modified click (new tab or window) keeps the browser's default.
      document.getElementById('accountCard').addEventListener('click', function (e) {
        var a = e.target && e.target.closest ? e.target.closest('a[data-tab]') : null;
        if (!a || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        var id = a.getAttribute('data-tab');
        if (!visibleTabs().some(function (t) { return t.id === id; })) return;
        e.preventDefault();
        showTab(id);
        var link = document.getElementById('accTabLink-' + id);
        if (link && link !== a && link.focus) link.focus();
      });
      if (observerLoginsOn()) {
        mountObserverLogin(document.getElementById('obsLoginSection'), u.email).then(function () { scrollToSection('observers'); });
      }

      document.getElementById('accountPageLogout').addEventListener('click', function () {
        return CSAuth.logout('#/account/login').then(function (r) {
          if (!r.ok && !r.cancelled) CSAuth.say('logoutMsg', CSAuth.errText(r), false);
        }, function () { CSAuth.say('logoutMsg', 'Network error, try again.', false); });
      });

      onSubmit('profileForm', function () {
        return CSAuth.request('PATCH', '/api/account', { displayName: val('profName') }).then(function (r) {
          if (r.ok) CSAuth.setUser(r.data);
          CSAuth.say('profMsg', r.ok ? 'Saved.' : CSAuth.errText(r), r.ok);
        });
      }, 'profMsg');
      onSubmit('pwForm', function (form) {
        return CSAuth.request('POST', '/api/account/password', { currentPassword: val('pwCurrent'), newPassword: val('pwNew') }).then(function (r) {
          if (r.ok) form.reset();
          CSAuth.say('pwMsg', r.ok ? r.data.message : CSAuth.errText(r), r.ok);
          if (r.ok) loadSessions();
        });
      }, 'pwMsg');
      onSubmit('emailForm', function (form) {
        return CSAuth.request('POST', '/api/account/email', { newEmail: val('emailNew'), currentPassword: val('emailPw') }).then(function (r) {
          if (r.ok) form.reset();
          CSAuth.say('emailMsg', r.ok ? r.data.message : CSAuth.errText(r), r.ok);
        });
      }, 'emailMsg');
      onSubmit('delForm', function () {
        if (!confirm('Delete your account permanently?')) return;
        return CSAuth.request('DELETE', '/api/account', { currentPassword: val('delPw') }).then(function (r) {
          if (!r.ok) { CSAuth.say('delMsg', CSAuth.errText(r), false); return; }
          CSAuth.setUser(null);
          CSAuth.notify('Your account was deleted.');
          location.hash = '#/home';
        });
      }, 'delMsg');

      function loadSessions() {
        return CSAuth.request('GET', '/api/account/sessions').then(function (r) {
          var list = document.getElementById('sessList');
          if (!list) return;
          if (!r.ok) { CSAuth.say('sessMsg', CSAuth.errText(r), false); return; }
          list.innerHTML = sessionsHtml(r.data);
        }).catch(function () { CSAuth.say('sessMsg', 'Network error, try again.', false); });
      }
      document.getElementById('sessList').addEventListener('click', function (e) {
        var id = e.target && e.target.getAttribute && e.target.getAttribute('data-sess');
        if (!id) return;
        CSAuth.request('DELETE', '/api/account/sessions/' + encodeURIComponent(id)).then(function (r) {
          CSAuth.say('sessMsg', r.ok ? 'Device logged out.' : CSAuth.errText(r), r.ok);
          loadSessions();
        }).catch(function () { CSAuth.say('sessMsg', 'Network error, try again.', false); });
      });
      loadSessions();

      function loadCompanions() {
        return CSAuth.request('GET', '/api/account/companions').then(function (r) {
          var list = document.getElementById('compList');
          if (!list) return;
          if (!r.ok) { CSAuth.say('compMsg', CSAuth.errText(r), false); return; }
          list.innerHTML = companionsHtml(r.data);
        }).catch(function () { CSAuth.say('compMsg', 'Network error, try again.', false); });
      }
      document.getElementById('compList').addEventListener('click', function (e) {
        var btn = e.target;
        var pk = btn && btn.getAttribute && btn.getAttribute('data-unlink');
        if (!pk || btn.disabled) return;
        if (!window.confirm('Unlink this companion? Its coverage no longer counts as yours. ' +
          'Link it again by logging in from CoreDrive RX.')) return;
        btn.disabled = true; // a second click while the DELETE runs would 404 over the success message
        return CSAuth.request('DELETE', '/api/account/companions/' + encodeURIComponent(pk)).then(function (r) {
          CSAuth.say('compMsg', r.ok ? 'Companion unlinked.' : CSAuth.errText(r), r.ok);
          return loadCompanions(); // the button stays disabled until the list is redrawn
        }).catch(function () { CSAuth.say('compMsg', 'Network error, try again.', false); })
          .then(function () { btn.disabled = false; });
      });
      loadCompanions().then(function () { scrollToSection('companions'); });

      function loadMyRepeaters() {
        return CSAuth.request('GET', '/api/account/repeaters').then(function (r) {
          var list = document.getElementById('myRepList');
          if (!list) return;
          if (!r.ok) { CSAuth.say('myRepMsg', CSAuth.errText(r), false); return; }
          var reps = (r.data && r.data.repeaters) || [];
          owned = {};
          reps.forEach(function (x) { owned[String(x.pubkey).toLowerCase()] = true; });
          list.innerHTML = myRepeatersHtml(reps, null, r.data && r.data.requested, notifyOn());
          mountWatchToggles();
        }).catch(function () { CSAuth.say('myRepMsg', 'Network error, try again.', false); });
      }
      document.getElementById('myRepList').addEventListener('click', function (e) {
        var btn = e.target;
        if (!btn || !btn.getAttribute || btn.disabled) return;
        var review = btn.getAttribute('data-review');
        var call, done;
        if (review) {
          call = ['POST', '/api/repeaters/' + encodeURIComponent(btn.getAttribute('data-pubkey')) + '/claim-requests/' +
            encodeURIComponent(btn.getAttribute('data-uid')) + '/' + review];
          done = review === 'approve' ? 'Request approved.' : 'Request declined. They can ask again in 7 days.';
        } else {
          var withdraw = btn.getAttribute('data-withdraw');
          var pk = withdraw || btn.getAttribute('data-unclaim');
          if (!pk) return;
          if (!window.confirm(withdraw ? 'Withdraw your request to maintain this repeater?'
            : 'Unclaim this repeater? Your name is no longer shown as its maintainer.')) return;
          call = ['DELETE', '/api/repeaters/' + encodeURIComponent(pk) + '/claim'];
          done = withdraw ? 'Request withdrawn.' : 'Repeater unclaimed.';
        }
        btn.disabled = true; // a second click while the request runs would 404 over the success message
        return CSAuth.request(call[0], call[1]).then(function (r) {
          CSAuth.say('myRepMsg', r.ok ? done : CSAuth.errText(r), r.ok);
          return loadMyRepeaters(); // the button stays disabled until the list is redrawn
        }).catch(function () { CSAuth.say('myRepMsg', 'Network error, try again.', false); })
          .then(function () { btn.disabled = false; });
      });
      // Notifications loads after My repeaters, so its yours marks are known.
      loadMyRepeaters().then(function () {
        scrollToSection('repeaters');
        return loadNotify();
      }).then(function () { scrollToSection('notifications'); });
    }
  };

  function init(app, routeParam) {
    if (CSApi.anonymous) { app.innerHTML = shell('Accounts', CSBeta.classicOnlyHtml('Logging in')); return; }
    if (!window.CSAuth) { app.innerHTML = shell('Accounts', '<p>Accounts are not available.</p>'); return; }
    app.innerHTML = shell('Accounts', '<p>Loading…</p>');
    // A page left before the session is known must not render over the next one (#2230).
    var gen = viewGeneration();
    CSAuth.ready().then(function () {
      if (gen !== viewGeneration()) return;
      if (!CSAuth.isEnabled()) { app.innerHTML = shell('Accounts', '<p>Accounts are not enabled on this instance.</p>'); return; }
      views[viewName(routeParam)](app);
    });
  }

  // Logout (here, in the header or by a 401) leaves the profile for the
  // login view; another user logging in re-renders it. A display-name save
  // is the same user and keeps the form and its message.
  window.addEventListener('cs-auth-changed', function (e) {
    if (currentView() !== 'profile' || !shown.app) return;
    var u = e.detail;
    if (!u) { location.hash = '#/account/login'; return; }
    if (u.id !== shown.userId) views.profile(shown.app);
  });

  function destroy() {
    shown.app = null;
    shown.userId = null;
    shown.showTab = null;
  }

  // update: Back or Forward between two profile tabs changes only the
  // query, so the router lets the page switch tabs in place (app.js
  // navigate). Any other account address gets a fresh init.
  function update(routeParam) {
    if (routeParam || !shown.showTab || currentView() !== 'profile') return false;
    shown.showTab(readTab(location.hash).id, true);
    return true;
  }

  registerPage('account', { init: init, destroy: destroy, update: update });
  window.CSAccount = { _test: { readTab: readTab, profileHtml: profileHtml, sessionsHtml: sessionsHtml, companionsHtml: companionsHtml, myRepeatersHtml: myRepeatersHtml, observerLoginHtml: observerLoginHtml, renewLinkHtml: renewLinkHtml, views: views, checkMailHtml: checkMailHtml } };
})();
