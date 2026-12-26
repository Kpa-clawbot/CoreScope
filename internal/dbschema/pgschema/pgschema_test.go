package pgschema

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/meshcore-analyzer/dbschema"
	"github.com/meshcore-analyzer/dbx/dbxtest"
)

// logRecorder collects Apply's log lines; safe for concurrent Apply calls.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *logRecorder) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}

func (r *logRecorder) count(substr string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, l := range r.lines {
		if strings.Contains(l, substr) {
			n++
		}
	}
	return n
}

func versionRows(t *testing.T, db *sql.DB) []int {
	t.Helper()
	rows, err := db.Query(`SELECT version FROM schema_version ORDER BY version`)
	if err != nil {
		t.Fatalf("read schema_version: %v", err)
	}
	defer rows.Close()
	var vs []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		vs = append(vs, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return vs
}

func relationExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var ok bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relname = ?)`, name).Scan(&ok); err != nil {
		t.Fatalf("probe %s: %v", name, err)
	}
	return ok
}

func TestEmbeddedMigrationsMatchLatestVersion(t *testing.T) {
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) == 0 || migs[len(migs)-1].version != LatestVersion {
		t.Fatalf("embedded migrations end at %v, LatestVersion = %d", migs, LatestVersion)
	}
	if migs[0].name != "0001_baseline.sql" {
		t.Fatalf("version 1 is %q, want 0001_baseline.sql", migs[0].name)
	}
}

func TestLoadMigrationsRejectsBadSets(t *testing.T) {
	body := &fstest.MapFile{Data: []byte("SELECT 1")}
	cases := map[string]fstest.MapFS{
		"gap":       {"migrations/0001_a.sql": body, "migrations/0003_c.sql": body},
		"duplicate": {"migrations/0001_a.sql": body, "migrations/0001_b.sql": body},
		"unpadded":  {"migrations/1_a.sql": body},
		"no name":   {"migrations/0001.sql": body},
		"zero":      {"migrations/0000_a.sql": body},
	}
	for name, fsys := range cases {
		if _, err := loadMigrations(fsys); err == nil {
			t.Errorf("%s: loadMigrations accepted it", name)
		}
	}
	migs, err := loadMigrations(fstest.MapFS{"migrations/0002_b.sql": body, "migrations/0001_a.sql": body})
	if err != nil || len(migs) != 2 || migs[0].version != 1 || migs[1].version != 2 {
		t.Fatalf("valid set: got %v, %v", migs, err)
	}
}

func TestCheckServerVersionNum(t *testing.T) {
	for num, ok := range map[string]bool{
		"150007": false,
		"90624":  false,
		"160000": true,
		"170002": true,
		"180000": true,
		"":       false,
		"17.2":   false,
	} {
		if err := checkServerVersionNum(num); (err == nil) != ok {
			t.Errorf("checkServerVersionNum(%q) = %v, want ok=%v", num, err, ok)
		}
	}
}

func TestApplyCreatesSchemaAndIsIdempotent(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()

	if err := AssertReady(ctx, db); err == nil || !strings.Contains(err.Error(), "start the ingestor") {
		t.Fatalf("AssertReady on empty schema = %v, want start-the-ingestor error", err)
	}

	var rec logRecorder
	if err := Apply(ctx, db, rec.logf); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := versionRows(t, db); len(got) != LatestVersion || got[len(got)-1] != LatestVersion {
		t.Fatalf("schema_version = %v, want 1..%d", got, LatestVersion)
	}
	var appliedAt string
	if err := db.QueryRow(`SELECT applied_at FROM schema_version WHERE version = 1`).Scan(&appliedAt); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`).MatchString(appliedAt) {
		t.Errorf("applied_at = %q, want YYYY-MM-DD HH:MM:SS", appliedAt)
	}

	var tables int
	if err := db.QueryRow(`SELECT count(*) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 28 { // 27 SQLite tables + schema_version
		t.Errorf("base tables = %d, want 28", tables)
	}
	for _, rel := range []string{"packets_v", "idx_observations_dedup", "idx_observers_iata_norm", "idx_tx_last_seen_zero"} {
		if !relationExists(t, db, rel) {
			t.Errorf("%s missing after Apply", rel)
		}
	}
	if err := AssertReady(ctx, db); err != nil {
		t.Fatalf("AssertReady after Apply: %v", err)
	}
	if n := rec.count("applied migration"); n != LatestVersion {
		t.Fatalf("first Apply logged %d applications, want %d", n, LatestVersion)
	}

	var again logRecorder
	if err := Apply(ctx, db, again.logf); err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if n := again.count("applied migration"); n != 0 {
		t.Fatalf("second Apply logged %d applications, want 0", n)
	}
	if got := versionRows(t, db); len(got) != LatestVersion {
		t.Fatalf("schema_version after second Apply = %v, want 1..%d", got, LatestVersion)
	}
}

func TestApplyRefusesNewerSchema(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	if err := Apply(ctx, db, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_version (version, applied_at) VALUES (?, 'x')`, LatestVersion+1); err != nil {
		t.Fatal(err)
	}
	err := Apply(ctx, db, nil)
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("Apply over a newer schema = %v, want refusal", err)
	}
}

