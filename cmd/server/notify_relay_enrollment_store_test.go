package main

import (
	"database/sql"
	"encoding/base64"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meshcore-analyzer/users"
)

// openTestUsersDB opens a users.db in a fresh directory; closed in Cleanup.
func openTestUsersDB(t *testing.T) (*users.Store, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "users.db")
	st, err := users.Open(path, filepath.Join(dir, "meshcore.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, path
}

// Formerly the enrollment was a 0600 file next to users.db; now it is the
// shared state in the store, which every authService on it restores.
func TestPushRelayEnrollmentPersistsAndRestoresOnlyForItsPublicOrigin(t *testing.T) {
	st, path := openTestUsersDB(t)
	serverOrigin, err := url.Parse("https://analyzer.example.org")
	if err != nil {
		t.Fatal(err)
	}
	relay := "https://relay.example.org"
	sender := strings.Repeat("s", 43)
	newService := func(base *url.URL, enabled bool) *authService {
		return newAuthService(&userMgmtSettings{dbPath: path, baseURL: base, notify: notifySettings{enabled: enabled}}, st, nil)
	}
	first := newService(serverOrigin, true)
	if err := first.activateRelayEnrollment(relay, []string{"android"}, "an_123", sender); err != nil {
		t.Fatal(err)
	}
	if active := first.relaySettings(); active.relay == nil || active.relayAnalyzerID != "an_123" || active.relayCredential != sender ||
		strings.Join(active.relayPlatforms, ",") != "android" {
		t.Fatal("enrollment did not immediately activate")
	}
	if stored, err := st.RelayState(); err != nil || stored.Enrollment == nil || stored.Enrollment.AnalyzerID != "an_123" ||
		stored.Enrollment.PublicOrigin != "https://analyzer.example.org" || stored.Revision != 1 {
		t.Fatalf("enrollment not in the shared state: %+v, %v", stored, err)
	}

	for _, tc := range []struct {
		name       string
		origin     string
		enabled    bool
		wantID     string
		wantActive bool
	}{
		{"restored", "https://ANALYZER.example.org:443", true, "an_123", true},
		{"paused", "https://analyzer.example.org", false, "", false},
		{"other origin", "https://new.example.org", true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := url.Parse(tc.origin)
			if err != nil {
				t.Fatal(err)
			}
			restarted := newService(base, tc.enabled)
			if _, err := restarted.reloadRelayState(); err != nil {
				t.Fatal(err)
			}
			active := restarted.relaySettings()
			if (active.relay != nil) != tc.wantActive || active.relayAnalyzerID != tc.wantID {
				t.Fatalf("restored active state = %t, analyzer %q", active.relay != nil, active.relayAnalyzerID)
			}
		})
	}
}

// With userManagement.encryptionKey the credential is stored sealed, and a
// replica without the key cannot read it (and stays paused).
func TestPushRelayCredentialSealedWithAccountsKey(t *testing.T) {
	st, path := openTestUsersDB(t)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	if err := setAccountsKey(st, key); err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse(testBase)
	a := newAuthService(&userMgmtSettings{dbPath: path, baseURL: base, notify: notifySettings{enabled: true}, accountsKey: key}, st, nil)
	sender := strings.Repeat("k", 43)
	if err := a.activateRelayEnrollment("https://relay.example.org", nil, "an_sealed", sender); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT sender_credential FROM push_relay_state WHERE id = 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw == "" || strings.Contains(raw, sender) || strings.HasPrefix(raw, "plain:") {
		t.Fatalf("credential stored unsealed: %q", raw)
	}
	if got := a.relaySettings().relayCredential; got != sender {
		t.Fatalf("sealed credential read back as %q", got)
	}

	other, err := users.Open(path, filepath.Join(filepath.Dir(path), "meshcore.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	b := newAuthService(&userMgmtSettings{dbPath: path, baseURL: base, notify: notifySettings{enabled: true}}, other, nil)
	if _, err := b.reloadRelayState(); err == nil {
		t.Fatal("a replica without the key read the sealed credential")
	}
	if !b.relayDeliveryPaused() || b.relaySettings().relay != nil {
		t.Fatal("an unreadable relay state did not fail closed")
	}
	// The key is not in any error the config produces either.
	_, err = resolveAccountsKey("", func(string) string { return base64.StdEncoding.EncodeToString(key[:31]) })
	if err == nil || strings.Contains(err.Error(), base64.StdEncoding.EncodeToString(key[:31])) {
		t.Fatalf("short key: %v", err)
	}
}
