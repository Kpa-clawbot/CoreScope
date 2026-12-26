package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/meshcore-analyzer/dbschema"
	"github.com/meshcore-analyzer/dbschema/pgschema"
	"github.com/meshcore-analyzer/dbx"
	"github.com/meshcore-analyzer/users"
)

// progressEvery is how often a long table logs an interim row count.
const progressEvery = 30 * time.Second

// slowAnalyze is how long one table's ANALYZE takes before it gets a log
// line of its own.
const slowAnalyze = time.Second

type copyJob struct {
	lg    *log.Logger
	src   side
	batch int
	rows  int64 // total rows written

	// users marks a copy-users job: the target is the Postgres accounts
	// schema (connected to with search_path set), created through
	// users.OpenPostgres instead of pgschema.Apply.
	users bool

	// allowPending is -allow-pending-migrations on a SQLite source: tables
	// and nullable columns the source never got (their migrations did not
	// run) are read as empty / NULL instead of failing the copy.
	allowPending bool
	absent       map[string]bool            // target tables the source lacks
	absentCols   map[string]map[string]bool // per table: target columns the source lacks

	// allowDropped is -allow-dropped-data: source tables and columns the
	// target schema has no counterpart for are left out even when they hold
	// data, instead of failing the copy. dropped lists the ones that do.
	allowDropped bool
	dropped      []oneSided

	// rejected lists the source values the target cannot store; see
	// checkOnly. repairableRejects counts those -repair-text would repair.
	rejected          valueReport
	repairableRejects int64

	// repairText is -repair-text on a Postgres target: text only Postgres
	// refuses is stored as repairText returns it instead of being rejected.
	// repaired lists those values.
	repairText bool
	repaired   valueReport

	// pgWarning is the first warning the Postgres write session received
	// since analyzeTables last cleared it. analyzeOwed: the copy is
	// committed, but ANALYZE did not cover every table.
	pgWarning   string
	analyzeOwed bool
}

// allowDroppedHelp is the -allow-dropped-data help text of copy and copy-users.
const allowDroppedHelp = "accept a source holding rows in a table, or values in a column, that the target schema has no counterpart for; that data is NOT copied"

// verified ends the final OK line: what the verification covered, what
// -repair-text changed, and whether ANALYZE is still owed.
func (j *copyJob) verified() string {
	s := "the copy is verified"
	if len(j.dropped) > 0 {
		s = "the copied tables are verified, but -allow-dropped-data left out of the copy: " + joinOneSided(j.dropped)
	}
	if n := j.repaired.total; n > 0 {
		s += "; -repair-text stored " + plural(n, "text value") + " with U+FFFD in place of invalid UTF-8 and NUL bytes"
	}
	if j.analyzeOwed {
		s += "; planner statistics are incomplete: run ANALYZE (see the WARNING above)"
	}
	return s
}

// runCopy implements `corescope-migrate copy -from <db> -to <db> [-batch N]`.
func runCopy(ctx context.Context, args []string, lg *log.Logger, sw *scrubWriter) error {
	fs := flag.NewFlagSet("copy", flag.ContinueOnError)
	fs.SetOutput(lg.Writer())
	fromArg := fs.String("from", "", "source database (sqlite:<path> or postgres://user@host/db); must be fully migrated")
	toArg := fs.String("to", "", "target database (sqlite:<path> or postgres://user@host/db); must be empty")
	batch := fs.Int("batch", 5000, "rows per COPY call (Postgres target) or per transaction (SQLite target)")
	allowPending := fs.Bool("allow-pending-migrations", false,
		"accept a SQLite source whose _async_migrations table is missing or unfinished (e.g. one prepared by `-db`); its data is copied as it is")
	allowDropped := fs.Bool("allow-dropped-data", false, allowDroppedHelp)
	repair := fs.Bool("repair-text", false, repairTextHelp)
	fs.Usage = usageFor(fs, "copy -from <db> -to <db> [-batch 5000] [-allow-pending-migrations] [-allow-dropped-data] [-repair-text]",
		"corescope-migrate copy -from sqlite:/var/lib/corescope/meshcore.db -to postgres://corescope@db.example/corescope")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if *fromArg == "" || *toArg == "" || *batch < 1 || fs.NArg() > 0 {
		fs.Usage()
		return errUsage
	}
	from, err := parseDBRef(*fromArg)
	if err != nil {
		return fmt.Errorf("-from: %w", err)
	}
	to, err := parseDBRef(*toArg)
	if err != nil {
		return fmt.Errorf("-to: %w", err)
	}
	sw.add(from, to)

	lg.Printf("copy %s -> %s (batch %d)", from.display, to.display, *batch)
	lg.Printf("WARNING: stop every writer (the ingestor) on the source first: the copy reads one snapshot, and rows written after it are not copied")

	src, closeSrc, err := openSource(ctx, from, *allowPending, lg)
	if err != nil {
		return err
	}
	defer closeSrc()

	job := &copyJob{lg: lg, src: src, batch: *batch, allowPending: *allowPending && from.kind == sqliteBackend,
		allowDropped: *allowDropped, repairText: *repair && to.kind == postgresBackend,
		absent: map[string]bool{}, absentCols: map[string]map[string]bool{}}
	if *repair && to.kind != postgresBackend {
		lg.Printf("-repair-text has no effect on a SQLite target: SQLite stores text as it is")
	}
	start := time.Now()
	if to.kind == postgresBackend {
		err = job.intoPostgres(ctx, to)
	} else {
		err = job.intoSQLite(ctx, to)
	}
	if err != nil {
		return err
	}
	lg.Printf("OK: copied %d rows into %s in %s; %s", job.rows, to.display, time.Since(start).Round(time.Millisecond), job.verified())
	return nil
}

