package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/meshcore-analyzer/dbschema/pgschema"
	"github.com/meshcore-analyzer/dbx"
)

// assertAnalyzed checks every table of pg's schema that a copy fills: a
// manual ANALYZE ran on it (last_analyze; autovacuum sets last_autoanalyze
// instead) and the planner's row estimate is its row count.
func assertAnalyzed(t *testing.T, pg *sql.DB) {
	t.Helper()
	rows, err := pg.Query(`SELECT c.relname, c.reltuples::bigint, s.last_analyze IS NOT NULL
		FROM pg_class c JOIN pg_stat_user_tables s ON s.relid = c.oid
		WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind = 'r' AND c.relname <> 'schema_version'
		ORDER BY c.relname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	tables := 0
	for rows.Next() {
		var name string
		var estimate int64
		var analyzed bool
		if err := rows.Scan(&name, &estimate, &analyzed); err != nil {
			t.Fatal(err)
		}
		tables++
		if !analyzed {
			t.Errorf("%s: the copy did not ANALYZE it", name)
		}
		if n := count(t, pg, name); estimate != n {
			t.Errorf("%s: the planner estimates %d rows, it has %d", name, estimate, n)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if tables < 20 {
		t.Errorf("only %d tables found", tables)
	}
}

var analyzedSummary = regexp.MustCompile(`the copy is committed; collecting planner statistics for (\d+) tables \(ANALYZE\)\n(.*\n)*.*analyzed (\d+) tables in \S+: the planner has statistics for the copied data`)

// wantAnalyzed checks that out reports a complete ANALYZE.
func wantAnalyzed(t *testing.T, out string) {
	t.Helper()
	m := analyzedSummary.FindStringSubmatch(out)
	if m == nil || m[1] != m[3] || m[1] == "0" {
		t.Errorf("output does not report a complete ANALYZE:\n%s", out)
	}
	if strings.Contains(out, "no planner statistics") || strings.Contains(out, "run ANALYZE") {
		t.Errorf("a complete ANALYZE still asks for one:\n%s", out)
	}
}

// A copy into Postgres ends with planner statistics for every table it
// filled. Before, the first start after a copy planned its queries blind.
func TestCopyToPostgresAnalyzes(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
	wantAnalyzed(t, out)
	assertAnalyzed(t, pg)
	var stats int
	if err := pg.QueryRow(`SELECT COUNT(*) FROM pg_stats WHERE schemaname = current_schema() AND tablename = 'nodes'`).Scan(&stats); err != nil || stats == 0 {
		t.Errorf("pg_stats has %d rows for nodes (%v), want column statistics", stats, err)
	}
}

func TestCopyUsersAnalyzes(t *testing.T) {
	pgURL := usersPGTarget(t)
	path, _ := seedUsers(t)
	code, out := run(t, "copy-users", "-from", "sqlite:"+path, "-to", pgURL)
	wantOK(t, code, out)
	wantAnalyzed(t, out)
	scoped, err := usersPGURL(pgURL)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := sql.Open(dbx.PostgresDriverName, scoped)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	assertAnalyzed(t, pg)
}

// ANALYZE runs after COMMIT and has no error to fail the copy with. A table
// the role may not analyze (the server only warns), a statement the server
// refuses and a lost session are each reported, with what to run.
func TestAnalyzeReportsWhatItCouldNotDo(t *testing.T) {
	pg, pgURL := pgTarget(t)
	ctx := t.Context()
	if err := pgschema.Apply(ctx, pg, t.Logf); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	j := &copyJob{lg: log.New(&buf, "", 0)}
	wdb, err := j.openPGWriter(pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	conn, err := wdb.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	plan := []*table{{name: "nodes"}, {name: "transmissions"}}
	const advice = ". The copy itself is committed and verified. Until those tables are analyzed, PostgreSQL plans queries on them without statistics, " +
		"which makes the first start slow: run ANALYZE in this database as the tables' owner or a superuser"
	wantOut := func(substrs ...string) {
		t.Helper()
		t.Log(buf.String())
		for _, s := range substrs {
			if !strings.Contains(buf.String(), s) {
				t.Errorf("output lacks %q", s)
			}
		}
		buf.Reset()
	}
	estimate := func(table string) (n float64) {
		t.Helper()
		if err := pg.QueryRow(`SELECT reltuples FROM pg_class WHERE oid = ?::regclass`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// As a role that owns nothing, in a session that hides warnings. The role
	// and its grant exist only in this transaction; the schema name is random.
	var schemaName string
	if err := conn.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schemaName); err != nil {
		t.Fatal(err)
	}
	role := dbx.QuoteIdent(schemaName + "_noanalyze")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	mustExec(t, tx, `CREATE ROLE `+role+` NOLOGIN`)
	mustExec(t, tx, `GRANT USAGE ON SCHEMA `+dbx.QuoteIdent(schemaName)+` TO `+role)
	mustExec(t, tx, `SET LOCAL ROLE `+role)
	mustExec(t, tx, `SET LOCAL client_min_messages = error`)
	if j.analyzeTables(ctx, tx, plan) {
		t.Error("tables the role may not analyze were reported analyzed")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	wantOut("WARNING: no planner statistics for any of the 2 tables: the server said: ", advice)
	if n := estimate("nodes"); n != -1 {
		t.Errorf("nodes.reltuples = %v, want -1: never analyzed", n)
	}

	// A statement the server refuses does not keep the other tables from
	// being analyzed.
	if j.analyzeTables(ctx, conn, []*table{{name: "nodes"}, {name: "no_such_table"}, {name: "transmissions"}}) {
		t.Error("a failed ANALYZE was reported as complete")
	}
	wantOut(`WARNING: no planner statistics for 1 of 3 tables (no_such_table): ERROR: relation "no_such_table" does not exist`, advice)
	for _, table := range []string{"nodes", "transmissions"} {
		if n := estimate(table); n != 0 {
			t.Errorf("%s.reltuples = %v, want 0: analyzed although another table failed", table, n)
		}
	}

	// An interrupted run (or a lost session) ends the pass: every table left
	// is reported.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if j.analyzeTables(cancelled, conn, plan) {
		t.Error("an interrupted ANALYZE was reported as complete")
	}
	wantOut("WARNING: no planner statistics for any of the 2 tables: context canceled" + advice)

	if !j.analyzeTables(ctx, conn, plan) {
		t.Error("the owner's ANALYZE was reported incomplete")
	}
	if strings.Contains(buf.String(), "WARNING") {
		t.Errorf("a complete ANALYZE warns")
	}
	wantOut("collecting planner statistics for 2 tables (ANALYZE)", "analyzed 2 tables in ")
}

// The copy is committed before ANALYZE starts, so losing the session there
// does not fail it: exit 0, the rows are in, and the last line says what is
// still owed. Its own database, because the hook ends every other session in
// the database.
func TestAnalyzeFailureKeepsTheCopy(t *testing.T) {
	pgURL := usersPGAdminURL(t, usersPGTarget(t))
	pg, err := sql.Open(dbx.PostgresDriverName, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())

	afterCommit = func() { endOtherSessions(t, pg) }
	t.Cleanup(func() { afterCommit = nil })

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
	if !regexp.MustCompile(`WARNING: no planner statistics for any of the \d+ tables: `).MatchString(out) {
		t.Errorf("output does not warn about the missing statistics:\n%s", out)
	}
	for _, s := range []string{"The copy itself is committed and verified", "run ANALYZE in this database",
		"the copy is verified; planner statistics are incomplete: run ANALYZE (see the WARNING above)"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}
	if n := count(t, pg, "transmissions"); n != 4 {
		t.Errorf("transmissions has %d rows, want the 4 copied", n)
	}
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", pgURL)
	wantOK(t, code, out)
}

// endOtherSessions ends every other client session in pg's database and
// waits until they are gone: the copy's connections, when called from a hook
// in a test that has a database of its own.
func endOtherSessions(t *testing.T, pg *sql.DB) {
	t.Helper()
	const others = ` FROM pg_stat_activity WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()`
	if _, err := pg.Exec(`SELECT pg_terminate_backend(pid)` + others); err != nil {
		t.Errorf("end the copy's sessions: %v", err)
	}
	for left, tries := 1, 0; left > 0; tries++ {
		if err := pg.QueryRow(`SELECT COUNT(*)` + others).Scan(&left); err != nil || tries > 500 {
			t.Errorf("the copy's sessions did not end: %d left (%v)", left, err)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// notSent is an error pgx marks as raised before anything reached the server.
type notSent struct{}

func (notSent) Error() string     { return "not sent" }
func (notSent) SafeToRetry() bool { return true }

func TestCommitRefused(t *testing.T) {
	for _, c := range []struct {
		err     error
		refused bool
	}{
		{&pgconn.PgError{SeverityUnlocalized: "ERROR", Code: "40001"}, true}, // the server said no
		{fmt.Errorf("commit: %w", pgx.ErrTxCommitRollback), true},            // it answered ROLLBACK
		{notSent{}, true}, // COMMIT never left this process
		{fmt.Errorf("commit: %w", sql.ErrTxDone), true},                       // database/sql had already rolled it back
		{&pgconn.PgError{SeverityUnlocalized: "FATAL", Code: "57P01"}, false}, // the session was ended: before the commit, or after it?
		{io.ErrUnexpectedEOF, false},
		{context.DeadlineExceeded, false},
	} {
		if got := commitRefused(c.err); got != c.refused {
			t.Errorf("commitRefused(%v) = %v, want %v", c.err, got, c.refused)
		}
	}
}

// When the session ends as COMMIT is sent, the tool cannot know whether the
// server committed, and must not claim a rollback: it says the outcome is
// unknown and how to find out. Here the server had not committed, so verify
// then shows the empty target and the same command copies. Its own database,
// because the hook ends every other session in the database.
func TestLostCommitAnswerIsReportedAsUnknown(t *testing.T) {
	pgURL := usersPGAdminURL(t, usersPGTarget(t))
	pg, err := sql.Open(dbx.PostgresDriverName, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())

	beforeCommit = func() { endOtherSessions(t, pg) }
	t.Cleanup(func() { beforeCommit = nil })
	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	// The test password is the word "corescope", which the scrubber hides
	// wherever it occurs: hence the cut command name.
	wantFail(t, code, out, "FAILED: commit on ", "but its answer did not arrive, so the outcome is unknown",
		"-migrate verify). If they match, the copy is in and only ANALYZE is left to run; if the target is empty, rerun the same command")
	for _, s := range []string{"rolled back", "still an empty target", "OK:"} {
		if strings.Contains(out, s) {
			t.Errorf("output claims %q although the outcome of COMMIT is unknown:\n%s", s, out)
		}
	}

	beforeCommit = nil
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", pgURL)
	wantFail(t, code, out, "MISMATCH rows a=4 b=0")
	code, out = run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
}