func TestApplyConcurrentAppliesOnce(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	var rec logRecorder
	var wg sync.WaitGroup
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = Apply(ctx, db, rec.logf)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("Apply #%d: %v", i, err)
		}
	}
	if n := rec.count("applied migration"); n != LatestVersion {
		t.Errorf("concurrent Apply logged %d applications, want exactly %d", n, LatestVersion)
	}
	if got := versionRows(t, db); len(got) != LatestVersion {
		t.Errorf("schema_version = %v, want 1..%d", got, LatestVersion)
	}
}

func TestApplyRollsBackFailedMigration(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs := []migration{
		{version: 1, name: "0001_ok.sql", sql: `CREATE TABLE first_tbl (id BIGINT);`},
		{version: 2, name: "0002_bad.sql", sql: `CREATE TABLE second_tbl (id BIGINT);
			CREATE INDEX second_idx ON second_tbl(id);
			SELECT 1/0;`},
	}
	err := apply(ctx, db, nil, migs)
	if err == nil || !strings.Contains(err.Error(), "0002_bad.sql") {
		t.Fatalf("apply = %v, want an error naming 0002_bad.sql", err)
	}
	if !relationExists(t, db, "first_tbl") {
		t.Error("migration 1 was rolled back with migration 2")
	}
	for _, rel := range []string{"second_tbl", "second_idx"} {
		if relationExists(t, db, rel) {
			t.Errorf("%s survived the failed migration", rel)
		}
	}
	if got := versionRows(t, db); len(got) != 1 || got[0] != 1 {
		t.Errorf("schema_version = %v, want [1]", got)
	}

	// The lock was released: a corrected migration list applies cleanly.
	migs[1].sql = `CREATE TABLE second_tbl (id BIGINT);`
	if err := apply(ctx, db, nil, migs); err != nil {
		t.Fatalf("apply after fix: %v", err)
	}
	if got := versionRows(t, db); len(got) != 2 {
		t.Errorf("schema_version after fix = %v, want [1 2]", got)
	}
}