// plan returns the target tables to copy in foreign-key order (parents
// first), after checking the source can supply every target column. Tables
// and columns only the source has are not copied: each is reported, and the
// ones holding data fail the plan unless -allow-dropped-data is given.
func (j *copyJob) plan(ctx context.Context, tgt *schema) ([]*table, error) {
	var names []string
	for _, name := range tgt.sortedNames() {
		if skipReason(name) != "" {
			continue
		}
		tt := tgt.tables[name]
		st := j.src.schema.tables[name]
		if len(tt.pk) == 0 {
			return nil, fmt.Errorf("target table %s has no primary key", name)
		}
		if st == nil {
			if !j.allowPending {
				return nil, fmt.Errorf("source has no table %s that the target schema has; is the source fully migrated?%s", name, j.flagHint())
			}
			if bookkeepingTables[name] {
				j.lg.Printf("source has no %s; the target keeps its own rows", name)
			} else {
				j.lg.Printf("WARNING: -allow-pending-migrations: source has no table %s (the migration creating it never ran); the target table stays empty", name)
			}
			j.absent[name] = true
			names = append(names, name)
			continue
		}
		for _, c := range tt.cols {
			if st.colIndex(c.name) >= 0 {
				continue
			}
			if !j.allowPending {
				return nil, fmt.Errorf("source table %s lacks column %s that the target has; is the source fully migrated?%s", name, c.name, j.flagHint())
			}
			if c.notNull {
				return nil, fmt.Errorf("source table %s lacks column %s, which is NOT NULL in the target; start the ingestor once on the source so its migrations add it", name, c.name)
			}
			j.lg.Printf("WARNING: -allow-pending-migrations: source table %s has no column %s (the migration adding it never ran); it is copied as NULL", name, c.name)
			if j.absentCols[name] == nil {
				j.absentCols[name] = map[string]bool{}
			}
			j.absentCols[name][c.name] = true
		}
		names = append(names, name)
	}

	all := map[string]bool{}
	for n := range tgt.tables {
		all[n] = true
	}
	for n := range j.src.schema.tables {
		all[n] = true
	}
	var seen []string
	for n := range all {
		seen = append(seen, n)
	}
	sort.Strings(seen)
	for _, n := range seen {
		if r := skipReason(n); r != "" {
			j.lg.Printf("skipping %s: %s", n, r)
		}
	}
	only, err := onlyOnA(ctx, j.src, tgt)
	if err != nil {
		return nil, fmt.Errorf("source: %w", err)
	}
	for _, o := range only {
		j.lg.Printf("WARNING: source %s has no counterpart in the target schema; it is NOT copied", o)
	}
	if j.dropped = holdingData(only); len(j.dropped) > 0 && !j.allowDropped {
		return nil, fmt.Errorf("source holds data the target schema has no counterpart for, which the copy would drop: %s. Nothing was copied. Pass -allow-dropped-data to copy without it",
			joinOneSided(j.dropped))
	}

	order, err := fkOrder(tgt, names)
	if err != nil {
		return nil, err
	}
	out := make([]*table, len(order))
	for i, n := range order {
		out[i] = tgt.tables[n]
	}
	return out, nil
}

// flagHint points a SQLite-source refusal at -allow-pending-migrations.
func (j *copyJob) flagHint() string {
	if j.src.kind != sqliteBackend {
		return ""
	}
	return " Start the ingestor once on the source, or pass -allow-pending-migrations to copy it as it is"
}

func skipReason(name string) string {
	if r, ok := skipTables[name]; ok {
		return r
	}
	if strings.HasPrefix(name, "sqlite_") {
		return "SQLite-internal"
	}
	return ""
}

