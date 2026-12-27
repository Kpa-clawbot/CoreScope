package main

// Push relay and Pushover state shared by two server replicas on one
// PostgreSQL account store (#2396). Each test skips without
// CORESCOPE_TEST_PG_DSN.

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/meshcore-analyzer/users"
)

// pgRelayReplica is one server replica: its auth service, routes and clock
// (shared with the other replica).
type pgRelayReplica struct {
	*authFixture
	a   *authService
	clk *notifyClock
}

// newPGRelayReplicas builds two replicas on one fresh Postgres store with
// notifications set to ns and, unless keyless, the same encryption key.
func newPGRelayReplicas(t *testing.T, ns func() notifySettings, keyless bool) []*pgRelayReplica {
	t.Helper()
	stores := pgReplicaStores(t, 2)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(0xa0 + i)
	}
	clk := &notifyClock{t: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
	var out []*pgRelayReplica
	for _, st := range stores {
		set := testUserMgmtSettings(t, "admin@example.org")
		set.notify = ns()
		if !keyless {
			set.accountsKey = key
			if err := setAccountsKey(st, key); err != nil {
				t.Fatal(err)
			}
		}
		st.SetClock(clk.Now)
		a, fake := newTestAuthServiceOn(t, set, st)
		src := &fakeNotifySource{isReady: true, hs: (&Config{}).GetHealthThresholds(), low: 3300,
			nodeMap: map[string]notifyNode{}, heard: map[string]time.Time{}, newestAt: clk.Now}
		a.notify = newNotifier(a, src, clk.Now)
		srv := &Server{cfg: &Config{APIKey: testAPIKey}, perfStats: NewPerfStats(), auth: a}
		r := mux.NewRouter()
		srv.registerAuthRoutes(r)
		out = append(out, &pgRelayReplica{authFixture: &authFixture{srv: srv, router: r, fake: fake, st: st}, a: a, clk: clk})
	}
	return out
}

func enabledNotifySettings() notifySettings { return defaultNotifySettings() }

// The relay calls the enrollment proof route back on whichever replica its
// request reaches: here the other one.
func TestPGRelayProofAnsweredByAnotherReplica(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	a, b := r[0], r[1]
	const path = "/api/admin/notifications/push-relay"
	const proofPath = "/api/push-relay/enrollment-proof"
	const relayOrigin = "https://relay.example.org"
	admin := a.registerAndActivate(t, "admin@example.org", "Admin", pw)
	if w := b.do(http.MethodGet, proofPath+"?challenge="+strings.Repeat("A", 43), nil); w.Code != http.StatusNotFound {
		t.Fatalf("idle proof on the other replica = %d", w.Code)
	}
	var proofs atomic.Int32
	a.a.relayEnrollment.transport = enrollmentRelayTransport(func(req *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch req.URL.Path {
		case "/v1/analyzers/self-enroll":
			var body notifyRelaySelfEnrollmentRequest
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			challenge := []byte(strings.Repeat("z", 32))
			proof := b.serve(http.MethodGet, proofPath+"?challenge="+base64.RawURLEncoding.EncodeToString(challenge), nil)
			var result struct{ Signature string }
			if proof.Code != http.StatusOK || json.Unmarshal(proof.Body.Bytes(), &result) != nil {
				t.Errorf("proof on the other replica returned %d", proof.Code)
			}
			sig, _ := base64.RawURLEncoding.DecodeString(result.Signature)
			pub, _ := base64.RawURLEncoding.DecodeString(body.PublicKey)
			if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(pub), relayProofMessage(relayOrigin, challenge), sig) {
				t.Error("the other replica's proof does not verify with the enrolling request's key")
			}
			proofs.Add(1)
			writeJSONStatus(w, http.StatusCreated, notifyRelayEnrollment{AnalyzerID: "an_replicas", SenderCredential: body.SenderCredential})
		case "/v1/analyzer":
			if p := b.serve(http.MethodGet, proofPath+"?challenge="+strings.Repeat("A", 43), nil); p.Code != http.StatusNotFound {
				t.Errorf("proof still answers on the other replica after the relay's response: %d", p.Code)
			}
			writeJSON(w, notifyRelayAnalyzer{AnalyzerID: "an_replicas", Origin: testBase, ContractVersion: 1})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		return w.Result(), nil
	})
	w := a.do(http.MethodPost, path, struct {
		RelayOrigin string `json:"relayOrigin"`
	}{relayOrigin}, as(admin))
	if w.Code != http.StatusOK || proofs.Load() != 1 {
		t.Fatalf("enroll: HTTP %d %s, proofs %d", w.Code, w.Body.String(), proofs.Load())
	}
	// The other replica sees the enrollment, and the pending row is gone.
	var status relayEnrollmentStatus
	if w := b.do(http.MethodGet, path, nil, as(admin)); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil ||
		status.State != "connected" || status.AnalyzerID != "an_replicas" {
		t.Fatalf("other replica status: HTTP %d %+v", w.Code, status)
	}
	if _, ok, err := b.st.RelayPendingFor(relayOrigin); err != nil || ok {
		t.Fatalf("pending enrollment left: %v %v", ok, err)
	}
}

