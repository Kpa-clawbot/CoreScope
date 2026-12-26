package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/users"
)

func TestPushEventsUseOnlySupportedTransitionsForActiveAccounts(t *testing.T) {
	at := time.Date(2026, 11, 18, 20, 0, 0, 0, time.UTC)
	active := int64(42)
	inactive := int64(43)
	changes := map[int64][]notifyChange{
		active: {
			{Event: users.NotifyNodeOffline, Subject: evPkA, To: users.NotifyBad, At: at},
			{Event: users.NotifyNodeOffline, Subject: evPkA, To: users.NotifyGood, At: at},
			{Event: users.NotifyNodeBattery, Subject: evPkA, To: users.NotifyBad, At: at},
			{Event: users.NotifyNodeBattery, Subject: evPkA, To: users.NotifyGood, At: at},
			{Event: users.NotifyNodeExternal, Subject: evPkA, To: users.NotifyBad, At: at},
			{Event: users.NotifyNodeOffline, Subject: "invalid", To: users.NotifyBad, At: at},
		},
		inactive: {{Event: users.NotifyNodeOffline, Subject: evPkA, To: users.NotifyBad, At: at}},
	}
	accounts := map[int64]users.User{active: {Status: users.StatusActive}, inactive: {Status: users.StatusDisabled}}
	got := notifyPushEvents(changes, accounts, map[string]notifyNode{evPkA: {Name: "  Café\nRepeater  "}})
	want := []string{"node.not_heard", "node.heard_again", "node.battery_low", "node.battery_recovered"}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	seen := map[string]bool{}
	for i, event := range got {
		if event.Kind != want[i] || event.UserID != active || event.NodePubkey != evPkA || event.NodeName != "Café Repeater" ||
			event.Event != changes[active][i].Event || event.EventID == "" || seen[event.EventID] ||
			!event.OccurredAt.Equal(at) || !event.ExpiresAt.Equal(at.Add(time.Hour)) {
			t.Errorf("unexpected event: %+v", event)
		}
		seen[event.EventID] = true
	}
}

func TestNotifyPushRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		err      error
		attempts int
		want     time.Duration
	}{
		{nil, 0, 0},
		{&notifyRelayError{Status: http.StatusGone}, 0, 0},
		{&notifyRelayError{Status: http.StatusUnauthorized}, 0, 0},
		{&notifyRelayError{Status: http.StatusTooManyRequests, RetryAfter: time.Minute}, 0, time.Minute},
		{&notifyRelayError{Status: http.StatusServiceUnavailable}, 2, 20 * time.Second},
		{errors.New("network"), 8, 5 * time.Minute},
	} {
		if got := notifyPushRetry(tc.err, tc.attempts); got != tc.want {
			t.Errorf("retry for %v (attempt %d) = %v, want %v", tc.err, tc.attempts, got, tc.want)
		}
	}
}

func TestResolveNotifyRelayRequiresExplicitConfiguration(t *testing.T) {
	var ns notifySettings
	getenv := func(string) string { return "" }
	if err := ns.configureRelay(nil, getenv); err != nil || ns.relay != nil {
		t.Fatalf("relay should default off: %v", err)
	}
	c := &NotifyRelayConfig{Origin: "https://push-staging.nodescope.app", AnalyzerID: "analyzer_test", Platforms: []string{"ios", "android"}}
	if err := ns.configureRelay(c, getenv); err == nil {
		t.Fatal("accepted configuration without sender credential")
	}
	secret := func(key string) string {
		if key == "CORESCOPE_PUSH_RELAY_CREDENTIAL" {
			return strings.Repeat("a", 43)
		}
		return ""
	}
	if err := ns.configureRelay(c, secret); err != nil {
		t.Fatal(err)
	}
	if ns.relay == nil || ns.relayAnalyzerID != c.AnalyzerID || ns.relayOrigin != c.Origin || len(ns.relayPlatforms) != 2 {
		t.Fatal("relay configuration was not preserved")
	}
}

// A pushRelay block with an analyzerId is a manual enrollment; with only an
// origin it locks self-service enrollment to that relay.
// relayDest returns the notifier's push relay destination.
func relayDest(n *notifier) *relayDestination {
	for _, d := range n.destinations {
		if r, ok := d.(*relayDestination); ok {
			return r
		}
	}
	panic("notifier has no push relay destination")
}