// checkEmpty refuses a target that already holds rows in any data table.
// The bookkeeping tables are exempt: schema creation seeds them.
func checkEmpty(ctx context.Context, q queryer, ref dbRef, plan []*table) error {
	for _, t := range plan {
		if bookkeepingTables[t.name] {
			continue
		}
		var one int
		err := q.QueryRowContext(ctx, `SELECT 1 FROM `+dbx.QuoteIdent(t.name)+` LIMIT 1`).Scan(&one)
		if err == nil {
			return fmt.Errorf("target is not empty (table %s has rows); refusing to overwrite. Copy into a fresh target: a SQLite path that does not exist yet, or an empty Postgres database", t.name)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check %s on %s: %w", t.name, ref.display, err)
		}
	}
	return nil
}

// progress logs one line per table, plus an interim line on long tables.
type progress struct {
	lg    *log.Logger
	table string
	start time.Time
	last  time.Time
	n     int64
}

func newProgress(lg *log.Logger, table string) *progress {
	now := time.Now()
	return &progress{lg: lg, table: table, start: now, last: now}
}

func (p *progress) add(k int64) {
	p.n += k
	if now := time.Now(); now.Sub(p.last) >= progressEvery {
		p.last = now
		p.lg.Printf("  … %s: %d rows so far", p.table, p.n)
	}
}

func (p *progress) done() { p.finish("copied", 28) }

// checked is done for a table that was only checked, not written.
func (p *progress) checked() { p.finish("checked", 27) }

func (p *progress) finish(verb string, width int) {
	el := time.Since(p.start)
	rate := float64(p.n) / el.Seconds()
	p.lg.Printf("%s %-*s %10d rows in %8s (%.0f rows/s)", verb, width, p.table, p.n, el.Round(time.Millisecond), rate)
}

// upsertStmt writes a bookkeeping row over the seeded one with the same key.
func upsertStmt(t *table) string {
	cols := t.colNames()
	q := make([]string, len(cols))
	for i := range q {
		q[i] = "?"
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = dbx.QuoteIdent(c)
	}
	var pk, set []string
	for _, idx := range t.pk {
		pk = append(pk, dbx.QuoteIdent(cols[idx]))
	}
	for i, c := range cols {
		if !containsInt(t.pk, i) {
			set = append(set, dbx.QuoteIdent(c)+" = excluded."+dbx.QuoteIdent(c))
		}
	}
	action := "DO NOTHING"
	if len(set) > 0 {
		action = "DO UPDATE SET " + strings.Join(set, ", ")
	}
	return "INSERT INTO " + dbx.QuoteIdent(t.name) + " (" + strings.Join(quoted, ", ") + ") VALUES (" +
		strings.Join(q, ", ") + ") ON CONFLICT (" + strings.Join(pk, ", ") + ") " + action
}

func insertStmt(t *table) string {
	cols := t.colNames()
	quoted := make([]string, len(cols))
	q := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = dbx.QuoteIdent(c)
		q[i] = "?"
	}
	return "INSERT INTO " + dbx.QuoteIdent(t.name) + " (" + strings.Join(quoted, ", ") + ") VALUES (" + strings.Join(q, ", ") + ")"
}

