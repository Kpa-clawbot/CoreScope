package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/users"
)

func writeLegacyRelayFile(t *testing.T, path string, mode os.FileMode, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // past the umask
		t.Fatal(err)
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// legacyRelayService is an auth service with notifications on over a fresh
// users.db.
func legacyRelayService(t *testing.T) *authService {
	t.Helper()
	a, _ := newTestAuthService(t, "admin@example.org")
	a.set.notify = defaultNotifySettings()
	return a
}

func TestPushRelayPendingPathsAreScopedToTheRelay(t *testing.T) {
	dbPath := t.TempDir() + "/users.db"
	first := relayPendingPath(dbPath, "https://push.nodescope.app")
	second := relayPendingPath(dbPath, "https://relay.example.org")
	if first == second || !strings.HasPrefix(first, dbPath+".push-relay-pending-") || !strings.HasSuffix(first, ".json") {
		t.Fatalf("pending paths do not isolate relays: %s, %s", first, second)
	}
	if first != relayPendingPath(dbPath, "https://push.nodescope.app") {
		t.Fatal("pending path is not stable for one relay")
	}
}

// The files of an older version become the shared state once, and are
// removed; a pending file of an unknown relay stays.
func TestLegacyRelayFilesImportedOnce(t *testing.T) {
	skipLegacyRelayModeOnWindows(t)
	a := legacyRelayService(t)
	db := a.set.dbPath
	sender := strings.Repeat("s", 43)
	pendingCredential := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("p", 32)))
	writeLegacyRelayFile(t, relayEnrollmentPath(db), 0o600, legacyRelayEnrollment{PublicOrigin: testBase,
		RelayOrigin: "https://push.nodescope.app", AnalyzerID: "an_legacy", SenderCredential: sender, Platforms: []string{"ios"}})
	writeLegacyRelayFile(t, relayLifecyclePath(db), 0o600, legacyRelayLifecycle{PublicOrigin: testBase,
		RelayOrigin: "https://push.nodescope.app", AnalyzerID: "an_legacy", Phase: relayDeliveryPaused})
	presetPending := relayPendingPath(db, "https://push.nodescope.app")
	writeLegacyRelayFile(t, presetPending, 0o600, legacyRelayPending{PublicOrigin: testBase, SenderCredential: pendingCredential})
	unknownPending := relayPendingPath(db, "https://unknown.example.org")
	writeLegacyRelayFile(t, unknownPending, 0o600, legacyRelayPending{PublicOrigin: testBase, SenderCredential: pendingCredential})

	logs := captureLog(func() { a.startRelayState(nil) })
	st, err := a.st.RelayState()
	if err != nil || st.Revision != 1 || st.Phase != users.RelayPaused || st.Enrollment == nil ||
		st.Enrollment.AnalyzerID != "an_legacy" || st.Enrollment.SenderCredential != sender || strings.Join(st.Enrollment.Platforms, ",") != "ios" {
		t.Fatalf("imported state: %+v, %v", st, err)
	}
	if p, ok, err := a.st.RelayPendingFor("https://push.nodescope.app"); err != nil || !ok || p.SenderCredential != pendingCredential || p.PublicOrigin != testBase {
		t.Fatalf("imported pending: %+v %v %v", p, ok, err)
	}
	for _, path := range []string{relayEnrollmentPath(db), relayLifecyclePath(db), presetPending} {
		if fileExists(path) {
			t.Errorf("imported file %s was not removed", path)
		}
	}
	if !fileExists(unknownPending) || !strings.Contains(logs, unknownPending+" was not imported") || !strings.Contains(logs, "holds a push relay credential and can be deleted") {
		t.Fatalf("pending file of an unknown relay: exists %v, log %q", fileExists(unknownPending), logs)
	}
	if a.relaySettings().relayAnalyzerID != "an_legacy" || !a.relayDeliveryPaused() || a.relayDelivery.hold.Load() {
		t.Fatal("the imported state is not in effect")
	}

	// The next start leaves the store alone.
	b := newAuthService(a.set, a.st, a.mail)
	b.startRelayState(nil)
	if st2, err := b.st.RelayState(); err != nil || st2.Revision != 1 {
		t.Fatalf("second start changed the state: %+v, %v", st2, err)
	}
}

// A file that cannot be imported is kept, and delivery is paused here.
func TestLegacyRelayImportFailureKeepsFilesAndPauses(t *testing.T) {
	a := legacyRelayService(t)
	relay := newTestNotifyRelayClient(t, func(http.ResponseWriter, *http.Request) {})
	a.set.notify.relay, a.set.notify.relayOrigin, a.set.notify.relayAnalyzerID = relay, relay.origin, "an_manual"
	db := a.set.dbPath
	// Readable by others: refused, as the old server refused it.
	writeLegacyRelayFile(t, relayLifecyclePath(db), 0o644, legacyRelayLifecycle{PublicOrigin: testBase,
		RelayOrigin: relay.origin, AnalyzerID: "an_manual", Phase: relayDeliveryPaused})
	logs := captureLog(func() { a.startRelayState(nil) })
	if !strings.Contains(logs, "files kept, push delivery paused") {
		t.Fatalf("failure not logged: %q", logs)
	}
	if !fileExists(relayLifecyclePath(db)) {
		t.Fatal("a file that failed to import was removed")
	}
	if st, err := a.st.RelayState(); err != nil || st.Revision != 0 {
		t.Fatalf("a failed import wrote state: %+v, %v", st, err)
	}
	if !a.relayDeliveryPaused() {
		t.Fatal("a failed import did not pause delivery")
	}
	// The hold stops this replica's sending, not the queueing: the shared
	// state is active, so its events are staged for whichever replica sends.
	d := &relayDestination{a: a, now: a.now}
	d.beginTick()
	var out users.NotifyOutbox
	d.stage(offlineChange(1, a.now()), &out)
	if len(out.PushEvents) != 1 || out.PushAnalyzerID != "an_manual" {
		t.Fatalf("a held replica dropped push events: %+v", out)
	}
	if !a.relayPausedIn(a.relaySnap()) {
		t.Fatal("a held replica would send")
	}
	// The admin's resume lifts the hold.
	if err := a.setRelayDeliveryPaused(false); err != nil {
		t.Fatal(err)
	}
	if a.relayDeliveryPaused() {
		t.Fatal("resume did not lift the hold")
	}
}