// TestUpgradeFromVersion3AddsCatalogKeys: a database the previous release
// created (versions 1-3, with data) gains catalog_keys in place, with
// SQLite's defaults and CHECKs, and keeps its rows.
func TestUpgradeFromVersion3AddsCatalogKeys(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, nil, migs[:3]); err != nil {
		t.Fatalf("apply 1-3: %v", err)
	}
	if relationExists(t, db, "catalog_keys") {
		t.Fatal("catalog_keys exists at version 3")
	}
	if _, err := db.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen) VALUES ('aa', 'h1', 'x')`); err != nil {
		t.Fatal(err)
	}
	var rec logRecorder
	if err := Apply(ctx, db, rec.logf); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if n, m := rec.count("applied migration"), rec.count("0004_catalog_keys.sql"); n != LatestVersion-3 || m != 1 {
		t.Errorf("upgrade from v3 logged %d applications (%d of 0004), want 0004 and every later one: %v", n, m, rec.lines)
	}
	if err := AssertReady(ctx, db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("transmissions after upgrade = %d, %v; want 1", n, err)
	}
	before := time.Now().Unix() - 1
	if _, err := db.Exec(`INSERT INTO catalog_keys (kind, name, key_hex, status) VALUES ('region', '#x', 'ab', 'proposed')`); err != nil {
		t.Fatal(err)
	}
	var hits, firstSeen, updatedAt int64
	if err := db.QueryRow(`SELECT hits, first_seen, updated_at FROM catalog_keys`).Scan(&hits, &firstSeen, &updatedAt); err != nil {
		t.Fatal(err)
	}
	if hits != 0 || firstSeen < before || updatedAt < before || firstSeen > time.Now().Unix()+1 {
		t.Errorf("defaults: hits=%d first_seen=%d updated_at=%d, want 0 and epoch now", hits, firstSeen, updatedAt)
	}
	for _, bad := range []string{
		`INSERT INTO catalog_keys (kind, name, key_hex, status) VALUES ('node', '#y', 'ab', 'proposed')`,
		`INSERT INTO catalog_keys (kind, name, key_hex, status) VALUES ('region', '#y', 'ab', 'maybe')`,
	} {
		if _, err := db.Exec(bad); err == nil {
			t.Errorf("CHECK let through: %s", bad)
		}
	}
}

// TestUpgradeFromVersion4SeparatesObservationDirections: a version 4
// database's three-part idx_observations_dedup becomes the four-part key
// (#2550) under the same name, keeping its rows. Afterwards an observer's TX
// and RX reports of one transmission and path are two rows, a repeat of
// either conflicts, and the ingestor's ON CONFLICT target resolves.
func TestUpgradeFromVersion4SeparatesObservationDirections(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, nil, migs[:4]); err != nil {
		t.Fatalf("apply 1-4: %v", err)
	}
	var txID int64
	if err := db.QueryRow(`INSERT INTO transmissions (raw_hex, hash, first_seen) VALUES ('aa', 'h1', 'x') RETURNING id`).Scan(&txID); err != nil {
		t.Fatal(err)
	}
	insertObs := func(direction any) error {
		_, err := db.Exec(`INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp) VALUES (?, 7, ?, '[]', 1)`, txID, direction)
		return err
	}
	// Old rows: one per (tx, observer, path), plus anonymous duplicates the
	// index never constrained.
	if err := insertObs("tx"); err != nil {
		t.Fatal(err)
	}
	if err := insertObs("rx"); err == nil {
		t.Fatal("version 4 accepted RX beside TX; the test no longer starts from the three-part key")
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(`INSERT INTO observations (transmission_id, direction, timestamp) VALUES (?, 'tx', 1)`, txID); err != nil {
			t.Fatal(err)
		}
	}
	var oldOID int64
	if err := db.QueryRow(`SELECT ?::text::regclass::oid::bigint`, "idx_observations_dedup").Scan(&oldOID); err != nil {
		t.Fatal(err)
	}

	var rec logRecorder
	if err := Apply(ctx, db, rec.logf); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if n, m := rec.count("applied migration"), rec.count("0005_observation_direction_dedup.sql"); n != LatestVersion-4 || m != 1 {
		t.Errorf("upgrade from v4 logged %d applications (%d of 0005), want 0005 and every later one: %v", n, m, rec.lines)
	}
	if err := AssertReady(ctx, db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM observations`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("observations after upgrade = %d, %v; want 3", n, err)
	}

	var def string
	var newOID int64
	var unique, partial bool
	if err := db.QueryRow(`SELECT pg_get_indexdef(i.indexrelid), i.indexrelid::bigint, i.indisunique, i.indpred IS NOT NULL
		FROM pg_index i WHERE i.indexrelid = ?::text::regclass`, "idx_observations_dedup").Scan(&def, &newOID, &unique, &partial); err != nil {
		t.Fatal(err)
	}
	// Postgres prints IS NOT DISTINCT FROM as NOT (... IS DISTINCT FROM ...).
	if !unique || partial || newOID == oldOID || !strings.Contains(def, "(NOT (direction IS DISTINCT FROM 'tx'::text))") {
		t.Errorf("idx_observations_dedup after upgrade: unique=%v partial=%v rebuilt=%v def=%s", unique, partial, newOID != oldOID, def)
	}
	if relationExists(t, db, "idx_observations_dedup_v5") {
		t.Error("the temporary index name is left behind")
	}

	if err := insertObs("rx"); err != nil {
		t.Fatalf("RX beside TX after upgrade: %v", err)
	}
	for _, dir := range []any{"tx", "rx", nil, "other"} {
		if err := insertObs(dir); err == nil {
			t.Errorf("a repeat in the %v bucket was not a conflict", dir)
		}
	}
	// The ingestor's UPSERT target must infer this index.
	if _, err := db.Exec(`INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp)
		VALUES (?, 7, NULL, '[]', 2) ON CONFLICT (`+dbschema.ObservationDedupKeyPG+`) DO UPDATE SET snr = 1`, txID); err != nil {
		t.Fatalf("ON CONFLICT (ObservationDedupKeyPG): %v", err)
	}
	var rxSNR sql.NullFloat64
	if err := db.QueryRow(`SELECT snr FROM observations WHERE observer_idx = 7 AND direction = 'rx'`).Scan(&rxSNR); err != nil || !rxSNR.Valid {
		t.Errorf("a NULL-direction report did not merge into the RX row: snr=%v, %v", rxSNR, err)
	}
}