// unfinishedAsync reports whether raw is an _async_migrations row whose
// status is not 'done'.
func unfinishedAsync(t *table, raw []any) bool {
	if t.name != "_async_migrations" {
		return false
	}
	i := t.colIndex("status")
	return i >= 0 && raw[i] != "done"
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// upsertTable copies a bookkeeping table row by row (they hold tens of rows).
func (j *copyJob) upsertTable(ctx context.Context, ex execer, kind backend, t *table) error {
	p := newProgress(j.lg, t.name)
	q := upsertStmt(t)
	if kind == postgresBackend {
		q = dbx.Rebind(q)
	}
	s, err := openStream(ctx, j.src.q, j.src.kind, t, t.colNames(), j.absentCols[t.name], true)
	if err != nil {
		return err
	}
	defer s.close()
	row := make([]any, len(t.cols))
	for {
		ok, err := s.next()
		if err != nil {
			return fmt.Errorf("read %s: %w", t.name, err)
		}
		if !ok {
			break
		}
		if unfinishedAsync(t, s.vals) {
			// Only present with -allow-pending-migrations. Copying it would
			// overwrite a Postgres target's seeded 'done' and make its
			// ingestor run a backfill meant for SQLite.
			continue
		}
		if !j.normalizeRow(t, s.vals, row, kind == postgresBackend) {
			p.add(1)
			return j.checkRows(t, s, row, kind == postgresBackend, p)
		}
		if _, err := ex.ExecContext(ctx, q, row...); err != nil {
			return j.repairCollision(t, fmt.Errorf("write %s row %s: %w", t.name, describePK(t, s.vals, j.users), err))
		}
		p.add(1)
	}
	j.rows += p.n
	p.done()
	return nil
}

// ── Postgres target ──────────────────────────────────────────────────────

// intoPostgres copies into a Postgres target inside ONE transaction. A
// failure at any point (including verify, which runs before COMMIT) rolls
// everything back, so the target is left exactly as it was: schema present,
// data tables empty, which the empty-target rule accepts on a rerun. Postgres
// rolls back by discarding the transaction id, so even a 20M-row abort is
// instant, and an aborted COPY leaves only dead tuples for autovacuum.
// Per-table transactions would instead leave a half-loaded target that the
// operator has to drop by hand.
func (j *copyJob) intoPostgres(ctx context.Context, to dbRef) (err error) {
	connURL := to.url
	if j.users {
		if connURL, err = usersPGURL(to.url); err != nil {
			return err
		}
	}
	admin, err := sql.Open(dbx.PostgresDriverName, connURL)
	if err != nil {
		return fmt.Errorf("open %s: %w", to.display, err)
	}
	defer admin.Close()
	if err := pingDB(ctx, admin, postgresBackend); err != nil {
		return fmt.Errorf("connect to %s: %w", to.display, err)
	}
	if err := refuseForeignSchema(ctx, admin, to); err != nil {
		return err
	}
	if j.users {
		// Same migrations the server runs; the schema must be owned by the
		// connecting role. It takes the URL without search_path: it sets its own.
		st, err := users.OpenPostgres(to.url)
		if err != nil {
			return fmt.Errorf("open the accounts store on %s: %w", to.display, err)
		}
		st.Close()
	} else if err := pgschema.Apply(ctx, admin, j.lg.Printf); err != nil {
		return fmt.Errorf("create schema on %s: %w", to.display, err)
	} else if err := pgschema.EnsureControlGrants(ctx, admin); err != nil {
		// As the ingestor does at every start: scripts/postgres-roles.sh grants
		// the control tables only if they exist, and Apply just created them,
		// so a server started straight after the copy would otherwise be
		// refused USAGE on corescope_control. No-op without the role.
		return fmt.Errorf("grant the control tables on %s: %w", to.display, err)
	}
	tgt, err := loadSchema(ctx, admin, postgresBackend)
	if err != nil {
		return fmt.Errorf("read schema of %s: %w", to.display, err)
	}
	if j.users {
		fixupUsersSchema(tgt, postgresBackend)
	}
	plan, err := j.plan(ctx, tgt)
	if err != nil {
		return err
	}
	if err := checkEmpty(ctx, admin, to, plan); err != nil {
		return err
	}

	wdb, err := j.openPGWriter(connURL)
	if err != nil {
		return fmt.Errorf("open %s: %w", to.display, err)
	}
	defer wdb.Close()
	conn, err := wdb.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", to.display, err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin on %s: %w", to.display, err)
	}
	committed, commitUnknown := false, false
	defer func() {
		switch {
		case committed:
		case commitUnknown:
			verify := "verify"
			if j.users {
				verify = "verify-users"
			}
			if j.repairText {
				verify += " -repair-text"
			}
			j.lg.Printf("COMMIT was sent to %s but its answer did not arrive, so the outcome is unknown: the target holds the whole copy or none of it. "+
				"Compare it with the source (corescope-migrate %s). If they match, the copy is in and only ANALYZE is left to run; "+
				"if the target is empty, rerun the same command", to.display, verify)
		default:
			tx.Rollback()
			next := "; fix the cause above and rerun the same command"
			if j.repairableRejects > 0 {
				next = "" // the failure names the other way to rerun: -repair-text
			}
			j.lg.Printf("the target transaction was rolled back: %s has the CoreScope schema but none of the copied rows, so it is still an empty target%s", to.display, next)
		}
	}()

	err = j.copyTables(ctx, plan, postgresBackend, func(t *table) error {
		if bookkeepingTables[t.name] {
			return j.upsertTable(ctx, tx, postgresBackend, t)
		}
		return j.copyToPostgres(ctx, conn, t)
	})
	if err != nil {
		return err
	}
	j.repaired.log(j.lg, "repaired", "")
	if err := resetIdentities(ctx, tx, plan); err != nil {
		return err
	}
	results, err := compareTables(ctx, j.src, side{q: tx, kind: postgresBackend, schema: tgt, redact: j.users}, j.repairText)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if err := reportResults(j.lg, results, j.dropped, true); err != nil {
		return err
	}
	if beforeCommit != nil {
		beforeCommit()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("commit on %s: %w", to.display, err) // interrupted before COMMIT was sent
	}
	if err := tx.Commit(); err != nil {
		commitUnknown = !commitRefused(err)
		return fmt.Errorf("commit on %s: %w", to.display, err)
	}
	committed = true
	if afterCommit != nil {
		afterCommit()
	}
	j.analyzeOwed = !j.analyzeTables(ctx, conn, plan)
	return nil
}

