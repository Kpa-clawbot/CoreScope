package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshcore-analyzer/users"
)

type enrollmentRelayTransport func(*http.Request) (*http.Response, error)

func (f enrollmentRelayTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPushRelayAdminEnrollment(t *testing.T) {
	t.Run("NodeScope preset", func(t *testing.T) {
		testRelayAdminEnrollment(t, nil, "https://push.nodescope.app", "https://push.nodescope.app", "ios,android")
	})
	t.Run("custom relay", func(t *testing.T) {
		testRelayAdminEnrollment(t, nil, " https://Relay.Example.org/ ", "https://relay.example.org", "ios,android")
	})
	t.Run("preset entered with its default port", func(t *testing.T) {
		testRelayAdminEnrollment(t, nil, "https://PUSH.nodescope.app:443", "https://push.nodescope.app", "ios,android")
	})
	t.Run("custom relay on another port", func(t *testing.T) {
		testRelayAdminEnrollment(t, nil, "https://relay.example.org:8443", "https://relay.example.org:8443", "ios,android")
	})
	t.Run("origin locked in the server configuration", func(t *testing.T) {
		lock := func(a *authService) {
			a.set.selfEnrollOrigin, a.set.selfEnrollPlatforms = "https://push-staging.nodescope.app", []string{"android"}
		}
		testRelayAdminEnrollment(t, lock, "", "https://push-staging.nodescope.app", "android")
	})
}

func testRelayAdminEnrollment(t *testing.T, setup func(*authService), requested, relayOrigin, wantPlatforms string) {
	t.Helper()
	const adminEmail = "admin-enrollment@example.org"
	const path = "/api/admin/notifications/push-relay"
	const proofPath = "/api/push-relay/enrollment-proof"
	f := newAuthFixture(t, adminEmail)
	a := f.srv.auth
	a.set.notify.enabled = true
	if setup != nil {
		setup(a)
	}
	locked := a.set.selfEnrollOrigin != ""
	enable := struct {
		RelayOrigin string `json:"relayOrigin"`
	}{requested}
	admin := f.registerAndActivate(t, adminEmail, "Admin", pw)
	member := f.registerAndActivate(t, "member-enrollment@example.org", "Member", pw)
	if w := f.do(http.MethodGet, path, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", w.Code)
	}
	w := f.do(http.MethodGet, path, nil, as(admin))
	var status relayEnrollmentStatus
	wantStatusOrigin := ""
	if locked {
		wantStatusOrigin = relayOrigin
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); w.Code != http.StatusOK || err != nil || status.State != "available" ||
		status.RelayOrigin != wantStatusOrigin || status.OriginLocked != locked || (len(status.Presets) == 0) == !locked {
		t.Fatalf("available status: HTTP %d, %+v, %v", w.Code, status, err)
	}
	if w := f.do(http.MethodPost, path, enable, as(member)); w.Code != http.StatusForbidden {
		t.Fatalf("member enroll = %d", w.Code)
	}
	if w := f.do(http.MethodPost, path, enable, as(admin), header(csrfHeader, "invalid")); w.Code != http.StatusForbidden {
		t.Fatalf("enroll without valid CSRF = %d", w.Code)
	}
	// The query is checked before the store: a well-formed challenge is
	// needed to see that no enrollment is in progress.
	idleProof := proofPath + "?challenge=" + strings.Repeat("A", 43)
	if w := f.do(http.MethodGet, proofPath, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("proof without a challenge = %d", w.Code)
	}
	if w := f.do(http.MethodGet, idleProof, nil); w.Code != http.StatusNotFound {
		t.Fatalf("idle public proof = %d", w.Code)
	}

	var savedCredential string
	attempts := 0
	a.relayEnrollment.transport = enrollmentRelayTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Scheme+"://"+r.URL.Host != relayOrigin {
			t.Errorf("unexpected relay origin: %s", r.URL.Host)
		}
		switch r.URL.Path {
		case "/v1/analyzers/self-enroll":
			attempts++
			var req notifyRelaySelfEnrollmentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Origin != testBase {
				t.Errorf("invalid enrollment body: %v", err)
			}
			if attempts == 1 {
				savedCredential = req.SenderCredential
				writeJSONStatus(w, http.StatusServiceUnavailable, struct{}{})
				break
			}
			if req.SenderCredential == "" || req.SenderCredential != savedCredential {
				t.Error("retry did not preserve the pending sender credential")
			}
			challenge := []byte(strings.Repeat("c", 32))
			proof := f.serve(http.MethodGet, proofPath+"?challenge="+base64.RawURLEncoding.EncodeToString(challenge), nil)
			var result struct{ Signature string }
			if proof.Code != http.StatusOK || json.Unmarshal(proof.Body.Bytes(), &result) != nil {
				t.Errorf("proof request returned %d", proof.Code)
			}
			sig, _ := base64.RawURLEncoding.DecodeString(result.Signature)
			key, _ := base64.RawURLEncoding.DecodeString(req.PublicKey)
			if len(key) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(key), relayProofMessage(relayOrigin, challenge), sig) {
				t.Error("relay challenge signature does not match the enrollment key and relay")
			}
			// A proof made for this relay must not verify anywhere else, nor as
			// a signature over the bare challenge.
			if ed25519.Verify(ed25519.PublicKey(key), challenge, sig) ||
				ed25519.Verify(ed25519.PublicKey(key), relayProofMessage("https://other-relay.example.org", challenge), sig) {
				t.Error("relay proof is not bound to the relay it was made for")
			}
			writeJSONStatus(w, http.StatusCreated, notifyRelayEnrollment{AnalyzerID: "an_test", SenderCredential: req.SenderCredential})
		case "/v1/analyzer":
			if r.Header.Get("Authorization") != "Bearer "+savedCredential {
				t.Error("verification did not use the sender credential")
			}
			// The relay has answered the enrollment: the proof route is closed.
			if p := f.serve(http.MethodGet, proofPath+"?challenge="+strings.Repeat("A", 43), nil); p.Code != http.StatusNotFound {
				t.Errorf("proof route still answers after the relay's response: %d", p.Code)
			}
			writeJSON(w, notifyRelayAnalyzer{AnalyzerID: "an_test", Origin: testBase, ContractVersion: 1})
		default:
			t.Errorf("unexpected relay request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		return w.Result(), nil
	})
	if w := f.do(http.MethodPost, path, enable, as(admin)); w.Code != http.StatusBadGateway {
		t.Fatalf("failed relay request returned %d", w.Code)
	}
	// Formerly a 0600 pending file; now a row in the store, with the proof
	// window closed once the relay answered.
	if pending, ok, err := a.st.RelayPendingFor(relayOrigin); err != nil || !ok || pending.SenderCredential != savedCredential ||
		pending.ProofSeed != nil || !pending.ProofUntil.IsZero() || pending.PublicOrigin != testBase {
		t.Fatalf("pending enrollment missing or proof still open: %+v, %v, %v", pending, ok, err)
	}
	w = f.do(http.MethodPost, path, enable, as(admin))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil ||
		status.State != "connected" || status.AnalyzerID != "an_test" || status.RelayOrigin != relayOrigin || strings.Contains(w.Body.String(), savedCredential) {
		t.Fatalf("unexpected enrollment status: HTTP %d, state %q", w.Code, status.State)
	}
	if got := strings.Join(a.relaySettings().relayPlatforms, ","); got != wantPlatforms {
		t.Fatalf("enrolled platforms = %s, want %s", got, wantPlatforms)
	}
	if _, isPreset := relayPresetFor(relayOrigin); (status.RelayName == "NodeScope") != isPreset {
		t.Fatalf("relay name %q for %s", status.RelayName, relayOrigin)
	}
	if _, ok, err := a.st.RelayPendingFor(relayOrigin); err != nil || ok {
		t.Fatalf("pending enrollment was not removed: %v, %v", ok, err)
	}
	if w := f.do(http.MethodGet, idleProof, nil); w.Code != http.StatusNotFound {
		t.Fatalf("proof survived enrollment: %d", w.Code)
	}
	if w := f.do(http.MethodPost, path, enable, as(admin)); w.Code != http.StatusOK || attempts != 2 {
		t.Fatalf("connected analyzer re-enrolled: status %d, attempts %d", w.Code, attempts)
	}
}