func TestBaselineSeedsMigrationMarkers(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	if err := Apply(context.Background(), db, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"advert_route_evidence_v1", "content_hash_payload_bits_v1", "obs_observer_ts_idx_v1", "tx_last_seen_backfill_v1"} {
		var status string
		var ended sql.NullString
		if err := db.QueryRow(`SELECT status, ended_at FROM _async_migrations WHERE name = ?`, name).Scan(&status, &ended); err != nil {
			t.Errorf("_async_migrations %s: %v", name, err)
			continue
		}
		if status != "done" || !ended.Valid {
			t.Errorf("_async_migrations %s = (%q, %v), want done with ended_at", name, status, ended)
		}
	}
	var one int
	if err := db.QueryRow(`SELECT 1 FROM _migrations WHERE name = 'backfill_path_json_from_raw_hex_v1'`).Scan(&one); err != nil {
		t.Errorf("_migrations backfill_path_json_from_raw_hex_v1: %v", err)
	}
}

// The defaults and the view must produce text byte-identical to SQLite's,
// whatever the session time zone.
func TestBaselineTextMatchesSQLite(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	if err := Apply(ctx, db, nil); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SET TimeZone = 'Pacific/Auckland'`); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC().Add(-time.Second)

	var txID int64
	if err := conn.QueryRowContext(ctx, `INSERT INTO transmissions (raw_hex, hash, first_seen) VALUES ('aa', 'h1', 'x') RETURNING id`).Scan(&txID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO observations (transmission_id, timestamp) VALUES (?, 1700000000)`, txID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO dropped_packets (reason) VALUES ('r')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO key_backfill_done (kind, key_fp) VALUES ('channel', 'k')`); err != nil {
		t.Fatal(err)
	}

	var viewTS, createdAt, droppedAt string
	var doneAt int64
	if err := conn.QueryRowContext(ctx, `SELECT timestamp, created_at FROM packets_v`).Scan(&viewTS, &createdAt); err != nil {
		t.Fatal(err)
	}
	if viewTS != "2023-11-14 22:13:20" { // SQLite: datetime(1700000000, 'unixepoch')
		t.Errorf("packets_v.timestamp = %q, want 2023-11-14 22:13:20", viewTS)
	}
	if err := conn.QueryRowContext(ctx, `SELECT dropped_at FROM dropped_packets`).Scan(&droppedAt); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT done_at FROM key_backfill_done`).Scan(&doneAt); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC().Add(time.Second)
	for col, v := range map[string]string{"transmissions.created_at": createdAt, "dropped_packets.dropped_at": droppedAt} {
		ts, err := time.Parse(time.DateTime, v)
		if err != nil || ts.Before(before.Truncate(time.Second)) || ts.After(after) {
			t.Errorf("%s = %q, want UTC now as YYYY-MM-DD HH:MM:SS (%v)", col, v, err)
		}
	}
	if doneAt < before.Unix() || doneAt > after.Unix() {
		t.Errorf("key_backfill_done.done_at = %d, want epoch now", doneAt)
	}

	// TEXT sorts by byte, as SQLite's BINARY collation does.
	if _, err := conn.ExecContext(ctx, `INSERT INTO _migrations (name) VALUES ('a_lower'), ('B_upper')`); err != nil {
		t.Fatal(err)
	}
	var first string
	if err := conn.QueryRowContext(ctx, `SELECT name FROM _migrations WHERE name IN ('a_lower', 'B_upper') ORDER BY name LIMIT 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if first != "B_upper" {
		t.Errorf("ORDER BY name put %q first, want byte order (B_upper)", first)
	}
}

// TestUpgradeFromVersion5RestoresReturnedNodeHistory: version 6 repairs, once,
// the nodes that came back from inactive_nodes before the upsert kept their
// history (#2647), as SQLite's node_restore_archived_history_v1 does. A node
// whose archived row ends before its current first_seen gets the archived
// first_seen and the sum of both advert counts; a node whose archived row
// overlaps its current one, and a node with no archived row, are untouched.
func TestUpgradeFromVersion5RestoresReturnedNodeHistory(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, nil, migs[:5]); err != nil {
		t.Fatalf("apply 1-5: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO nodes (public_key, first_seen, last_seen, advert_count) VALUES
			('aa', '2026-03-01T00:00:00Z', '2026-03-05T00:00:00Z', 2),
			('bb', '2026-03-01T00:00:00Z', '2026-03-05T00:00:00Z', 2),
			('cc', '2026-03-01T00:00:00Z', '2026-03-05T00:00:00Z', 2)`,
		`INSERT INTO inactive_nodes (public_key, first_seen, last_seen, advert_count) VALUES
			('aa', '2025-01-01T00:00:00Z', '2025-06-01T00:00:00Z', 40),
			('bb', '2025-01-01T00:00:00Z', '2026-03-02T00:00:00Z', 40)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	var rec logRecorder
	if err := Apply(ctx, db, rec.logf); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if n, m := rec.count("applied migration"), rec.count("0006_node_restore_archived_history.sql"); n != LatestVersion-5 || m != 1 {
		t.Errorf("upgrade from v5 logged %d applications (%d of 0006), want 0006 and every later one: %v", n, m, rec.lines)
	}
	want := map[string]struct {
		first string
		count int
	}{
		"aa": {"2025-01-01T00:00:00Z", 42},
		"bb": {"2026-03-01T00:00:00Z", 2},
		"cc": {"2026-03-01T00:00:00Z", 2},
	}
	for pk, w := range want {
		var first string
		var count int
		if err := db.QueryRow(`SELECT first_seen, advert_count FROM nodes WHERE public_key = ?`, pk).Scan(&first, &count); err != nil {
			t.Fatal(err)
		}
		if first != w.first || count != w.count {
			t.Errorf("%s: first_seen %s, advert_count %d; want %s, %d", pk, first, count, w.first, w.count)
		}
	}
	var one int
	if err := db.QueryRow(`SELECT 1 FROM _migrations WHERE name = 'node_restore_archived_history_v1'`).Scan(&one); err != nil {
		t.Errorf("_migrations node_restore_archived_history_v1: %v", err)
	}
}

// TestUpgradeFromVersion7AddsIDToFromPubkeyIndex: a version 7 database's
// idx_transmissions_from_pubkey, on from_pubkey alone, becomes (from_pubkey,
// id) under the same name and keeps its rows. Version 8 exists so that one
// node's newest packets are an index range in id order, as on SQLite, where
// the index ends in the rowid; the plan itself is pinned where the query
// lives (cmd/server TestRecentTransmissionsForNodePlanPG).
func TestUpgradeFromVersion7AddsIDToFromPubkeyIndex(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, nil, migs[:7]); err != nil {
		t.Fatalf("apply 1-7: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, from_pubkey) VALUES
		('aa', 'h1', 'x', 'pk1'), ('aa', 'h2', 'x', NULL), ('aa', 'h3', 'x', 'pk1'), ('aa', 'h4', 'x', 'pk2')`); err != nil {
		t.Fatal(err)
	}
	type indexShape struct {
		def             string
		oid             int64
		unique, partial bool
	}
	shape := func() indexShape {
		t.Helper()
		var s indexShape
		if err := db.QueryRow(`SELECT pg_get_indexdef(i.indexrelid), i.indexrelid::bigint, i.indisunique, i.indpred IS NOT NULL
			FROM pg_index i WHERE i.indexrelid = ?::text::regclass`, "idx_transmissions_from_pubkey").Scan(&s.def, &s.oid, &s.unique, &s.partial); err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := shape()
	if !strings.HasSuffix(old.def, "USING btree (from_pubkey)") {
		t.Fatalf("version 7 index is %q; the test no longer starts from the single-column index", old.def)
	}

	var rec logRecorder
	if err := Apply(ctx, db, rec.logf); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if n, m := rec.count("applied migration"), rec.count("0008_transmissions_from_pubkey_id.sql"); n != LatestVersion-7 || m != 1 {
		t.Errorf("upgrade from v7 logged %d applications (%d of 0008), want 0008 and every later one: %v", n, m, rec.lines)
	}
	if err := AssertReady(ctx, db); err != nil {
		t.Fatal(err)
	}

	got := shape()
	if !strings.HasSuffix(got.def, "USING btree (from_pubkey, id)") || got.unique || got.partial || got.oid == old.oid {
		t.Errorf("idx_transmissions_from_pubkey after upgrade: unique=%v partial=%v rebuilt=%v def=%s", got.unique, got.partial, got.oid != old.oid, got.def)
	}
	if relationExists(t, db, "idx_transmissions_from_pubkey_v8") {
		t.Error("the temporary index name is left behind")
	}

	// The rows are still there and still found by pubkey, newest first.
	rows, err := db.Query(`SELECT hash FROM transmissions WHERE from_pubkey = ? ORDER BY id DESC`, "pk1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(hashes, ",") != "h3,h1" {
		t.Errorf("pk1 transmissions after upgrade = %v, want [h3 h1]", hashes)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("transmissions after upgrade = %d, %v; want 4", n, err)
	}
}