// beforeCommit and afterCommit, when set (tests only), run just before the
// COMMIT of a Postgres copy and between it and ANALYZE.
var beforeCommit, afterCommit func()

// commitRefused reports whether err, returned by COMMIT, means the
// transaction was not committed: the server answered with an error, or with
// ROLLBACK because the transaction had already failed, or COMMIT never left
// this process. Anything else (a lost connection, a session the server
// ended, a timeout) leaves the outcome unknown: the server may have
// committed before its answer was lost.
func commitRefused(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.SeverityUnlocalized == "ERROR"
	}
	// database/sql returns sql.ErrTxDone itself, without sending COMMIT, for
	// a transaction it already rolled back (an interrupt that landed after
	// the caller's check). A bare context error stays "unknown": it cannot
	// be told apart from one the driver returns after COMMIT left.
	if errors.Is(err, sql.ErrTxDone) {
		return true
	}
	return errors.Is(err, pgx.ErrTxCommitRollback) || pgconn.SafeToRetry(err)
}

// refuseForeignSchema refuses a target schema that already holds tables,
// views or sequences but no schema_version: someone else's database, which
// pgschema.Apply would otherwise fill with CoreScope tables. It runs before
// Apply, so nothing is created.
func refuseForeignSchema(ctx context.Context, q queryer, to dbRef) error {
	var schemaName sql.NullString
	var relations int
	var hasVersion bool
	err := q.QueryRowContext(ctx, `SELECT current_schema(),
		(SELECT COUNT(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')),
		EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = current_schema() AND c.relname = 'schema_version' AND c.relkind IN ('r', 'p'))`).
		Scan(&schemaName, &relations, &hasVersion)
	if err != nil {
		return fmt.Errorf("inspect target schema on %s: %w", to.display, err)
	}
	if relations > 0 && !hasVersion {
		return fmt.Errorf("target schema %q on %s holds %d tables, views, or sequences but no CoreScope schema_version: it is not a CoreScope database. Refusing to create anything in it; use an empty database or schema",
			schemaName.String, to.display, relations)
	}
	return nil
}

// openPGWriter opens the Postgres write session on pgx's own database/sql
// driver instead of dbx's wrapper: COPY needs the *stdlib.Conn that
// sql.Conn.Raw hands out, which the wrapper hides. SQL sent on it uses $n
// placeholders (dbx.Rebind). A warning from the server is kept in
// j.pgWarning: see analyzeTables.
func (j *copyJob) openPGWriter(connURL string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(connURL)
	if err != nil {
		return nil, err
	}
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if n.SeverityUnlocalized == "WARNING" && j.pgWarning == "" {
			j.pgWarning = n.Message
		}
	}
	return stdlib.OpenDB(*cfg), nil
}