func TestPushRelayConfigModes(t *testing.T) {
	noEnv := func(string) string { return "" }
	withRelay := func(relay *NotifyRelayConfig) *UserManagementConfig {
		u := validUM()
		u.Notifications = &NotificationsConfig{Enabled: true, PushRelay: relay}
		return u
	}
	set, err := resolveUserManagement(withRelay(&NotifyRelayConfig{Origin: "https://Relay.Example.org/"}), "meshcore.db", noEnv)
	if err != nil || set.selfEnrollOrigin != "https://relay.example.org" || strings.Join(set.selfEnrollPlatforms, ",") != "ios,android" || set.notify.relay != nil {
		t.Fatalf("origin-only block: %+v, %v", set, err)
	}
	if _, err := resolveUserManagement(withRelay(&NotifyRelayConfig{Origin: "http://relay.example.org"}), "meshcore.db", noEnv); err == nil {
		t.Fatal("accepted a locked origin without HTTPS")
	}
	manual := &NotifyRelayConfig{Origin: "https://relay.example.org", AnalyzerID: "an_manual", Platforms: []string{"ios"}}
	if _, err := resolveUserManagement(withRelay(manual), "meshcore.db", noEnv); err == nil {
		t.Fatal("accepted a manual enrollment without its credential")
	}
	set, err = resolveUserManagement(withRelay(manual), "meshcore.db", func(k string) string {
		if k == "CORESCOPE_PUSH_RELAY_CREDENTIAL" {
			return strings.Repeat("m", 43)
		}
		return ""
	})
	if err != nil || set.notify.relay == nil || set.notify.relayAnalyzerID != "an_manual" || set.selfEnrollOrigin != "" {
		t.Fatalf("manual enrollment: %v", err)
	}
	if set, err := resolveUserManagement(withRelay(nil), "meshcore.db", noEnv); err != nil || set.selfEnrollOrigin != "" || set.notify.relay != nil {
		t.Fatalf("no pushRelay block: %v", err)
	}
}

func TestPruneUnconfiguredPushStateLogsOnlyRemovals(t *testing.T) {
	f := newNotifyFixture(t, defaultNotifySettings())
	pat := f.registerAndActivate(t, "pat@example.org", "Pat", pw)
	binding, err := f.st.StagePushBinding("analyzer_old", "installation_test", pat.me.ID, "binding_test", "proof_hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ActivatePushBinding(binding, "subscription_test", f.clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	if err := pruneUnconfiguredPushState(f.st, ""); err != nil {
		t.Fatal(err)
	}
	const want = "[notify] removed 1 push binding(s), 0 intent(s), 0 job(s) for analyzers no longer configured"
	if got := strings.TrimSpace(output.String()); !strings.HasSuffix(got, want) || strings.Contains(got, "\n") {
		t.Fatalf("cleanup log = %q, want one line ending with %q", got, want)
	}
	output.Reset()
	if err := pruneUnconfiguredPushState(f.st, ""); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "" {
		t.Fatalf("no-op cleanup logged %q", got)
	}
}