// TestUpgradeFromVersion7WithHandMadeIndex: an operator who applied the fix
// by hand, building (from_pubkey, id) under another name and dropping the
// single-column index, still upgrades. 0008 builds its own index and leaves
// the hand-made one for the operator to drop.
func TestUpgradeFromVersion7WithHandMadeIndex(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	ctx := context.Background()
	migs, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, nil, migs[:7]); err != nil {
		t.Fatalf("apply 1-7: %v", err)
	}
	for _, q := range []string{
		`CREATE INDEX tx_from_pubkey_id_by_hand ON transmissions(from_pubkey, id)`,
		`DROP INDEX idx_transmissions_from_pubkey`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := Apply(ctx, db, nil); err != nil {
		t.Fatalf("Apply after a hand-made index replaced the old one: %v", err)
	}
	if err := AssertReady(ctx, db); err != nil {
		t.Fatal(err)
	}
	var def string
	if err := db.QueryRow(`SELECT pg_get_indexdef(?::text::regclass)`, "idx_transmissions_from_pubkey").Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(def, "USING btree (from_pubkey, id)") {
		t.Errorf("idx_transmissions_from_pubkey after upgrade = %s", def)
	}
	if !relationExists(t, db, "tx_from_pubkey_id_by_hand") {
		t.Error("the hand-made index was dropped; 0008 should leave it to the operator")
	}
}