// analyzeTables collects planner statistics for the copied tables, one
// ANALYZE per table. A bulk load leaves none until autovacuum reaches each
// table, and until then queries are planned blind: on one 9.25M-row install
// the first start after a copy took 168 s, against 40 s with statistics.
//
// It runs after COMMIT and cannot fail the copy, which is complete and
// verified by then: it reports whether every table was analyzed, and
// otherwise logs which were not and what the operator should run. The role
// that created the tables owns them and may analyze them (the writer; for
// copy-users the accounts role). For a table the role may not analyze the
// server only warns, so a warning during the statement counts as not
// analyzed.
func (j *copyJob) analyzeTables(ctx context.Context, ex execer, plan []*table) bool {
	j.lg.Printf("the copy is committed; collecting planner statistics for %d tables (ANALYZE)", len(plan))
	start := time.Now()
	var missed []string // tables left without statistics
	var why string      // the reason for the first of them
	miss := func(t *table, reason string) {
		if missed = append(missed, t.name); why == "" {
			why = reason
		}
	}
	// dead: the run was interrupted or the session is gone, so nothing more
	// can be analyzed. An interrupt is reported as such, not as what the
	// driver makes of a statement sent after it.
	dead := ctx.Err()
	if dead == nil {
		// The warning has to reach this session whatever client_min_messages
		// the role or the database sets.
		_, dead = ex.ExecContext(ctx, `SET client_min_messages = warning`)
	}
	for _, t := range plan {
		if dead == nil {
			dead = ctx.Err()
		}
		if dead != nil {
			miss(t, dead.Error())
			continue
		}
		j.pgWarning = ""
		t0 := time.Now()
		_, err := ex.ExecContext(ctx, `ANALYZE `+dbx.QuoteIdent(t.name))
		var pgErr *pgconn.PgError
		switch {
		case err == nil && j.pgWarning != "":
			miss(t, "the server said: "+j.pgWarning)
		case err == nil:
			if el := time.Since(t0); el >= slowAnalyze {
				j.lg.Printf("analyzed %-26s in %8s", t.name, el.Round(time.Millisecond))
			}
		case errors.As(err, &pgErr) && ctx.Err() == nil:
			// The server refused this statement (a timeout, a lock): the
			// next table may still work.
			miss(t, err.Error())
		default:
			if dead = ctx.Err(); dead == nil {
				dead = err
			}
			miss(t, dead.Error())
		}
	}
	if len(missed) > 0 {
		which := fmt.Sprintf("any of the %d tables", len(plan))
		if len(missed) < len(plan) {
			which = fmt.Sprintf("%d of %d tables (%s)", len(missed), len(plan), strings.Join(missed, ", "))
		}
		j.lg.Printf("WARNING: no planner statistics for %s: %s. The copy itself is committed and verified. "+
			"Until those tables are analyzed, PostgreSQL plans queries on them without statistics, which makes the first start slow: "+
			"run ANALYZE in this database as the tables' owner or a superuser", which, why)
		return false
	}
	j.lg.Printf("analyzed %d tables in %s: the planner has statistics for the copied data", len(plan), time.Since(start).Round(time.Millisecond))
	return true
}

// copySource feeds at most limit normalised rows to one CopyFrom call. A row
// the target cannot store ends the call with errRejected.
type copySource struct {
	j     *copyJob
	s     *rowStream
	t     *table
	row   []any
	limit int
	n     int
	read  int64 // rows taken from s, over every CopyFrom call
	done  bool
	err   error
}

func (c *copySource) Next() bool {
	if c.n >= c.limit || c.done || c.err != nil {
		return false
	}
	ok, err := c.s.next()
	if err != nil {
		c.err = fmt.Errorf("read source %s: %w", c.t.name, err)
		return false
	}
	if !ok {
		c.done = true
		return false
	}
	c.read++
	if !c.j.normalizeRow(c.t, c.s.vals, c.row, true) {
		c.err = errRejected
		return false
	}
	c.n++
	return true
}

// Values may return the same slice every row: pgx encodes it before calling
// Next again.
func (c *copySource) Values() ([]any, error) { return c.row, nil }
func (c *copySource) Err() error             { return c.err }

// copyToPostgres streams one table into the open transaction on conn with
// COPY, batch rows per CopyFrom call. At the first row Postgres cannot store
// it stops writing and only checks the rest of the table.
func (j *copyJob) copyToPostgres(ctx context.Context, conn *sql.Conn, t *table) error {
	p := newProgress(j.lg, t.name)
	// SQLite reads in rowid/primary-key order for free; Postgres heap order
	// is already insertion order, and ORDER BY there would cost a sort.
	s, err := openStream(ctx, j.src.q, j.src.kind, t, t.colNames(), j.absentCols[t.name], j.src.kind == sqliteBackend)
	if err != nil {
		return err
	}
	defer s.close()
	cs := &copySource{j: j, s: s, t: t, row: make([]any, len(t.cols)), limit: j.batch}
	ident := pgx.Identifier{t.name}
	cols := t.colNames()
	err = conn.Raw(func(dc any) error {
		sc, ok := dc.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected Postgres driver connection %T", dc)
		}
		pc := sc.Conn()
		for !cs.done {
			cs.n = 0
			n, err := pc.CopyFrom(ctx, ident, cols, cs)
			if err != nil {
				if cs.err != nil {
					return cs.err
				}
				return j.repairCollision(t, fmt.Errorf("COPY into %s (rows %d to %d): %w", t.name, p.n+1, p.n+int64(j.batch), err))
			}
			p.add(n)
		}
		return nil
	})
	if errors.Is(err, errRejected) {
		p.n = cs.read
		return j.checkRows(t, s, cs.row, true, p)
	}
	if err != nil {
		return err
	}
	j.rows += p.n
	p.done()
	return nil
}

