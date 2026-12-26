package users

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// v14 turns the repeater.claim_request mail on for existing preferences,
// keeping every other choice, and leaves rows that already have it alone.
func TestMigrateV13DatabaseToV14(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{`CREATE TABLE schema_version (version INTEGER NOT NULL)`, `INSERT INTO schema_version (version) VALUES (13)`}
	for _, m := range migrations[:13] {
		stmts = append(stmts, m...)
	}
	for _, uid := range []string{"1", "2", "3", "4"} {
		stmts = append(stmts, `INSERT INTO users (id, email, display_name, password_hash, role, status, created_at)
			VALUES (`+uid+`, 'u`+uid+`@example.org', 'U`+uid+`', 'x', 'user', 'active', 1)`)
	}
	stmts = append(stmts,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (1, 1, 'node.offline,node.battery', 't1', 1)`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (2, 0, '', 't2', 1)`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (3, 1, 'repeater.claim_request,node.offline', 't3', 1)`,
		// Notifications on with every event turned off: no mails chosen.
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (4, 1, '', 't4', 1)`,
	)
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("build v13 db: %v", err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open v13 db: %v", err)
	}
	defer st.Close()
	if v, err := st.SchemaVersion(); err != nil || v != len(migrations) || v < 14 {
		t.Fatalf("SchemaVersion = %d, %v; want %d", v, err, len(migrations))
	}
	for uid, want := range map[int64][]string{
		1: {NotifyNodeOffline, NotifyNodeBattery, NotifyRepeaterClaimRequest},
		2: {NotifyRepeaterClaimRequest},
		3: {NotifyNodeOffline, NotifyRepeaterClaimRequest},
		4: nil,
	} {
		p, err := st.getPrefs(uid)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Events) != len(want) || (len(want) > 0 && !reflect.DeepEqual(p.Events, want)) {
			t.Errorf("user %d events = %v; want %v", uid, p.Events, want)
		}
	}
	var raw string
	if err := st.db.QueryRow(`SELECT events FROM notification_prefs WHERE user_id = 3`).Scan(&raw); err != nil || raw != "repeater.claim_request,node.offline" {
		t.Fatalf("a row that had the event was rewritten: %q, %v", raw, err)
	}
	p2, _ := st.getPrefs(2)
	if p2.Enabled {
		t.Fatal("v14 turned a user's notifications on")
	}
}

// The Postgres v14 step (pgMigrations) makes the same change as SQLite's:
// a schema rolled back to v13 (the later tables dropped) gets the event on
// the same rows and claim_request_mails.
func TestMigrateV13ToV14Postgres(t *testing.T) {
	dsn, schema := newPostgresTestTarget(t)
	st, err := openPostgres(dsn, schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"1", "2", "3", "4"} {
		if _, err := st.db.Exec(`INSERT INTO users (id, email, display_name, password_hash, role, status, created_at)
			VALUES (` + uid + `, 'u` + uid + `@example.org', 'U` + uid + `', 'x', 'user', 'active', 1)`); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{
		`DROP TABLE claim_request_mails`, `DROP TABLE notification_push_sent`, `DROP TABLE rate_limits`, `DROP TABLE push_relay_state`,
		`DROP TABLE push_relay_pending`, `DROP TABLE notification_pushover_subscriptions`,
		`UPDATE schema_version SET version = 13`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (1, 1, 'node.offline,node.battery', 't1', 1)`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (2, 0, '', 't2', 1)`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (3, 1, 'repeater.claim_request,node.offline', 't3', 1)`,
		`INSERT INTO notification_prefs (user_id, enabled, events, unsub_token, updated_at) VALUES (4, 1, '', 't4', 1)`,
	} {
		if _, err := st.db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	st.Close()

	st, err = openPostgres(dsn, schema)
	if err != nil {
		t.Fatalf("open v13 schema: %v", err)
	}
	defer st.Close()
	if v, err := st.SchemaVersion(); err != nil || v != len(migrations) {
		t.Fatalf("SchemaVersion = %d, %v; want %d", v, err, len(migrations))
	}
	for uid, want := range map[int64]string{
		1: "node.offline,node.battery,repeater.claim_request",
		2: "repeater.claim_request",
		3: "repeater.claim_request,node.offline",
		4: "",
	} {
		var raw string
		if err := st.db.QueryRow(`SELECT events FROM notification_prefs WHERE user_id = ?`, uid).Scan(&raw); err != nil || raw != want {
			t.Errorf("user %d events = %q, %v; want %q", uid, raw, err, want)
		}
	}
	if _, err := st.ClaimRequestMailDue(strings.Repeat("ab", 32), 1, time.Hour); err != nil {
		t.Fatalf("claim_request_mails after the upgrade: %v", err)
	}
}
