package users

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// v15 adds the push delivery log to a users.db that already holds users and
// push links, keeps those rows, and a second migrate is a no-op.
func TestMigrateV14DatabaseToV15(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{`CREATE TABLE schema_version (version INTEGER NOT NULL)`, `INSERT INTO schema_version (version) VALUES (14)`}
	for _, m := range migrations[:14] {
		stmts = append(stmts, m...)
	}
	stmts = append(stmts,
		`INSERT INTO users (id, email, display_name, password_hash, role, status, created_at)
			VALUES (1, 'u1@example.org', 'U1', 'x', 'user', 'active', 1)`,
		`INSERT INTO notification_push_bindings (analyzer_id, installation_id, user_id, binding_id, proof_hash, subscription_id, expires_at)
			VALUES ('analyzer', 'phone', 1, 'bind', 'proof', 'sub', 4102444800)`,
	)
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("build v14 db: %v", err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open v14 db: %v", err)
	}
	if v, err := st.SchemaVersion(); err != nil || v != len(migrations) || v < 15 {
		t.Fatalf("SchemaVersion = %d, %v; want %d", v, err, len(migrations))
	}
	var users, bindings, logged int
	if err := st.db.QueryRow(`SELECT (SELECT COUNT(*) FROM users), (SELECT COUNT(*) FROM notification_push_bindings),
		(SELECT COUNT(*) FROM notification_push_sent)`).Scan(&users, &bindings, &logged); err != nil {
		t.Fatal(err)
	}
	if users != 1 || bindings != 1 || logged != 0 {
		t.Fatalf("after v15: users %d, bindings %d, log %d", users, bindings, logged)
	}
	if err := st.migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if v, _ := st.SchemaVersion(); v != len(migrations) {
		t.Fatalf("second migrate moved the version to %d", v)
	}
	st.Close()
}

// The admin summary reads the delivery log from the covering index, and the
// periodic prune finds old rows by its leading sent_at.
func TestPushSentQueriesUseTheIndex(t *testing.T) {
	st, clk := newSQLiteTestStore(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := st.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, detail)
		}
		return strings.Join(out, "\n")
	}
	since := unix(clk.Now().Add(-30 * 24 * time.Hour))
	summary := plan(pushSentSummary, since, "analyzer")
	if !strings.Contains(summary, "USING COVERING INDEX notification_push_sent_at") {
		t.Fatalf("summary does not use the covering index:\n%s", summary)
	}
	prune := plan(`DELETE FROM notification_push_sent WHERE sent_at < ?`, since)
	if !strings.Contains(prune, "notification_push_sent_at") {
		t.Fatalf("prune does not use the index:\n%s", prune)
	}
}