func TestPushRelayAdminLifecycle(t *testing.T) {
	const adminEmail = "admin-delivery@example.org"
	const path = "/api/admin/notifications/push-relay"
	f := newAuthFixture(t, adminEmail)
	a := f.srv.auth
	a.set.notify.enabled = true
	admin := f.registerAndActivate(t, adminEmail, "Admin", pw)
	member := f.registerAndActivate(t, "member-delivery@example.org", "Member", pw)
	credential := strings.Repeat("a", 43)
	if err := a.activateRelayEnrollment("https://push.nodescope.app", nil, "an_lifecycle", credential); err != nil {
		t.Fatal(err)
	}
	const otherCredential = "fixture-staging-pending"
	const otherRelay = "https://push-staging.nodescope.app"
	if err := a.st.PutRelayPending(users.RelayPending{RelayOrigin: otherRelay, PublicOrigin: testBase, SenderCredential: otherCredential}); err != nil {
		t.Fatal(err)
	}
	revokeCalls := 0
	a.relaySettings().relay.http.Transport = enrollmentRelayTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/analyzer" || r.Header.Get("Authorization") != "Bearer "+credential {
			t.Error("revocation request did not target the enrolled analyzer")
		}
		w := httptest.NewRecorder()
		revokeCalls++
		if revokeCalls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return w.Result(), nil
	})

	setPaused := func(paused bool) *httptest.ResponseRecorder {
		return f.do(http.MethodPut, path, struct {
			Paused bool `json:"paused"`
		}{paused}, as(admin))
	}
	checkStatus := func(w *httptest.ResponseRecorder, wantState string, wantPaused, wantPending bool) {
		t.Helper()
		var got relayEnrollmentStatus
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			got.State != wantState || got.Paused != wantPaused || got.DisconnectPending != wantPending {
			t.Fatalf("status HTTP %d (%+v), want %s paused=%v pending=%v", w.Code, got, wantState, wantPaused, wantPending)
		}
	}
	if w := f.do(http.MethodPut, path, struct{}{}, as(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("missing paused returned %d", w.Code)
	}
	if w := f.do(http.MethodDelete, path, nil, as(member)); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin disconnect returned %d", w.Code)
	}
	if w := f.do(http.MethodDelete, path, nil, as(admin), header(csrfHeader, "invalid")); w.Code != http.StatusForbidden {
		t.Fatalf("disconnect without valid CSRF returned %d", w.Code)
	}
	checkStatus(setPaused(true), "connected", true, false)
	checkStatus(setPaused(false), "connected", false, false)
	if revokeCalls != 0 {
		t.Fatal("pause or resume contacted the relay")
	}
	if w := f.do(http.MethodDelete, path, nil, as(admin)); w.Code != http.StatusBadGateway {
		t.Fatalf("temporary relay failure returned %d", w.Code)
	}
	checkStatus(f.do(http.MethodGet, path, nil, as(admin)), "connected", true, true)
	if w := setPaused(false); w.Code != http.StatusConflict {
		t.Fatalf("resume while disconnect pending returned %d", w.Code)
	}
	checkStatus(f.do(http.MethodDelete, path, nil, as(admin)), "available", false, false)
	if st, err := a.st.RelayState(); err != nil || st.Enrollment != nil {
		t.Fatalf("disconnected analyzer still has a saved credential: %+v, %v", st, err)
	}
	checkStatus(f.do(http.MethodDelete, path, nil, as(admin)), "available", false, false)
	if other, ok, err := a.st.RelayPendingFor(otherRelay); err != nil || !ok || other.SenderCredential != otherCredential {
		t.Fatalf("disconnect modified another relay's pending enrollment: %+v, %v, %v", other, ok, err)
	}
	if revokeCalls != 2 {
		t.Fatalf("relay received %d revoke calls, want 2", revokeCalls)
	}
}