func TestStartupPrunesPushStateWithNotificationsDisabled(t *testing.T) {
	for _, tc := range []struct {
		name  string
		relay *NotifyRelayConfig
		fail  bool
		wantA int
		wantB int
	}{
		{name: "keep configured analyzer", relay: &NotifyRelayConfig{AnalyzerID: "analyzer-a", Origin: "invalid with push off"}, wantA: 1},
		{name: "keep all without a relay", wantA: 1, wantB: 1},
		{name: "prune error rolls back and startup continues", relay: &NotifyRelayConfig{AnalyzerID: "analyzer-a", Origin: "invalid with push off"}, fail: true, wantA: 1, wantB: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CORESCOPE_PUSH_RELAY_CREDENTIAL", "")
			f := newNotifyFixture(t, defaultNotifySettings())
			pat := f.watcher(t, "pat@example.org", "Pat", evPkA)
			for _, analyzer := range []string{"analyzer-a", "analyzer-b"} {
				binding, err := f.st.StagePushBinding(analyzer, "phone", pat.me.ID, "binding", "proof")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.st.ActivatePushBinding(binding, analyzer+"-sub", f.clk.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
				if _, err := f.st.StagePushBinding(analyzer, "tablet", pat.me.ID, "pending", "other-proof"); err != nil {
					t.Fatal(err)
				}
				event := users.PushEvent{UserID: pat.me.ID, Event: users.NotifyNodeOffline, EventID: "event",
					Kind: "node.not_heard", NodePubkey: evPkA, OccurredAt: f.clk.Now(), ExpiresAt: f.clk.Now().Add(time.Hour)}
				if err := f.st.ApplyNotifyChanges(nil, nil, users.NotifyOutbox{PushAnalyzerID: analyzer, PushEvents: []users.PushEvent{event}}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fail {
				f.execDB(t, `CREATE TRIGGER test_prune_failure BEFORE DELETE ON notification_push_bindings
					BEGIN SELECT RAISE(ABORT, 'test prune failure'); END`)
			}

			dbPath := f.srv.auth.set.dbPath
			srv := &Server{cfg: &Config{UserManagement: &UserManagementConfig{
				Enabled: true, PublicBaseURL: testBase, DBPath: dbPath,
				Mail:          UserMailConfig{Provider: "brevo", BrevoAPIKey: "k", FromEmail: "noreply@example.org"},
				Notifications: &NotificationsConfig{PushRelay: tc.relay},
			}}}
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			defer log.SetOutput(previous)
			if err := srv.initUserManagement(filepath.Join(t.TempDir(), "meshcore.db")); err != nil {
				t.Fatalf("start user management: %v", err)
			}
			defer srv.closeUserManagement()
			if srv.auth.notify != nil || srv.auth.set.notify.relay != nil {
				t.Fatal("started notifications or a relay with notifications disabled")
			}
			if _, err := srv.auth.st.CountActiveAdmins(); err != nil {
				t.Fatalf("startup store is unusable: %v", err)
			}
			srv.closeUserManagement()
			got := output.String()
			if tc.fail {
				if !strings.Contains(got, "[notify] push state cleanup failed:") ||
					!strings.Contains(got, "test prune failure") || !strings.Contains(got, "will retry on next start") {
					t.Fatalf("missing cleanup failure in startup log: %q", got)
				}
			} else if strings.Contains(got, "push state cleanup failed") {
				t.Fatalf("unexpected cleanup failure in startup log: %q", got)
			}

			db, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, table := range []string{"notification_push_bindings", "notification_push_intents", "notification_push_jobs"} {
				var a, b int
				err := db.QueryRow(`SELECT COUNT(CASE WHEN analyzer_id = 'analyzer-a' THEN 1 END),
					COUNT(CASE WHEN analyzer_id = 'analyzer-b' THEN 1 END) FROM `+table).Scan(&a, &b)
				if err != nil || a != tc.wantA || b != tc.wantB {
					t.Fatalf("%s: got (%d, %d), err %v; want (%d, %d)", table, a, b, err, tc.wantA, tc.wantB)
				}
			}
		})
	}
}

// A manual relay never prunes the push state of an analyzer the shared state
// names (an enrollment made from the admin page before the config changed).
func TestStartupPruneSkipsTheAnalyzerTheSharedStateNames(t *testing.T) {
	t.Setenv("CORESCOPE_PUSH_RELAY_CREDENTIAL", "")
	f := newNotifyFixture(t, defaultNotifySettings())
	enrolled := &users.RelayEnrollment{PublicOrigin: testBase, RelayOrigin: "https://push.nodescope.app",
		AnalyzerID: "analyzer-b", SenderCredential: strings.Repeat("s", 43)}
	if _, err := f.st.SetRelayState(0, users.RelayState{Enrollment: enrolled}, f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	pat := f.watcher(t, "pat@example.org", "Pat", evPkA)
	for _, analyzer := range []string{"analyzer-a", "analyzer-b"} {
		binding, err := f.st.StagePushBinding(analyzer, "phone", pat.me.ID, "binding", "proof")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.ActivatePushBinding(binding, analyzer+"-sub", f.clk.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	a := newAuthService(f.srv.auth.set, f.st, f.srv.auth.mail)
	logs := captureLog(func() {
		a.startRelayState(&NotificationsConfig{PushRelay: &NotifyRelayConfig{AnalyzerID: "analyzer-a"}})
	})
	if !strings.Contains(logs, "push state cleanup skipped") {
		t.Fatalf("skip not logged: %q", logs)
	}
	got, err := f.st.PushBindingsFor(pat.me.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("bindings after startup: %+v, %v; want both analyzers' kept", got, err)
	}
}

func TestNotifierQueuesAndRetriesPushWithEmailOff(t *testing.T) {
	attempts := make(chan notifyRelayDeliveryRequest, 5)
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/deliveries" ||
			r.Header.Get("Authorization") != "Bearer staging-credential" {
			t.Errorf("unexpected relay request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req notifyRelayDeliveryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("delivery request decode: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		first := len(attempts) == 0
		attempts <- req
		if first {
			w.Header().Set("Retry-After", "15")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"delivery_id":"delivery_test","status":"queued"}`))
	}))
	defer relay.Close()
	settings := defaultNotifySettings()
	var err error
	settings.relay, err = newNotifyRelayClient(relay.URL, relay.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	settings.relayAnalyzerID = "analyzer_test"
	settings.relayCredential = "staging-credential"
	f := newNotifyFixture(t, settings)
	pat := f.watcher(t, "pat@example.org", "Pat", evPkA)
	if _, err := f.st.SetNotifyPrefs(pat.me.ID, false, users.NodeNotifyEvents); err != nil {
		t.Fatal(err)
	}
	binding, err := f.st.StagePushBinding(settings.relayAnalyzerID, "installation_test", pat.me.ID, "binding_test", "proof_hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ActivatePushBinding(binding, "subscription_test", f.clk.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}

	f.setNode(evPkA, "Alpha", "companion", time.Hour, nil)
	f.tick()
	if jobs, err := f.st.DuePushJobs(settings.relayAnalyzerID, f.clk.Now(), 25); err != nil || len(jobs) != 0 {
		t.Fatalf("new watch produced %d jobs: %v", len(jobs), err)
	}
	f.clk.Advance(25 * time.Hour)
	f.tick()
	if mails := f.notifyMails(); len(mails) != 0 {
		t.Fatalf("email opt-out produced %d messages", len(mails))
	}
	if err := relayDest(f.n).dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := relayDest(f.n).dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("got %d attempts before retry time", len(attempts))
	}

	f.clk.Advance(15 * time.Second)
	restarted := newNotifier(f.srv.auth, f.src, f.clk.Now)
	if err := relayDest(restarted).dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 {
		t.Fatalf("got %d attempts after retry", len(attempts))
	}
	first, second := <-attempts, <-attempts
	if first != second || first.EventID == "" || first.SubscriptionID != "subscription_test" ||
		first.Kind != "node.not_heard" || first.NodePubkey != evPkA {
		t.Fatalf("unexpected delivery or unstable retry: %+v then %+v", first, second)
	}
	if jobs, err := f.st.DuePushJobs(settings.relayAnalyzerID, f.clk.Now(), 25); err != nil || len(jobs) != 0 {
		t.Fatalf("accepted delivery left %d jobs: %v", len(jobs), err)
	}
}

// A dispatch pass claims notifyDispatchBatch jobs for users.JobLease; it
// must finish them all before the lease ends, even when every send runs
// into its client timeout.
func TestDispatchBatchFitsTheJobLease(t *testing.T) {
	worst := time.Duration(notifyDispatchBatch)*max(notifyRelayClientTimeout, pushoverClientTimeout) + 30*time.Second
	if users.JobLease <= worst {
		t.Fatalf("users.JobLease %s does not cover a pass of %d sends: %s", users.JobLease, notifyDispatchBatch, worst)
	}
}

// With push configured, a tick whose relay state cannot be read evaluates
// nothing (no states committed without their pushes) and logs that once
// per failure streak; without push it evaluates as usual.
func TestTickSkipsWhileRelayStateUnreadable(t *testing.T) {
	for _, configured := range []bool{true, false} {
		ns := defaultNotifySettings()
		if configured {
			relay := newTestNotifyRelayClient(t, func(http.ResponseWriter, *http.Request) {})
			ns.relay, ns.relayOrigin, ns.relayAnalyzerID = relay, relay.origin, "an_manual"
		}
		f := newNotifyFixture(t, ns)
		f.watcher(t, "pat@example.org", "Pat", evPkA)
		f.setNode(evPkA, "Alpha", "companion", time.Hour, nil)
		f.execDB(t, `DROP TABLE push_relay_state`)
		logs := captureLog(func() {
			f.tick()
			f.tick()
		})
		states, err := f.st.AllNotifyStates()
		if err != nil {
			t.Fatal(err)
		}
		if configured {
			if len(states) != 0 || strings.Count(logs, "evaluations wait until it can be read") != 1 {
				t.Fatalf("configured push: %d states, log %q", len(states), logs)
			}
		} else if len(states) == 0 {
			t.Fatal("without push the tick did not evaluate")
		}
	}
}

// pushDispatchFixture enrolls one watcher with a device link at a fake relay
// that answers deliveries with deliverStatus and revokes with 204. It returns
// the method and path of each relay request.
func pushDispatchFixture(t *testing.T, deliverStatus int) (*notifyFixture, *client, chan string) {
	t.Helper()
	requests := make(chan string, 10)
	relay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/deliveries":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(deliverStatus)
			if deliverStatus == http.StatusAccepted {
				_, _ = w.Write([]byte(`{"delivery_id":"delivery_test","status":"queued"}`))
			}
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/subscriptions/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected relay request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(relay.Close)
	settings := defaultNotifySettings()
	var err error
	settings.relay, err = newNotifyRelayClient(relay.URL, relay.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	settings.relayAnalyzerID = "analyzer_test"
	settings.relayCredential = "staging-credential"
	settings.relayOrigin = settings.relay.origin
	f := newNotifyFixture(t, settings)
	pat := f.watcher(t, "pat@example.org", "Pat", evPkA)
	binding, err := f.st.StagePushBinding(settings.relayAnalyzerID, "installation_test", pat.me.ID, "binding_test", "proof_hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ActivatePushBinding(binding, "subscription_test", f.clk.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	return f, pat, requests
}

// queueNotHeard queues one delivery: the watched node goes quiet. Reading
// the queue claims the job for its lease (users.JobLease), so the clock moves
// past it for dispatch to find the job again.
func queueNotHeard(t *testing.T, f *notifyFixture) {
	t.Helper()
	f.setNode(evPkA, "Alpha", "companion", time.Hour, nil)
	f.tick()
	f.clk.Advance(25 * time.Hour)
	f.tick()
	jobs, err := f.st.DuePushJobs("analyzer_test", f.clk.Now(), 25)
	if err != nil || len(jobs) != 1 || jobs[0].Operation != "deliver" {
		t.Fatalf("queued %+v, %v; want one delivery", jobs, err)
	}
	f.clk.Advance(testJobLease)
}

// TestDispatchLogsOnlyFinishedDeliveries pins which finished push jobs the
// admin usage counts: deliveries the relay took or refused for good, not
// revokes and not jobs that stopped being eligible.
func TestDispatchLogsOnlyFinishedDeliveries(t *testing.T) {
	for _, tc := range []struct {
		name            string
		deliverStatus   int
		setup           func(t *testing.T, f *notifyFixture, pat *client)
		wantRequest     string
		wantSent, wantF int
	}{
		{"accepted delivery is logged as sent", http.StatusAccepted,
			func(t *testing.T, f *notifyFixture, _ *client) { queueNotHeard(t, f) },
			"POST /v1/deliveries", 1, 0},
		{"delivery the relay refuses for good is logged as failed", http.StatusBadRequest,
			func(t *testing.T, f *notifyFixture, _ *client) { queueNotHeard(t, f) },
			"POST /v1/deliveries", 0, 1},
		{"revoke is not logged", http.StatusAccepted,
			func(t *testing.T, f *notifyFixture, pat *client) {
				if err := f.st.RevokePushBinding("analyzer_test", "installation_test", pat.me.ID); err != nil {
					t.Fatal(err)
				}
			},
			"DELETE /v1/subscriptions/subscription_test", 0, 0},
		// Removing the watch or the event deletes queued jobs by trigger, so a
		// disabled account is the job that reaches dispatchJob but is not eligible.
		{"delivery no longer eligible is not logged", http.StatusAccepted,
			func(t *testing.T, f *notifyFixture, pat *client) {
				queueNotHeard(t, f)
				if err := f.st.SetStatus(pat.me.ID, users.StatusDisabled); err != nil {
					t.Fatal(err)
				}
				if jobs, err := f.st.DuePushJobs("analyzer_test", f.clk.Now(), 25); err != nil || len(jobs) != 1 {
					t.Fatalf("disabling the account removed the job (%d, %v): the case no longer reaches dispatchJob", len(jobs), err)
				}
				f.clk.Advance(testJobLease)
			},
			"", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, pat, requests := pushDispatchFixture(t, tc.deliverStatus)
			tc.setup(t, f, pat)
			if err := relayDest(f.n).dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			var got []string
			for len(requests) > 0 {
				got = append(got, <-requests)
			}
			if want := []string{tc.wantRequest}; tc.wantRequest == "" && len(got) != 0 ||
				tc.wantRequest != "" && (len(got) != 1 || got[0] != want[0]) {
				t.Fatalf("relay requests %q, want %q", got, tc.wantRequest)
			}
			if jobs, err := f.st.DuePushJobs("analyzer_test", f.clk.Now(), 25); err != nil || len(jobs) != 0 {
				t.Fatalf("dispatch left %d jobs: %v", len(jobs), err)
			}
			sum, err := f.st.PushSummaryFor("analyzer_test", f.clk.Now().Add(-time.Hour), 7*24*time.Hour)
			if err != nil || sum.Delivered != tc.wantSent || sum.Failed != tc.wantF {
				t.Fatalf("logged %d sent, %d failed (%v); want %d, %d", sum.Delivered, sum.Failed, err, tc.wantSent, tc.wantF)
			}
		})
	}
}
