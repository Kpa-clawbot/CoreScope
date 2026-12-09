/* Push relay enrollment and Pushover status in the admin Notifications tab. */
(function () {
  'use strict';
  var endpoint = '/api/admin/notifications/push-relay';
  var pushoverEndpoint = '/api/admin/notifications/pushover';
  var sequence = 0;

  function mount(container) {
    var mounted = ++sequence;
    var enrollment;
    var busy = null;
    // The admin's relay pick survives re-renders: a preset origin, 'custom' or ''.
    var choice = '';
    var customOrigin = '';
    // Read-only Pushover status: undefined while loading, null when it failed.
    var pushover;
    // The error last shown, so the Pushover load re-renders without clearing it.
    var shownMessage;

    function render(message) {
      shownMessage = message;
      var detail = enrollment || {};
      var descriptions = {
        available: 'Enable watched-node alerts on phones through a push relay.',
        connected: 'Users can enable watched-node alerts in the mobile app that uses this relay.',
        manual: 'This enrollment is managed in the server configuration.',
        notifications_disabled: 'Node notifications are disabled in the server configuration.',
        unavailable: 'Self-service enrollment requires a publicly reachable HTTPS analyzer.'
      };
      var connected = detail.state === 'connected' || detail.state === 'manual';
      var paused = connected && detail.paused === true;
      var disconnectPending = detail.state === 'connected' && detail.disconnectPending === true;
      var description = descriptions[detail.state] || '';
      if (disconnectPending) {
        description = 'Push delivery is paused while disconnect is pending. Retry disconnect to finish removing the enrollment.';
      } else if (paused) {
        description = 'Push delivery is paused. Device links are kept, and alerts during the pause are skipped.';
      }
      var statuses = {
        available: 'Not connected',
        connected: 'Connected',
        manual: 'Connected',
        notifications_disabled: 'Notifications disabled',
        unavailable: 'Unavailable'
      };
      var status = disconnectPending ? 'Disconnect pending' : (paused ? 'Paused' : statuses[detail.state]);
      var statusClass = paused || disconnectPending ? ' is-paused' : (connected ? ' is-connected' : '');
      var html = '<section class="admin-card admin-notification-card" aria-labelledby="adminPushRelayTitle" aria-busy="' + !!busy + '">' +
        '<header class="admin-notification-heading"><h3 id="adminPushRelayTitle">Mobile push</h3>' +
        (status ? '<span class="admin-notification-status' + statusClass + '">' + status + '</span>' : '') +
        '</header>' +
        (description ? '<p class="admin-notification-description">' + description + '</p>' : '');
      if (detail.publicOrigin || detail.relayOrigin || detail.analyzerId) {
        html += '<dl class="admin-notification-details">';
        if (detail.publicOrigin) html += '<div><dt>Analyzer</dt><dd>' + escapeHtml(detail.publicOrigin) + '</dd></div>';
        if (detail.relayOrigin) {
          html += '<div><dt>Relay</dt><dd>' + (detail.relayName ? escapeHtml(detail.relayName) + ' · ' : '') +
            escapeHtml(detail.relayOrigin) + '</dd></div>';
        }
        if (detail.analyzerId) html += '<div><dt>Enrollment ID</dt><dd>' + escapeHtml(detail.analyzerId) + '</dd></div>';
        html += '</dl>';
      }
      if (connected && detail.usage) html += pushUsage(detail.usage);
      if (busy) {
        var progress = {
          GET: 'Loading enrollment…',
          POST: 'Verifying analyzer and connecting to the relay…',
          PUT: paused ? 'Resuming delivery…' : 'Pausing delivery…',
          DELETE: 'Disconnecting from the relay…'
        };
        html += '<p role="status">' + progress[busy] + '</p>';
      }
      if (message) html += '<p class="account-msg err" role="alert">' + escapeHtml(message) + '</p>';
      var presets = detail.state === 'available' && !detail.originLocked && Array.isArray(detail.presets) ? detail.presets : [];
      var preset = presets.filter(function (p) { return p.origin === choice; })[0];
      if (detail.state === 'available') {
        if (!detail.originLocked) html += relayPicker(presets, preset);
        var ready = detail.originLocked || preset || (choice === 'custom' && customOrigin.trim() !== '');
        html += '<div class="admin-notification-actions"><button type="button" class="account-btn account-btn-primary" id="adminEnablePushRelay"' +
          (busy || !ready ? ' disabled' : '') + '>Enable</button></div>';
      } else if (connected) {
        var disabled = busy ? ' disabled' : '';
        html += '<div class="admin-notification-actions">';
        if (!disconnectPending) {
          html += '<button type="button" class="account-btn ' + (paused ? 'account-btn-primary' : 'account-btn-secondary') +
            '" id="adminPausePushRelay"' + disabled + '>' + (paused ? 'Resume delivery' : 'Pause delivery') + '</button>';
        }
        if (detail.state === 'connected') {
          html += '<button type="button" class="account-btn account-btn-secondary admin-notification-disconnect" id="adminDisconnectPushRelay"' +
            disabled + '>' + (disconnectPending ? 'Retry disconnect' : 'Disconnect relay') + '</button>';
        }
        html += '</div>';
        if (detail.state === 'manual') {
          html += '<p class="admin-notification-description">To disconnect this relay, revoke the enrollment and remove its server configuration.</p>';
        }
      } else if (!enrollment && !busy) {
        html += '<button type="button" class="account-btn account-btn-secondary" id="adminRetryPushRelay">Retry</button>';
      }
      container.innerHTML = html + '</section>' + pushoverCard();
      if (detail.state === 'available' && !busy) {
        if (!detail.originLocked) {
          container.querySelector('#adminPushRelayChoice').addEventListener('change', function (e) {
            choice = e.target.value;
            render();
          });
          if (choice === 'custom') {
            // Toggle Enable in place: re-rendering would replace the field and drop focus.
            container.querySelector('#adminPushRelayOrigin').addEventListener('input', function (e) {
              customOrigin = e.target.value;
              container.querySelector('#adminEnablePushRelay').disabled = customOrigin.trim() === '';
            });
          }
        }
        container.querySelector('#adminEnablePushRelay').addEventListener('click', function () {
          var origin = detail.originLocked ? detail.relayOrigin : (choice === 'custom' ? customOrigin.trim() : choice);
          if (origin) request('POST', { relayOrigin: origin });
        });
      } else if (connected && !busy) {
        if (!disconnectPending) {
          container.querySelector('#adminPausePushRelay').addEventListener('click', function () {
            request('PUT', { paused: !paused });
          });
        }
        if (detail.state === 'connected') {
          container.querySelector('#adminDisconnectPushRelay').addEventListener('click', function () {
            if (busy || mounted !== sequence) return;
            if (disconnectPending || window.confirm('Disconnect the push relay? This removes device links for this analyzer. Users will need to enable alerts again after you reconnect.')) {
              request('DELETE');
            }
          });
        }
      } else if (!enrollment && !busy) {
        container.querySelector('#adminRetryPushRelay').addEventListener('click', function () { request('GET'); });
      }
    }

    // Counts only: how many users and devices get push alerts from this
    // analyzer, and how the relay has been taking them. Sent and failed
    // count deliveries, one per device, not alerts.
    function pushUsage(u) {
      var n = function (v) { return Number(v) || 0; };
      var html = '<dl class="admin-notification-details">' +
        '<div><dt>Users</dt><dd>' + n(u.users) + '</dd></div>' +
        '<div><dt>Devices</dt><dd>' + n(u.devices) + '</dd></div>' +
        '<div><dt>Deliveries (30 days)</dt><dd>' + n(u.sent30d) +
          (n(u.failed30d) ? ' · ' + n(u.failed30d) + ' failed' : '') + '</dd></div>' +
        '<div><dt>Waiting</dt><dd>' + n(u.queued) + '</dd></div>' +
        '<div><dt>Last delivery</dt><dd>' + escapeHtml(lastSent(u.lastSentAt)) + '</dd></div>' +
        '</dl>';
      if (n(u.expiringSoon)) {
        html += '<p class="admin-notification-description">' + n(u.expiringSoon) + (n(u.expiringSoon) === 1 ? ' device link ends' : ' device links end') +
          ' within 7 days. The mobile app renews a link when its user opens their account in the app.</p>';
      }
      if (n(u.failed30d) * 10 > n(u.sent30d) + n(u.failed30d)) {
        html += '<p class="admin-notification-description" role="status">Over 10% of deliveries in the last 30 days could not be sent to the relay. ' +
          'Check the server log for <code>drop push deliver</code>.</p>';
      }
      return html;
    }

    // Presets are relays known to the server; Custom takes any HTTPS relay
    // that implements the push relay contract. Nothing is picked by default.
    function relayPicker(presets, preset) {
      var options = '<option value=""' + (choice === '' ? ' selected' : '') + ' disabled>Choose a relay…</option>';
      presets.forEach(function (p) {
        options += '<option value="' + escapeHtml(p.origin) + '"' + (choice === p.origin ? ' selected' : '') + '>' +
          escapeHtml(p.name) + '</option>';
      });
      options += '<option value="custom"' + (choice === 'custom' ? ' selected' : '') + '>Custom relay</option>';
      var html = '<label class="account-field admin-notification-relay">Relay' +
        '<select id="adminPushRelayChoice"' + (busy ? ' disabled' : '') + '>' + options + '</select></label>';
      if (preset) {
        html += '<p class="admin-notification-description">Alerts go to users of the ' + escapeHtml(preset.name) +
          ' app, through ' + escapeHtml(preset.origin) + '.' +
          (preset.appUrl ? ' <a href="' + escapeHtml(preset.appUrl) + '" target="_blank" rel="noopener">About ' + escapeHtml(preset.name) + '</a>' : '') +
          '</p>';
      } else if (choice === 'custom') {
        html += '<label class="account-field admin-notification-relay">Relay origin' +
          '<input type="url" id="adminPushRelayOrigin" placeholder="https://push.example.org" autocomplete="off" spellcheck="false" value="' +
          escapeHtml(customOrigin) + '"' + (busy ? ' disabled' : '') + '></label>' +
          '<p class="admin-notification-description">A relay reaches only the users of the app whose push credentials it holds.</p>';
      }
      return html;
    }

    // Pushover is set up in the server configuration and by each user on
    // their account page; admins only see whether it is on and how much it sends.
    function pushoverCard() {
      // Undefined while loading; with notifications off the push relay card already says so.
      if (pushover === undefined || (pushover && pushover.state === 'notifications_disabled')) return '';
      var p = pushover || {};
      var n = function (v) { return Number(v) || 0; };
      var configured = p.state === 'configured';
      var max = n(p.maxPerMonth);
      var capReached = configured && max > 0 && n(p.sent30d) >= max;
      var nearCap = configured && max > 0 && !capReached && n(p.sent30d) >= max * 0.9;
      var status = capReached ? 'Cap reached' : nearCap ? 'Near cap' : configured ? 'On' :
        p.state === 'not_configured' ? 'Not configured' : '';
      var statusClass = capReached || nearCap ? ' is-paused' : (configured ? ' is-connected' : '');
      var html = '<section class="admin-card admin-notification-card" aria-labelledby="adminPushoverTitle">' +
        '<header class="admin-notification-heading"><h3 id="adminPushoverTitle">Pushover</h3>' +
        (status ? '<span class="admin-notification-status' + statusClass + '">' + status + '</span>' : '') +
        '</header>';
      if (pushover === null) {
        html += '<p class="account-msg err" role="alert">Could not load the Pushover status.</p>';
      } else if (p.state === 'not_configured') {
        html += '<p class="admin-notification-description">To offer Pushover, set <code>CORESCOPE_PUSHOVER_TOKEN</code> and add ' +
          '<code>userManagement.notifications.pushover</code> to the server configuration. ' +
          'See Pushover in <code>docs/user-guide/accounts.md</code>.</p>';
      } else if (configured) {
        html += '<p class="admin-notification-description">' + (p.connect
          ? 'Users connect Pushover from My account → Notifications and get the same alerts as email.'
          : 'Users add their Pushover user key in My account → Notifications and get the same alerts as email.') + '</p>';
        if (capReached) {
          html += '<p class="admin-notification-description" role="status">The monthly cap is reached: new messages expire unsent ' +
            'until older sends leave the 30-day window. Raise <code>maxPerMonth</code> to send more.</p>';
        } else if (nearCap) {
          html += '<p class="admin-notification-description" role="status">Over 90% of the monthly cap is used. ' +
            'At the cap, new messages expire unsent.</p>';
        }
        html += '<dl class="admin-notification-details">' +
          '<div><dt>Users</dt><dd>' + n(p.users) + '</dd></div>' +
          '<div><dt>Sent (30 days)</dt><dd>' + n(p.sent30d) + (max ? ' of ' + max : '') + '</dd></div>' +
          '<div><dt>Waiting</dt><dd>' + n(p.queued) + '</dd></div>' +
          '<div><dt>Last sent</dt><dd>' + escapeHtml(lastSent(p.lastSentAt)) + '</dd></div>' +
          '</dl>';
      }
      return html + '</section>';
    }

    function lastSent(iso) {
      if (!iso) return 'Not in the last 30 days';
      var d = new Date(iso);
      return isNaN(d.getTime()) ? String(iso) : d.toLocaleString();
    }

    function loadPushover() {
      CSAuth.request('GET', pushoverEndpoint).then(function (response) {
        if (mounted !== sequence) return;
        pushover = response.ok && response.data ? response.data : null;
        if (!busy) render(shownMessage);
      }).catch(function () {
        if (mounted !== sequence) return;
        pushover = null;
        if (!busy) render(shownMessage);
      });
    }

    function request(method, body, previousError) {
      if (busy || mounted !== sequence) return;
      busy = method;
      render(previousError);

      function showError(error) {
        busy = null;
        // A lifecycle request can save a new state before reporting a cleanup failure.
        if (method === 'DELETE' || method === 'PUT') request('GET', undefined, error);
        else render(previousError || error);
      }

      CSAuth.request(method, endpoint, body).then(function (response) {
        if (mounted !== sequence) return;
        if (!response.ok) { showError(CSAuth.errText(response)); return; }
        busy = null;
        enrollment = response.data;
        if (enrollment && enrollment.state !== 'available') { choice = ''; customOrigin = ''; }
        render(previousError);
      }).catch(function () {
        if (mounted !== sequence) return;
        showError('Could not reach CoreScope. Try again.');
      });
    }

    request('GET');
    loadPushover();
  }

  window.CSAdminNotifications = { mount: mount, unmount: function () { sequence++; } };
})();
