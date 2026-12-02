package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPushoverAdminStatus(t *testing.T) {
	const path = "/api/admin/notifications/pushover"
	status := func(t *testing.T, f *notifyFixture, c *client) pushoverAdminStatus {
		t.Helper()
		w := f.do(http.MethodGet, path, nil, as(c))
		var out pushoverAdminStatus
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("status is cacheable")
		}
		return out
	}

	fake := newFakePushover(t)
	ns := pushoverNotifySettings(fake, 100)
	ns.pushover.subscriptionCode = "Test-abc"
	f := newNotifyFixture(t, ns)
	f.srv.auth.now = f.clk.Now
	admin := f.registerAndActivate(t, "admin@example.org", "Admin", pw)
	pat := f.registerAndActivate(t, "pat@example.org", "Pat", pw)
	if w := f.do(http.MethodGet, path, nil, as(pat)); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", w.Code)
	}
	if got := status(t, f, admin); got != (pushoverAdminStatus{State: "configured", Connect: true, MaxPerMonth: 100}) {
		t.Fatalf("empty: %+v", got)
	}
	if w := f.do(http.MethodPut, "/api/account/notifications/pushover", map[string]any{"userKey": testPushoverKey}, as(pat)); w.Code != http.StatusOK {
		t.Fatalf("save key: %d %s", w.Code, w.Body.String())
	}
	if w := f.do(http.MethodPost, "/api/account/notifications/pushover/test", nil, as(pat)); w.Code != http.StatusNoContent {
		t.Fatalf("test send: %d", w.Code)
	}
	queuePushoverJob(t, f, pat.me.ID)
	w := f.do(http.MethodGet, path, nil, as(admin))
	if strings.Contains(w.Body.String(), testPushoverKey) || strings.Contains(w.Body.String(), testPushoverToken) {
		t.Fatal("the admin status exposed a key or the token")
	}
	got := status(t, f, admin)
	if got.LastSentAt == nil || *got.LastSentAt != rfc3339(f.clk.Now()) {
		t.Fatalf("last sent: %v", got.LastSentAt)
	}
	got.LastSentAt = nil
	if got != (pushoverAdminStatus{State: "configured", Connect: true, Users: 1, Queued: 1, Sent30d: 1, MaxPerMonth: 100}) {
		t.Fatalf("after a send: %+v", got)
	}

	plain := newNotifyFixture(t, defaultNotifySettings())
	if got := status(t, plain, plain.registerAndActivate(t, "admin@example.org", "Admin", pw)); got != (pushoverAdminStatus{State: "not_configured"}) {
		t.Fatalf("without configuration: %+v", got)
	}
	off := defaultNotifySettings()
	off.enabled = false
	disabled := newNotifyFixture(t, off)
	if got := status(t, disabled, disabled.registerAndActivate(t, "admin@example.org", "Admin", pw)); got.State != "notifications_disabled" {
		t.Fatalf("notifications off: %+v", got)
	}
}