// Without an encryption key a Postgres store refuses the credential, and
// the admin is told why before the relay is contacted.
func TestPGRelayEnableWithoutKeyExplains(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, true)
	a := r[0]
	admin := a.registerAndActivate(t, "admin@example.org", "Admin", pw)
	a.a.relayEnrollment.transport = enrollmentRelayTransport(func(req *http.Request) (*http.Response, error) {
		t.Errorf("relay contacted without a usable store: %s", req.URL.Path)
		return httptest.NewRecorder().Result(), nil
	})
	w := a.do(http.MethodPost, "/api/admin/notifications/push-relay", struct {
		RelayOrigin string `json:"relayOrigin"`
	}{"https://relay.example.org"}, as(admin))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "encryptionKey") {
		t.Fatalf("enable without a key: HTTP %d %s", w.Code, w.Body.String())
	}
}

// The recovery from a lost or changed encryption key
// (TestPushRelayUnreadableCredential) with the accounts in Postgres. A
// removed key is not a case here: Postgres stores no credential without one.
func TestPGRelayUnreadableCredential(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	testRelayUnreadableCredential(t, r[0].authFixture, "admin@example.org", testRelayKey(0xa1), testRelayKey(0xb2))
}

// pgEnrolledRelay enrolls both replicas' analyzer with a test relay and
// returns its call counter; user pat watches evPkA with a linked device.
func pgEnrolledRelay(t *testing.T, r []*pgRelayReplica) (calls *atomic.Int32, uid int64) {
	t.Helper()
	calls = &atomic.Int32{}
	relay := newTestNotifyRelayClient(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	for _, rep := range r {
		rep.a.relayEnrollment.transport = relay.http.Transport
	}
	if err := r[0].a.activateRelayEnrollment(relay.origin, nil, "an_shared", strings.Repeat("s", 43)); err != nil {
		t.Fatal(err)
	}
	uid = pgWatcher(t, r[0].st, "pat@example.org", evPkA)
	binding, err := r[0].st.StagePushBinding("an_shared", "phone", uid, "binding", "proof")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r[0].st.ActivatePushBinding(binding, "sub_phone", r[0].clk.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	return calls, uid
}

func offlineChange(uid int64, at time.Time) notifyChanges {
	return notifyChanges{
		byUser:   map[int64][]notifyChange{uid: {{Event: users.NotifyNodeOffline, Subject: evPkA, Name: "Alpha", To: users.NotifyBad, At: at}}},
		accounts: map[int64]users.User{uid: {ID: uid, Status: users.StatusActive}},
		nodes:    map[string]notifyNode{},
	}
}

// A pause on replica A stops replica B: its next dispatch pass sends
// nothing (not even a queued revoke), and a tick B began before the pause
// queues no push.
func TestPGRelayPauseOnOneReplicaStopsTheOther(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	a, b := r[0], r[1]
	calls, uid := pgEnrolledRelay(t, r)
	dB := &relayDestination{a: b.a, now: b.clk.Now}

	// Control: a tick on B queues the push.
	dB.beginTick()
	var out users.NotifyOutbox
	dB.stage(offlineChange(uid, b.clk.Now()), &out)
	if err := b.st.ApplyNotifyChanges(nil, nil, out); err != nil {
		t.Fatal(err)
	}
	if jobs, err := b.st.DuePushJobs("an_shared", b.clk.Now(), 10); err != nil || len(jobs) != 1 {
		t.Fatalf("control tick queued %d jobs: %v", len(jobs), err)
	}
	b.clk.Advance(testJobLease) // the inspection claimed it

	// A tick B began before A's pause queues nothing.
	dB.beginTick()
	if err := a.a.setRelayDeliveryPaused(true); err != nil {
		t.Fatal(err)
	}
	out = users.NotifyOutbox{}
	dB.stage(offlineChange(uid, b.clk.Now()), &out)
	if err := b.st.ApplyNotifyChanges(nil, nil, out); err != nil {
		t.Fatal(err)
	}
	if err := b.st.RevokePushBinding("an_shared", "phone", uid); err != nil {
		t.Fatal(err)
	}
	if b.a.relayDeliveryPaused() {
		t.Fatal("test premise: B's cache already shows the pause")
	}
	if err := dB.dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || !b.a.relayDeliveryPaused() {
		t.Fatalf("B sent %d relay requests after A paused (B paused: %v)", calls.Load(), b.a.relayDeliveryPaused())
	}
	if jobs, err := b.st.DuePushJobs("an_shared", b.clk.Now(), 10); err != nil || len(jobs) != 1 || jobs[0].Operation != "revoke" {
		t.Fatalf("after the pause: %+v, %v; want only the revoke", jobs, err)
	}
	b.clk.Advance(testJobLease)

	if err := a.a.setRelayDeliveryPaused(false); err != nil {
		t.Fatal(err)
	}
	if err := dB.dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("B sent %d relay requests after A resumed; want the revoke", calls.Load())
	}
}

// A transition from a stale read loses: the caller gets errRelayStateChanged
// and its cache holds the newer state.
func TestPGRelayStaleWriteConflicts(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	a, b := r[0], r[1]
	pgEnrolledRelay(t, r)
	stale, err := b.a.reloadRelayState()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.a.setRelayDeliveryPaused(true); err != nil {
		t.Fatal(err)
	}
	_, err = b.a.writeRelayState(stale.state.Revision, stale.state.Enrollment, relayDeliveryDisconnecting)
	if !errors.Is(err, errRelayStateChanged) {
		t.Fatalf("stale write = %v", err)
	}
	if !b.a.relayDeliveryPaused() || b.a.relayDisconnectPending() {
		t.Fatal("the losing replica did not pick up the winning state")
	}
	if st, err := b.st.RelayState(); err != nil || st.Phase != users.RelayPaused {
		t.Fatalf("stored state: %+v, %v", st, err)
	}
}

// One replica drains each queue: the one holding its lock.
func TestPGQueueDispatchRunsOnOneReplica(t *testing.T) {
	fake := newFakePushover(t)
	r := newPGRelayReplicas(t, func() notifySettings { return pushoverNotifySettings(fake, 100) }, false)
	a, b := r[0], r[1]
	calls, uid := pgEnrolledRelay(t, r)
	if err := b.st.RevokePushBinding("an_shared", "phone", uid); err != nil {
		t.Fatal(err)
	}
	if _, err := b.st.SetPushoverKey(uid, testPushoverKey); err != nil {
		t.Fatal(err)
	}
	msg := b.a.pushoverMessage(uid, []notifyChange{{Event: users.NotifyNodeOffline, Subject: evPkA, Name: "Alpha", To: users.NotifyBad, At: b.clk.Now()}}, b.clk.Now())
	if err := b.st.ApplyNotifyChanges(nil, nil, pushoverOutbox(msg)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var releases []func()
	for _, name := range []string{pushDispatchJobName, pushoverDispatchJobName} {
		release, ok, err := a.st.TryExclusive(ctx, name)
		if err != nil || !ok {
			t.Fatalf("TryExclusive %s: %v %v", name, ok, err)
		}
		releases = append(releases, release)
	}
	push := &relayDestination{a: b.a, now: b.clk.Now}
	pushover := &pushoverDestination{a: b.a, now: b.clk.Now}
	dispatchBoth := func() {
		t.Helper()
		if err := push.dispatch(ctx); err != nil {
			t.Fatal(err)
		}
		if err := pushover.dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	dispatchBoth()
	if calls.Load() != 0 || len(fake.sent()) != 0 {
		t.Fatalf("B drained a queue A holds: relay %d, Pushover %d", calls.Load(), len(fake.sent()))
	}
	for _, release := range releases {
		release()
	}
	dispatchBoth()
	if calls.Load() != 1 || len(fake.sent()) != 1 {
		t.Fatalf("B did not drain the queues once free: relay %d, Pushover %d", calls.Load(), len(fake.sent()))
	}
}

// The lock of one installation's device change holds across replicas.
func TestPGPushDeviceChangeLockedAcrossReplicas(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	a, b := r[0], r[1]
	pgEnrolledRelay(t, r)
	pat := a.registerAndActivate(t, "quinn@example.org", "Quinn", pw)
	release, ok, err := a.st.TryExclusive(context.Background(), pushDeviceLockName(notifyPushDeviceKey{"an_shared", "tablet"}))
	if err != nil || !ok {
		t.Fatalf("TryExclusive: %v %v", ok, err)
	}
	w := b.do(http.MethodPut, "/api/account/notifications/devices/tablet", map[string]string{"proof": strings.Repeat("p", 43)}, as(pat))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("link during another replica's change: HTTP %d", w.Code)
	}
	if w := b.do(http.MethodDelete, "/api/account/notifications/devices/tablet", nil, as(pat)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unlink during another replica's change: HTTP %d", w.Code)
	}
	release()
	if w := b.do(http.MethodDelete, "/api/account/notifications/devices/tablet", nil, as(pat)); w.Code != http.StatusNoContent {
		t.Fatalf("unlink after the change: HTTP %d", w.Code)
	}
}

// A "Connect Pushover" round trip started on one replica finishes on the
// other, once.
func TestPGPushoverConnectAcrossReplicas(t *testing.T) {
	fake := newFakePushover(t)
	r := newPGRelayReplicas(t, func() notifySettings {
		ns := pushoverNotifySettings(fake, 100)
		ns.pushover.subscriptionCode, ns.pushover.subscribeBase = "Mesh-abc", "https://pushover.test/subscribe/"
		return ns
	}, false)
	a, b := r[0], r[1]
	pat := a.registerAndActivate(t, "pat@example.org", "Pat", pw)
	w := a.do(http.MethodPost, "/api/account/notifications/pushover/subscribe", nil, as(pat))
	var out struct{ URL string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	u, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(u.Query().Get("success"), testBase+"/api/account/notifications/pushover/subscribed/")
	back := func(rep *pgRelayReplica) string {
		w := rep.do(http.MethodGet, "/api/account/notifications/pushover/subscribed/"+token+"?pushover_user_key="+testPushoverKey, nil, as(pat))
		return strings.TrimPrefix(w.Header().Get("Location"), testBase+"/#/account?section=notifications&pushover=")
	}
	if got := back(b); got != "connected" {
		t.Fatalf("finish on the other replica = %s", got)
	}
	if got := back(a); got != "expired" {
		t.Fatalf("second use on the starting replica = %s", got)
	}
	if p, ok, _ := b.st.PushoverFor(pat.me.ID); !ok || p.UserKey != testPushoverKey {
		t.Fatalf("saved: %+v", p)
	}
}

// A pause on A while B is in the middle of a pass stops B after the send in
// progress: B re-reads the shared state before each job.
func TestPGRelayPauseStopsARunningPass(t *testing.T) {
	r := newPGRelayReplicas(t, enabledNotifySettings, false)
	a, b := r[0], r[1]
	started, resume := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	relay := newTestNotifyRelayClient(t, func(w http.ResponseWriter, req *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-resume
		}
		w.WriteHeader(http.StatusNoContent)
	})
	for _, rep := range r {
		rep.a.relayEnrollment.transport = relay.http.Transport
	}
	if err := a.a.activateRelayEnrollment(relay.origin, nil, "an_shared", strings.Repeat("s", 43)); err != nil {
		t.Fatal(err)
	}
	uid := pgWatcher(t, a.st, "pat@example.org", evPkA)
	// Three queued revokes: a pause keeps them, so only the per-job check
	// can stop the pass.
	for _, device := range []string{"one", "two", "three"} {
		binding, err := a.st.StagePushBinding("an_shared", device, uid, "binding_"+device, "proof_"+device)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.st.ActivatePushBinding(binding, "sub_"+device, a.clk.Now().Add(48*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := a.st.RevokePushBinding("an_shared", device, uid); err != nil {
			t.Fatal(err)
		}
	}
	dB := &relayDestination{a: b.a, now: b.clk.Now}
	done := make(chan error, 1)
	go func() { done <- dB.dispatch(context.Background()) }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("B's pass never sent")
	}
	if err := a.a.setRelayDeliveryPaused(true); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("B sent %d jobs; want only the one in progress when A paused", calls.Load())
	}
}