// resetIdentities moves every identity sequence past the copied ids, so the
// next default id is MAX(id)+1 (1 on an empty table). setval is not
// transactional; if the copy later rolls back the sequence stays moved, which
// is harmless, and a rerun sets it again.
func resetIdentities(ctx context.Context, tx *sql.Tx, plan []*table) error {
	for _, t := range plan {
		if t.serial == "" {
			continue
		}
		q := `SELECT setval(pg_get_serial_sequence($1, $2), COALESCE((SELECT MAX(` + dbx.QuoteIdent(t.serial) +
			`) FROM ` + dbx.QuoteIdent(t.name) + `), 0) + 1, false)`
		var v sql.NullInt64
		if err := tx.QueryRowContext(ctx, q, dbx.QuoteIdent(t.name), t.serial).Scan(&v); err != nil {
			return fmt.Errorf("reset identity %s.%s: %w", t.name, t.serial, err)
		}
		if !v.Valid {
			return fmt.Errorf("reset identity %s.%s: no sequence found", t.name, t.serial)
		}
	}
	return nil
}

// ── SQLite target ────────────────────────────────────────────────────────

// intoSQLite builds the copy in <path>.partial and publishes it as <path>
// only after it is verified, so <path> exists only as a complete, verified
// copy. A failure leaves the .partial file, which is never mistaken for a
// database: the next run refuses until it is deleted, and says how.
//
// File handling is race-free against an existing or appearing <path>: every
// check uses Lstat (a symlink counts as existing, dangling or not), the work
// file is created with O_EXCL|O_NOFOLLOW before SQLite opens it, and the
// copy is published with link(2), which fails rather than replace <path>.
func (j *copyJob) intoSQLite(ctx context.Context, to dbRef) (err error) {
	path := to.path
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("target SQLite file %s already exists; refusing to overwrite. Give a path that does not exist yet", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	for _, sfx := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + sfx); err == nil {
			return fmt.Errorf("%s%s exists (left over from an earlier database at this path); refusing to create a new database next to it. Remove it or choose another path", path, sfx)
		}
	}
	partial := path + ".partial"
	sidecars := []string{partial, partial + "-wal", partial + "-shm", partial + "-journal"}
	quoted := make([]string, len(sidecars))
	for i, f := range sidecars {
		quoted[i] = shellQuote(f)
	}
	cleanup := "rm -f " + strings.Join(quoted, " ")
	for _, f := range sidecars {
		if _, err := os.Lstat(f); err == nil {
			return fmt.Errorf("%s exists: an earlier copy into %s did not finish. It is not a usable database; delete it and rerun: %s", f, path, cleanup)
		}
	}

	// Plan against the end-state schema in memory first, so a source the
	// plan refuses leaves no work file behind to block the rerun.
	tgt, err := sqliteEndStateSchema(ctx)
	if err != nil {
		return err
	}
	plan, err := j.plan(ctx, tgt)
	if err != nil {
		return err
	}

	// Create the work file ourselves: O_EXCL fails on anything already at
	// the name, a symlink included, so SQLite never writes through one.
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_EXCL|oNoFollow, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", partial, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("create %s: %w", partial, err)
	}

	db, err := sql.Open("sqlite3", dbschema.WriterDSN(partial))
	if err != nil {
		return fmt.Errorf("open %s: %w", partial, err)
	}
	db.SetMaxOpenConns(1)
	closed, verified := false, false
	defer func() {
		if !closed {
			db.Close()
		}
		switch {
		case err == nil:
		case verified:
			j.lg.Printf("the copy is complete and verified in %s but was NOT published as %s. Move it into place yourself without overwriting anything (mv -n %s %s), or delete it: %s",
				partial, path, shellQuote(partial), shellQuote(path), cleanup)
		default:
			j.lg.Printf("the copy did not finish; %s was NOT created. The incomplete output is %s, which is not a usable database. Delete it before rerunning: %s", path, partial, cleanup)
		}
	}()
	if _, err := db.ExecContext(ctx, dbschema.SQLiteEndState); err != nil {
		return fmt.Errorf("create schema in %s: %w", partial, err)
	}
	if err := checkEmpty(ctx, db, to, plan); err != nil {
		return err
	}

	err = j.copyTables(ctx, plan, sqliteBackend, func(t *table) error {
		if bookkeepingTables[t.name] {
			return j.inSQLiteTx(ctx, db, func(tx *sql.Tx) error { return j.upsertTable(ctx, tx, sqliteBackend, t) })
		}
		return j.insertIntoSQLite(ctx, db, t)
	})
	if err != nil {
		return err
	}
	if err := fixSQLiteSequence(ctx, db, plan); err != nil {
		return err
	}
	results, err := compareTables(ctx, j.src, side{q: db, kind: sqliteBackend, schema: tgt}, false)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if err := reportResults(j.lg, results, j.dropped, true); err != nil {
		return err
	}

	// Closing the last connection checkpoints the WAL into the file and
	// deletes it; a -wal still present would not travel with the link.
	closed = true
	if err := db.Close(); err != nil {
		return fmt.Errorf("close %s: %w", partial, err)
	}
	if _, err := os.Lstat(partial + "-wal"); err == nil {
		return fmt.Errorf("%s-wal still exists after close; not publishing", partial)
	}
	verified = true
	if beforePublish != nil {
		beforePublish()
	}
	if err := os.Link(partial, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s appeared during the copy; it was not touched", path)
		}
		return fmt.Errorf("publish %s as %s with a hard link (needed so an existing file is never replaced): %w", partial, path, err)
	}
	if err := os.Remove(partial); err != nil {
		j.lg.Printf("WARNING: published %s, but could not remove the work file %s: %v", path, partial, err)
	}
	os.Remove(partial + "-shm") // only if a crashed reader left one
	return nil
}