func TestPushRelayPendingCredentialsAreScopedToTheRelay(t *testing.T) {
	a := newAuthFixture(t).srv.auth
	first, err := a.relayPendingFor("https://push.nodescope.app", testBase)
	if err != nil || first.SenderCredential == "" {
		t.Fatalf("first relay credential: %v", err)
	}
	other, err := a.relayPendingFor("https://relay.example.org", testBase)
	if err != nil || other.SenderCredential == "" || other.SenderCredential == first.SenderCredential {
		t.Fatalf("second relay reused the first relay's credential: %v", err)
	}
	if got, err := a.relayPendingFor("https://push.nodescope.app", testBase); err != nil || got.SenderCredential != first.SenderCredential {
		t.Fatalf("retry did not reuse the relay's own credential: %v", err)
	}
	if _, err := a.relayPendingFor("https://push.nodescope.app", "https://other.example.org"); err == nil {
		t.Fatal("a pending credential was offered for another public origin")
	}
	// A restored backup blanks the credential: a new one replaces it.
	if err := a.st.PutRelayPending(users.RelayPending{RelayOrigin: "https://relay.example.org", PublicOrigin: testBase}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.relayPendingFor("https://relay.example.org", testBase); err != nil || got.SenderCredential == "" || got.SenderCredential == other.SenderCredential {
		t.Fatalf("blanked pending credential: %+v, %v", got, err)
	}
}

func TestPushRelaySelfEnrollChoice(t *testing.T) {
	f := newAuthFixture(t)
	a := f.srv.auth
	if got := a.relayEnrollmentStatus(); got.State != "notifications_disabled" {
		t.Fatalf("disabled notifications: %+v", got)
	}
	a.set.notify.enabled = true
	got := a.relayEnrollmentStatus()
	if got.State != "available" || got.RelayOrigin != "" || got.OriginLocked || len(got.Presets) != 1 || got.Presets[0].Name != "NodeScope" {
		t.Fatalf("available without a lock: %+v", got)
	}
	for _, tc := range []struct{ requested, origin, platforms string }{
		{"https://push.nodescope.app", "https://push.nodescope.app", "ios,android"},
		{"https://Push.NodeScope.app/", "https://push.nodescope.app", "ios,android"},
		{"https://relay.example.org:8443", "https://relay.example.org:8443", "ios,android"},
		{"", "", ""},
		{"http://relay.example.org", "", ""},
		{"https://relay.example.org/v1", "", ""},
		{"relay.example.org", "", ""},
	} {
		origin, platforms, problem := a.selfEnrollRelay(tc.requested)
		if origin != tc.origin || strings.Join(platforms, ",") != tc.platforms || (problem == "") != (tc.origin != "") {
			t.Errorf("selfEnrollRelay(%q) = %q, %v, %q", tc.requested, origin, platforms, problem)
		}
	}

	a.set.selfEnrollOrigin, a.set.selfEnrollPlatforms = "https://relay.example.org", []string{"android"}
	if got := a.relayEnrollmentStatus(); got.State != "available" || got.RelayOrigin != "https://relay.example.org" || !got.OriginLocked || got.Presets != nil {
		t.Fatalf("locked origin status: %+v", got)
	}
	if origin, platforms, problem := a.selfEnrollRelay(""); origin != "https://relay.example.org" || strings.Join(platforms, ",") != "android" || problem != "" {
		t.Fatalf("locked origin with no choice: %q %v %q", origin, platforms, problem)
	}
	if _, _, problem := a.selfEnrollRelay("https://push.nodescope.app"); problem == "" {
		t.Fatal("locked origin accepted another relay")
	}

	if err := a.activateRelayEnrollment("https://push.nodescope.app", nil, "an_existing", strings.Repeat("a", 43)); err != nil {
		t.Fatal(err)
	}
	if got := a.relayEnrollmentStatus(); got.State != "connected" || got.RelayOrigin != "https://push.nodescope.app" ||
		got.RelayName != "NodeScope" || got.OriginLocked || got.Presets != nil {
		t.Fatalf("existing enrollment: %+v", got)
	}
	if got := a.relayEnrollmentStatus().Usage; got == nil || *got != (pushUsage{}) {
		t.Fatalf("connected usage = %+v, want zero counts", got)
	}
	if got := a.relaySettings().relayPlatforms; strings.Join(got, ",") != "ios,android" {
		t.Fatalf("enrollment without platforms = %v, want the iOS and Android default", got)
	}
}

func TestResolveSelfEnrollRelay(t *testing.T) {
	for _, tc := range []struct {
		cfg       NotifyRelayConfig
		origin    string
		platforms string
	}{
		{NotifyRelayConfig{Origin: "https://push.nodescope.app/"}, "https://push.nodescope.app", "ios,android"},
		{NotifyRelayConfig{Origin: "https://relay.example.org"}, "https://relay.example.org", "ios,android"},
		{NotifyRelayConfig{Origin: "https://relay.example.org", Platforms: []string{"android"}}, "https://relay.example.org", "android"},
		{NotifyRelayConfig{Origin: "https://relay.example.org:"}, "https://relay.example.org", "ios,android"},
		{NotifyRelayConfig{Origin: "https://relay.example.org:0443"}, "https://relay.example.org", "ios,android"},
		{NotifyRelayConfig{Origin: "https://relay.example.org:08443"}, "https://relay.example.org:8443", "ios,android"},
		{NotifyRelayConfig{Origin: "https://Relay.Example.org./"}, "https://relay.example.org", "ios,android"},
		{NotifyRelayConfig{Origin: "https://xn--rlay-bpa.example.org"}, "https://xn--rlay-bpa.example.org", "ios,android"},
		{NotifyRelayConfig{Origin: "https://rélay.example.org"}, "", ""},
		{NotifyRelayConfig{Origin: "https://relay.example.org:0"}, "", ""},
		{NotifyRelayConfig{Origin: "https://relay.example.org.."}, "", ""},
		{NotifyRelayConfig{Origin: "https://1.2.3.4:8443"}, "", ""},
		{NotifyRelayConfig{Origin: "https://[2001:DB8::1]:0443/"}, "", ""},
		{NotifyRelayConfig{Origin: "https://[::1]"}, "", ""},
		{NotifyRelayConfig{Origin: "https://[fe80::1%25en0]"}, "", ""},
		{NotifyRelayConfig{Origin: "https://relay.example.org:65536"}, "", ""},
		{NotifyRelayConfig{Origin: "http://relay.example.org"}, "", ""},
		{NotifyRelayConfig{Origin: "https://relay.example.org", Platforms: []string{"web"}}, "", ""},
	} {
		origin, platforms, err := resolveSelfEnrollRelay(&tc.cfg)
		if origin != tc.origin || strings.Join(platforms, ",") != tc.platforms || (err == nil) != (tc.origin != "") {
			t.Errorf("resolveSelfEnrollRelay(%+v) = %q, %v, %v", tc.cfg, origin, platforms, err)
		}
	}
}

// The unauthenticated proof route checks its query, then is limited per
// client IP, before it reads the store.
func TestPushRelayProofRouteValidatesAndLimits(t *testing.T) {
	f := newAuthFixture(t)
	const proofPath = "/api/push-relay/enrollment-proof"
	valid := proofPath + "?challenge=" + strings.Repeat("A", 43)
	for _, q := range []string{"", "?challenge=short", "?challenge=" + strings.Repeat("A", 43) + "&x=1",
		"?challenge=" + strings.Repeat("A", 43) + "&challenge=" + strings.Repeat("B", 43), "?challenge=" + strings.Repeat("*", 43)} {
		if w := f.do(http.MethodGet, proofPath+q, nil); w.Code != http.StatusBadRequest {
			t.Errorf("query %q = %d, want 400", q, w.Code)
		}
	}
	// A closed store shows the store is not read for a malformed query.
	limited := newAuthFixture(t)
	limited.srv.auth.st.Close()
	if w := limited.do(http.MethodGet, proofPath+"?challenge=short", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed query reached the store: %d", w.Code)
	}
	if w := limited.do(http.MethodGet, valid, nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("store failure = %d", w.Code)
	}
	f2 := newAuthFixture(t)
	for i := 0; i < 30; i++ {
		if w := f2.do(http.MethodGet, valid, nil, fromIP("198.51.100.7")); w.Code != http.StatusNotFound {
			t.Fatalf("request %d = %d", i, w.Code)
		}
	}
	w := f2.do(http.MethodGet, valid, nil, fromIP("198.51.100.7"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("request 31 = %d", w.Code)
	}
	if w := f2.do(http.MethodGet, valid, nil, fromIP("198.51.100.8")); w.Code != http.StatusNotFound {
		t.Fatalf("another client was limited: %d", w.Code)
	}
}

// The proof format is part of the push relay contract; relays rebuild these
// bytes to verify, so a change here is a contract version bump.
func TestRelayProofMessageFormat(t *testing.T) {
	challenge := []byte(strings.Repeat("c", 32))
	want := "corescope-push-relay-proof-v1\nhttps://push.nodescope.app\n" + strings.Repeat("c", 32)
	if got := string(relayProofMessage("https://push.nodescope.app", challenge)); got != want {
		t.Fatalf("proof message = %q, want %q", got, want)
	}
}

// testRelayKey is a 32-byte accounts key of byte b.
func testRelayKey(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

// A lost or changed userManagement.encryptionKey leaves an enrollment whose
// credential cannot be read: the admin sees it, Enable and Resume refuse
// without overwriting it, and Disconnect clears it without the relay, after
// which Enable enrolls as on a fresh install.
func TestPushRelayUnreadableCredential(t *testing.T) {
	const adminEmail = "admin-lostkey@example.org"
	for _, tc := range []struct {
		name string
		keyB []byte // nil: the key was removed
	}{{"changed key", testRelayKey(0xb2)}, {"removed key", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAuthFixture(t, adminEmail)
			f.srv.auth.set.notify.enabled = true
			testRelayUnreadableCredential(t, f, adminEmail, testRelayKey(0xa1), tc.keyB)
		})
	}
}

// testRelayUnreadableCredential enrolls f's analyzer with keyA, continues
// with keyB (nil for none) and walks the admin through the recovery.
func testRelayUnreadableCredential(t *testing.T, f *authFixture, adminEmail string, keyA, keyB []byte) {
	t.Helper()
	const path = "/api/admin/notifications/push-relay"
	const relayOrigin, nextRelay = "https://relay.example.org", "https://next-relay.example.org"
	a := f.srv.auth
	admin := f.registerAndActivate(t, adminEmail, "Admin", pw)
	useKey := func(key []byte) {
		t.Helper()
		a.st.SetSecretBox(nil)
		if err := setAccountsKey(a.st, key); err != nil {
			t.Fatal(err)
		}
	}
	enable := func(origin string) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, path, struct {
			RelayOrigin string `json:"relayOrigin"`
		}{origin}, as(admin))
	}
	wantUnreadable := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "cannot be read with the current encryption key") ||
			!strings.Contains(w.Body.String(), "Disconnect relay and then Enable") {
			t.Fatalf("%s: HTTP %d %s", what, w.Code, w.Body.String())
		}
	}

	useKey(keyA)
	credential := strings.Repeat("c", 43)
	if err := a.activateRelayEnrollment(relayOrigin, nil, "an_lost", credential); err != nil {
		t.Fatal(err)
	}
	// Pending credentials sealed with the lost key: the enrolled relay's,
	// and the one of the relay enrolled with afterwards.
	for _, origin := range []string{relayOrigin, nextRelay} {
		if err := a.st.PutRelayPending(users.RelayPending{RelayOrigin: origin, PublicOrigin: testBase,
			SenderCredential: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{'p'}, 32)), CreatedAt: a.now()}); err != nil {
			t.Fatal(err)
		}
	}
	relayCalls := 0
	var offered string
	a.relayEnrollment.transport = enrollmentRelayTransport(func(r *http.Request) (*http.Response, error) {
		relayCalls++
		w := httptest.NewRecorder()
		switch {
		case r.URL.Scheme+"://"+r.URL.Host != nextRelay:
			t.Errorf("relay request to %s", r.URL.Host)
		case r.URL.Path == "/v1/analyzers/self-enroll":
			var req notifyRelaySelfEnrollmentRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			offered = req.SenderCredential
			writeJSONStatus(w, http.StatusCreated, notifyRelayEnrollment{AnalyzerID: "an_new", SenderCredential: req.SenderCredential})
		case r.URL.Path == "/v1/analyzer" && r.Method == http.MethodGet:
			writeJSON(w, notifyRelayAnalyzer{AnalyzerID: "an_new", Origin: testBase, ContractVersion: 1})
		default:
			t.Errorf("unexpected relay request: %s %s", r.Method, r.URL.Path)
		}
		return w.Result(), nil
	})

	useKey(keyB)
	w := f.do(http.MethodGet, path, nil, as(admin))
	var status relayEnrollmentStatus
	if err := json.Unmarshal(w.Body.Bytes(), &status); w.Code != http.StatusOK || err != nil || status.State != "connected" ||
		!status.Paused || status.DisconnectPending || status.AnalyzerID != "an_lost" || status.RelayOrigin != relayOrigin ||
		!strings.Contains(status.RelayName, "cannot be read with the current encryption key") ||
		!strings.Contains(status.RelayName, "Disconnect relay and then Enable") {
		t.Fatalf("status with an unreadable credential: HTTP %d, %+v, %v", w.Code, status, err)
	}
	wantUnreadable("Enable", enable(nextRelay))
	wantUnreadable("Resume", f.do(http.MethodPut, path, struct {
		Paused bool `json:"paused"`
	}{false}, as(admin)))
	// Nothing was overwritten: with the key back the enrollment reads again.
	useKey(keyA)
	if st, err := a.st.RelayState(); err != nil || st.Revision != 1 || st.Enrollment == nil || st.Enrollment.SenderCredential != credential {
		t.Fatalf("the refused requests changed the enrollment: %+v, %v", st, err)
	}
	useKey(keyB)

	var disconnected *httptest.ResponseRecorder
	logs := captureLog(func() { disconnected = f.do(http.MethodDelete, path, nil, as(admin)) })
	status = relayEnrollmentStatus{}
	if err := json.Unmarshal(disconnected.Body.Bytes(), &status); disconnected.Code != http.StatusOK || err != nil || status.State != "available" {
		t.Fatalf("disconnect with an unreadable credential: HTTP %d %s", disconnected.Code, disconnected.Body.String())
	}
	if relayCalls != 0 || !strings.Contains(logs, "the relay was not told") {
		t.Fatalf("disconnect: %d relay call(s), log %q", relayCalls, logs)
	}
	if st, err := a.st.RelayState(); err != nil || st.Enrollment != nil || st.Phase != users.RelayActive || st.Revision != 2 {
		t.Fatalf("state after the disconnect: %+v, %v", st, err)
	}
	if _, ok, err := a.st.RelayPendingFor(relayOrigin); err != nil || ok {
		t.Fatalf("the disconnected relay's pending credential stayed: %v, %v", ok, err)
	}
	if w := f.do(http.MethodGet, path, nil, as(admin)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"available"`) {
		t.Fatalf("status after the disconnect: HTTP %d %s", w.Code, w.Body.String())
	}

	// Enable as on a fresh install; the next relay's pending credential,
	// sealed with the lost key too, is replaced.
	w = enable(nextRelay)
	status = relayEnrollmentStatus{}
	if err := json.Unmarshal(w.Body.Bytes(), &status); w.Code != http.StatusOK || err != nil || status.State != "connected" ||
		status.Paused || status.AnalyzerID != "an_new" || status.RelayOrigin != nextRelay || status.RelayName != "" {
		t.Fatalf("enable after the disconnect: HTTP %d %s", w.Code, w.Body.String())
	}
	if st, err := a.st.RelayState(); err != nil || st.Enrollment == nil || st.Enrollment.AnalyzerID != "an_new" ||
		offered == "" || st.Enrollment.SenderCredential != offered {
		t.Fatalf("state after the new enrollment: %+v, %v", st, err)
	}
}