// With state in the store the legacy files are left alone and ignored.
func TestLegacyRelayFilesIgnoredWithStateInStore(t *testing.T) {
	a := legacyRelayService(t)
	if _, err := a.st.SetRelayState(0, users.RelayState{Phase: users.RelayPaused}, a.now()); err != nil {
		t.Fatal(err)
	}
	db := a.set.dbPath
	writeLegacyRelayFile(t, relayEnrollmentPath(db), 0o600, legacyRelayEnrollment{PublicOrigin: testBase,
		RelayOrigin: "https://push.nodescope.app", AnalyzerID: "an_legacy", SenderCredential: strings.Repeat("s", 43)})
	logs := captureLog(func() { a.startRelayState(nil) })
	if strings.Count(logs, relayEnrollmentPath(db)+" was not imported (the accounts database already holds") != 1 || !fileExists(relayEnrollmentPath(db)) {
		t.Fatalf("files with state in the store: exists %v, log %q", fileExists(relayEnrollmentPath(db)), logs)
	}
	if st, err := a.st.RelayState(); err != nil || st.Revision != 1 || st.Enrollment != nil || a.relayDelivery.hold.Load() {
		t.Fatalf("state changed: %+v, %v", st, err)
	}
}

// A legacy enrollment file never prunes a manual relay's devices: with a
// manual pushRelay in config.json it is not imported, and the manual
// analyzer's bindings survive startup.
func TestLegacyEnrollmentFileIgnoredWithManualRelay(t *testing.T) {
	skipLegacyRelayModeOnWindows(t)
	a := legacyRelayService(t)
	relay := newTestNotifyRelayClient(t, func(http.ResponseWriter, *http.Request) {})
	a.set.notify.relay, a.set.notify.relayOrigin, a.set.notify.relayAnalyzerID = relay, relay.origin, "an_manual"
	pat, err := a.st.CreatePending("pat@example.org", "Pat", "x")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.Activate(pat.ID, users.RoleUser, nil); err != nil {
		t.Fatal(err)
	}
	binding, err := a.st.StagePushBinding("an_manual", "phone", pat.ID, "binding", "proof")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.ActivatePushBinding(binding, "sub", a.now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	db := a.set.dbPath
	writeLegacyRelayFile(t, relayEnrollmentPath(db), 0o600, legacyRelayEnrollment{PublicOrigin: testBase,
		RelayOrigin: "https://push.nodescope.app", AnalyzerID: "an_legacy", SenderCredential: strings.Repeat("s", 43)})
	writeLegacyRelayFile(t, relayLifecyclePath(db), 0o600, legacyRelayLifecycle{PublicOrigin: testBase,
		RelayOrigin: relay.origin, AnalyzerID: "an_manual", Phase: relayDeliveryPaused})
	logs := captureLog(func() {
		a.startRelayState(&NotificationsConfig{PushRelay: &NotifyRelayConfig{AnalyzerID: "an_manual"}})
	})
	if got, err := a.st.PushBindingsFor(pat.ID); err != nil || len(got) != 1 || got[0].AnalyzerID != "an_manual" {
		t.Fatalf("the manual relay's bindings after startup: %+v, %v", got, err)
	}
	st, err := a.st.RelayState()
	if err != nil || st.Enrollment != nil || st.Phase != users.RelayPaused {
		t.Fatalf("imported state: %+v, %v; want the manual relay's pause only", st, err)
	}
	if !fileExists(relayEnrollmentPath(db)) || fileExists(relayLifecyclePath(db)) ||
		!strings.Contains(logs, "config.json configures a manual push relay") {
		t.Fatalf("enrollment kept %v, lifecycle kept %v, log %q", fileExists(relayEnrollmentPath(db)), fileExists(relayLifecyclePath(db)), logs)
	}
}

// An enrollment file made for another public origin is not imported either.
func TestLegacyEnrollmentFileIgnoredForAnotherOrigin(t *testing.T) {
	skipLegacyRelayModeOnWindows(t)
	a := legacyRelayService(t)
	db := a.set.dbPath
	writeLegacyRelayFile(t, relayEnrollmentPath(db), 0o600, legacyRelayEnrollment{PublicOrigin: "https://old.example.org",
		RelayOrigin: "https://push.nodescope.app", AnalyzerID: "an_old", SenderCredential: strings.Repeat("s", 43)})
	logs := captureLog(func() { a.startRelayState(nil) })
	if st, err := a.st.RelayState(); err != nil || st.Revision != 0 {
		t.Fatalf("state written: %+v, %v", st, err)
	}
	if !fileExists(relayEnrollmentPath(db)) || !strings.Contains(logs, "another public origin") || a.relayDelivery.hold.Load() {
		t.Fatalf("file kept %v, log %q", fileExists(relayEnrollmentPath(db)), logs)
	}
}

// The legacy import accepts only files no one but the owner can read
// (Perm()&0o077 == 0), and Go on Windows reports every file as 0666 or 0444,
// so there it refuses them all and keeps them in place, as master did.
func skipLegacyRelayModeOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports no owner-only file mode, so legacy relay files are kept, not imported")
	}
}