// beforePublish, when set (tests only), runs between verify and publishing
// the SQLite copy.
var beforePublish func()

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sqliteEndStateSchema is the schema dbschema.SQLiteEndState creates, read
// from a throwaway in-memory database.
func sqliteEndStateSchema(ctx context.Context) (*schema, error) {
	mem, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, err
	}
	defer mem.Close()
	mem.SetMaxOpenConns(1) // each :memory: connection is its own database
	if _, err := mem.ExecContext(ctx, dbschema.SQLiteEndState); err != nil {
		return nil, fmt.Errorf("SQLite end-state schema: %w", err)
	}
	s, err := loadSchema(ctx, mem, sqliteBackend)
	if err != nil {
		return nil, fmt.Errorf("SQLite end-state schema: %w", err)
	}
	return s, nil
}

func (j *copyJob) inSQLiteTx(ctx context.Context, db *sql.DB, f func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// insertIntoSQLite streams one table into the target with a prepared INSERT,
// committing every batch rows. At the first row the target cannot store it
// stops writing and only checks the rest of the table.
func (j *copyJob) insertIntoSQLite(ctx context.Context, db *sql.DB, t *table) error {
	p := newProgress(j.lg, t.name)
	s, err := openStream(ctx, j.src.q, j.src.kind, t, t.colNames(), j.absentCols[t.name], j.src.kind == sqliteBackend)
	if err != nil {
		return err
	}
	defer s.close()
	stmt, err := db.PrepareContext(ctx, insertStmt(t))
	if err != nil {
		return fmt.Errorf("prepare insert into %s: %w", t.name, err)
	}
	defer stmt.Close()
	row := make([]any, len(t.cols))
	for done := false; !done; {
		err := j.inSQLiteTx(ctx, db, func(tx *sql.Tx) error {
			ts := tx.StmtContext(ctx, stmt)
			defer ts.Close()
			n := 0
			for ; n < j.batch; n++ {
				ok, err := s.next()
				if err != nil {
					return fmt.Errorf("read source %s: %w", t.name, err)
				}
				if !ok {
					done = true
					break
				}
				if !j.normalizeRow(t, s.vals, row, false) {
					n++ // the refused row was read too
					done = true
					break
				}
				if _, err := ts.ExecContext(ctx, row...); err != nil {
					return fmt.Errorf("insert into %s row %s: %w", t.name, describePK(t, s.vals, j.users), err)
				}
			}
			p.add(int64(n))
			return nil
		})
		if err != nil {
			return err
		}
	}
	if j.checkOnly() {
		return j.checkRows(t, s, row, false, p)
	}
	j.rows += p.n
	p.done()
	return nil
}

// fixSQLiteSequence makes sqlite_sequence hold MAX(id) for every
// AUTOINCREMENT table. Inserting explicit ids already advances it; this
// states the invariant instead of relying on that.
func fixSQLiteSequence(ctx context.Context, db *sql.DB, plan []*table) error {
	for _, t := range plan {
		if t.serial == "" {
			continue
		}
		maxQ := `(SELECT MAX(` + dbx.QuoteIdent(t.serial) + `) FROM ` + dbx.QuoteIdent(t.name) + `)`
		res, err := db.ExecContext(ctx, `UPDATE sqlite_sequence SET seq = COALESCE(`+maxQ+`, 0) WHERE name = ?`, t.name)
		if err != nil {
			return fmt.Errorf("sqlite_sequence for %s: %w", t.name, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if _, err := db.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) SELECT ?, `+maxQ+` WHERE `+maxQ+` IS NOT NULL`, t.name); err != nil {
				return fmt.Errorf("sqlite_sequence for %s: %w", t.name, err)
			}
		}
	}
	return nil
}
