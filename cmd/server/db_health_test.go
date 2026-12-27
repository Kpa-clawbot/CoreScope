package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/meshcore-analyzer/dbschema"
	"github.com/meshcore-analyzer/dbx"
	"github.com/meshcore-analyzer/dbx/dbxtest"
)

// setDBHealthTiming changes the probe's interval and timeout for one test.
func setDBHealthTiming(t *testing.T, interval, timeout time.Duration) {
	t.Helper()
	oldInterval, oldTimeout := dbHealthInterval, dbHealthTimeout
	dbHealthInterval, dbHealthTimeout = interval, timeout
	t.Cleanup(func() { dbHealthInterval, dbHealthTimeout = oldInterval, oldTimeout })
}

// newSQLiteHealthDB returns the server's handle (OpenDB, read-only) on a
// SQLite file with the end-state schema, and the file's path. A writer keeps
// the file open, as the ingestor does.
func newSQLiteHealthDB(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "health.db")
	rw, err := sql.Open("sqlite3", path+"?_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rw.Close() })
	if _, err := rw.Exec(dbschema.SQLiteEndState); err != nil {
		t.Fatalf("apply SQLite end-state schema: %v", err)
	}
	db, err := OpenDB(path)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

// newPostgresClientDB returns a Postgres handle on dsn that has not connected
// yet. It needs no server: sql.Open only records the DSN.
func newPostgresClientDB(t *testing.T, dsn string) *DB {
	t.Helper()
	conn, err := sql.Open(dbx.PostgresDriverName, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &DB{conn: conn, pg: true}
}

// healthBackends opens the server's handle on each backend. The Postgres one
// skips its subtest without $CORESCOPE_TEST_PG_DSN.
var healthBackends = []struct {
	name string
	open func(t *testing.T) *DB
}{
	{"sqlite", func(t *testing.T) *DB { db, _ := newSQLiteHealthDB(t); return db }},
	{"postgres", func(t *testing.T) *DB { db, _ := newPostgresTestDB(t); return db }},
}

// slowRefusal: Windows retries a connect to a closed local port for about two
// seconds before it reports the refusal, so there a refused probe is not fast.
const slowRefusal = runtime.GOOS == "windows"

// closedLocalAddr returns a local address nothing listens on.
func closedLocalAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func healthProbes(db *DB) int {
	db.health.mu.Lock()
	defer db.health.mu.Unlock()
	return db.health.probes
}

// wantDBHealth fails unless db reports state. It returns when the database
// last answered.
func wantDBHealth(t *testing.T, db *DB, state string) time.Time {
	t.Helper()
	got, lastOK := db.healthState()
	if got != state {
		t.Fatalf("db state = %q, want %q", got, state)
	}
	return lastOK
}

// holdPool takes every connection db's pool may open, as requests in flight
// do, and returns the function that gives them back.
func holdPool(t *testing.T, db *DB) (release func()) {
	t.Helper()
	size := db.conn.Stats().MaxOpenConnections
	if size <= 0 {
		t.Fatal("the pool has no connection limit to fill")
	}
	var held []*sql.Conn
	release = func() {
		for _, c := range held {
			c.Close()
		}
		held = nil
	}
	t.Cleanup(release)
	for i := 0; i < size; i++ {
		c, err := db.conn.Conn(context.Background())
		if err != nil {
			t.Fatalf("take pool connection %d of %d: %v", i+1, size, err)
		}
		held = append(held, c)
	}
	return release
}

// A database no probe has asked is not known to be reachable: a server
// without a handle, and a handle before its first probe.
func TestDBHealthBeforeAnyProbe(t *testing.T) {
	var none *DB
	for name, db := range map[string]*DB{"no handle": none, "never probed": {}} {
		state, lastOK := db.healthState()
		if state != dbStateUnreachable || !lastOK.IsZero() {
			t.Errorf("%s: state %q, last ok %v; want %q and never", name, state, lastOK, dbStateUnreachable)
		}
	}
}

func TestDBHealthRecordStates(t *testing.T) {
	var h dbHealth
	now := time.Now()
	failed := errors.New("probe failed")
	steps := []struct{ probe, want string }{
		{dbStateOK, dbStateOK},
		{dbStateBusy, dbStateBusy},
		{dbStateOK, dbStateOK},
		{dbStateUnreachable, dbStateUnreachable},
		// A pool that fills up during an outage does not end the outage.
		{dbStateBusy, dbStateUnreachable},
		{dbStateBusy, dbStateUnreachable},
		{dbStateOK, dbStateOK},
		{dbStateBusy, dbStateBusy},
		{dbStateUnreachable, dbStateUnreachable},
	}
	var wantOK time.Time
	for i, s := range steps {
		now = now.Add(5 * time.Second)
		var err error
		if s.probe == dbStateOK {
			wantOK = now
		} else {
			err = failed
		}
		h.record(s.probe, err, now)
		if h.state != s.want || !h.checked.Equal(now) || !h.lastOK.Equal(wantOK) {
			t.Fatalf("step %d (%s): state %q checked %v lastOK %v; want %q, %v, %v",
				i, s.probe, h.state, h.checked, h.lastOK, s.want, now, wantOK)
		}
	}
}

// A failure is logged when it starts and then at most once per
// dbHealthLogEvery; its end is logged only if the failure was.
func TestDBHealthLogLines(t *testing.T) {
	if dbHealthLogEvery != time.Minute {
		t.Fatalf("this test is written for one line a minute, not one per %v", dbHealthLogEvery)
	}
	var h dbHealth
	start := time.Now()
	refused := errors.New("connection refused")
	full := errors.New("pool full")
	const s = time.Second
	steps := []struct {
		at    time.Duration
		state string
		err   error
		want  string
	}{
		{0, dbStateOK, nil, ""}, // a healthy start says nothing
		{5 * s, dbStateUnreachable, refused, "[db] health: unreachable: connection refused"},
		{10 * s, dbStateUnreachable, refused, ""},
		{60 * s, dbStateUnreachable, refused, ""}, // 55 s after the line
		{65 * s, dbStateUnreachable, refused, "[db] health: unreachable: connection refused (not ok for 1m0s)"},
		{70 * s, dbStateOK, nil, "[db] health: ok again after 1m5s"},
		{75 * s, dbStateOK, nil, ""},
		// Less than a minute after the last failure line: neither this
		// failure nor its end is logged.
		{80 * s, dbStateBusy, full, ""},
		{85 * s, dbStateOK, nil, ""},
		{130 * s, dbStateBusy, full, "[db] health: busy: pool full"},
		{135 * s, dbStateUnreachable, refused, ""},
		{190 * s, dbStateUnreachable, refused, "[db] health: unreachable: connection refused (not ok for 1m0s)"},
		{195 * s, dbStateOK, nil, "[db] health: ok again after 1m5s"},
	}
	for _, st := range steps {
		if got := h.record(st.state, st.err, start.Add(st.at)); got != st.want {
			t.Errorf("at %v (%s): logged %q, want %q", st.at, st.state, got, st.want)
		}
	}
}

// A state is only as good as the probe that produced it. When no probe has
// finished for two intervals and a timeout (one is stuck in the driver, or
// none runs), the database is reported unreachable, not ok for ever.
func TestDBHealthProbeOverdue(t *testing.T) {
	db := &DB{}
	now := time.Now()
	db.health.record(dbStateOK, nil, now)
	backdate := func(age time.Duration) {
		db.health.mu.Lock()
		db.health.checked = now.Add(-age)
		db.health.mu.Unlock()
	}

	backdate(dbHealthMaxAge() - time.Second)
	wantDBHealth(t, db, dbStateOK)

	backdate(dbHealthMaxAge() + time.Second)
	if lastOK := wantDBHealth(t, db, dbStateUnreachable); !lastOK.Equal(now) {
		t.Errorf("last ok = %v, want it kept at %v", lastOK, now)
	}
	if dbHealthMaxAge() < dbHealthInterval+dbHealthTimeout {
		t.Errorf("max age %v is shorter than an interval (%v) plus a probe (%v): a healthy probe would read as overdue",
			dbHealthMaxAge(), dbHealthInterval, dbHealthTimeout)
	}
}

// SQLite: a probe that has to open the database file and cannot is
// unreachable, and ok again once it can.
//
// A running server whose file is moved or deleted does not get there. Its
// pool keeps idle connections (two, with no lifetime), each keeps the file it
// opened, and the probe goes on reading that file: db stays ok, as the API
// documentation says. The test shows that first, then drops the idle
// connections (SetMaxIdleConns(0)) so that the probe has to open the file by
// its path.
func TestDBHealthSQLiteCannotOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not rename a database file that is open")
	}
	db, path := newSQLiteHealthDB(t)
	logs := captureLogs(t)
	ctx := context.Background()

	start := time.Now()
	db.probeHealth(ctx)
	lastOK := wantDBHealth(t, db, dbStateOK)
	if lastOK.Before(start) || lastOK.After(time.Now()) {
		t.Errorf("last ok = %v, want the time of the probe (after %v)", lastOK, start)
	}

	// The file is moved away. The connection the first probe left in the
	// pool still has it open, so the next probe reads it as before.
	gone := path + ".gone"
	if err := os.Rename(path, gone); err != nil {
		t.Fatal(err)
	}
	db.probeHealth(ctx)
	wantDBHealth(t, db, dbStateOK)
	if strings.Contains(logs.String(), "[db] health") {
		t.Errorf("a probe that was answered logged: %s", logs.String())
	}

	// With no connection kept in the pool, the probe opens the file by its
	// path, and there is none.
	db.conn.SetMaxIdleConns(0)
	db.probeHealth(ctx)
	lastOK = wantDBHealth(t, db, dbStateUnreachable)
	if !strings.Contains(logs.String(), "[db] health: unreachable: ") {
		t.Errorf("the failure was not logged: %q", logs.String())
	}
	db.probeHealth(ctx)
	if got := wantDBHealth(t, db, dbStateUnreachable); !got.Equal(lastOK) {
		t.Errorf("last ok moved to %v while the database was unreachable (was %v)", got, lastOK)
	}

	if err := os.Rename(gone, path); err != nil {
		t.Fatal(err)
	}
	db.probeHealth(ctx)
	if got := wantDBHealth(t, db, dbStateOK); !got.After(lastOK) {
		t.Errorf("last ok = %v after the recovery, want it later than %v", got, lastOK)
	}
	if !strings.Contains(logs.String(), "[db] health: ok again after ") {
		t.Errorf("the recovery was not logged: %q", logs.String())
	}
	if n := healthProbes(db); n != 5 {
		t.Errorf("probes counted = %d, want 5", n)
	}
}

// Both backends answer the probe.
func TestDBHealthProbeOnBothBackends(t *testing.T) {
	for _, b := range healthBackends {
		t.Run(b.name, func(t *testing.T) {
			db := b.open(t)
			wantDBHealth(t, db, dbStateUnreachable) // not probed yet
			start := time.Now()
			db.probeHealth(context.Background())
			if lastOK := wantDBHealth(t, db, dbStateOK); lastOK.Before(start) {
				t.Errorf("last ok = %v, want the time of the probe (after %v)", lastOK, start)
			}
		})
	}
}

// A pool whose connections are all in use is busy, not unreachable: the probe
// waits its timeout for one, reports that it could not ask, and is ok again
// as soon as one is free.
func TestDBHealthBusyPool(t *testing.T) {
	setDBHealthTiming(t, time.Hour, 300*time.Millisecond)
	for _, b := range healthBackends {
		t.Run(b.name, func(t *testing.T) {
			db := b.open(t)
			if db.conn.Stats().MaxOpenConnections == 0 {
				db.conn.SetMaxOpenConns(2) // the test handle on Postgres has no limit of its own
			}
			logs := captureLogs(t)
			ctx := context.Background()
			db.probeHealth(ctx)
			lastOK := wantDBHealth(t, db, dbStateOK)

			release := holdPool(t, db)
			start := time.Now()
			db.probeHealth(ctx)
			waited := time.Since(start)
			if got := wantDBHealth(t, db, dbStateBusy); !got.Equal(lastOK) {
				t.Errorf("last ok moved to %v while the pool was full (was %v)", got, lastOK)
			}
			if waited < dbHealthTimeout*9/10 || waited > dbHealthTimeout+2*time.Second {
				t.Errorf("the probe returned after %v; want it to wait its timeout (%v) for a connection and no longer", waited, dbHealthTimeout)
			}
			if !strings.Contains(logs.String(), "[db] health: busy: ") {
				t.Errorf("the full pool was not logged: %q", logs.String())
			}

			release()
			db.probeHealth(ctx)
			wantDBHealth(t, db, dbStateOK)
		})
	}
}

// A probe cut short because the server is shutting down says nothing about
// the database: it leaves the state alone and logs nothing.
func TestDBHealthProbeCanceled(t *testing.T) {
	db, _ := newSQLiteHealthDB(t)
	logs := captureLogs(t)
	db.probeHealth(context.Background())
	lastOK := wantDBHealth(t, db, dbStateOK)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db.probeHealth(ctx)
	if got := wantDBHealth(t, db, dbStateOK); !got.Equal(lastOK) {
		t.Errorf("a canceled probe moved last ok from %v to %v", lastOK, got)
	}
	if strings.Contains(logs.String(), "[db] health") {
		t.Errorf("a canceled probe logged: %s", logs.String())
	}
}

// Postgres, nothing listening: the probe fails at once (it does not wait out
// its timeout), and the reason goes to the log without the password.
func TestDBHealthPostgresRefused(t *testing.T) {
	db := newPostgresClientDB(t, "postgres://probe:hunter2@"+closedLocalAddr(t)+"/corescope?sslmode=disable")
	logs := captureLogs(t)

	start := time.Now()
	db.probeHealth(context.Background())
	if took := time.Since(start); took > dbHealthTimeout/2 && !slowRefusal {
		t.Errorf("a refused connection took the probe %v", took)
	}
	if lastOK := wantDBHealth(t, db, dbStateUnreachable); !lastOK.IsZero() {
		t.Errorf("last ok = %v for a database that never answered", lastOK)
	}
	if got := logs.String(); !strings.Contains(got, "[db] health: unreachable: ") || strings.Contains(got, "hunter2") {
		t.Errorf("log = %q; want the reason, without the password", got)
	}
}

// Postgres that accepts the connection and never answers (a black hole): the
// probe gives up at its timeout, with the production value.
func TestDBHealthPostgresNeverAnswers(t *testing.T) {
	proxy := dbxtest.NewProxy(t, "127.0.0.1:1") // never dialled: the proxy stays stalled
	proxy.Stall()
	db := newPostgresClientDB(t, "postgres://probe@"+proxy.Addr+"/corescope?sslmode=disable")

	start := time.Now()
	returnsWithin(t, dbHealthTimeout+3*time.Second, "the probe of a server that never answers", func() {
		db.probeHealth(context.Background())
	})
	if took := time.Since(start); took < dbHealthTimeout*9/10 {
		t.Errorf("the probe gave up after %v, before its timeout (%v)", took, dbHealthTimeout)
	}
	wantDBHealth(t, db, dbStateUnreachable)
}

// One session that died (terminated by an administrator, dropped by a
// firewall) is not an outage: the probe asks again on another connection.
//
// pgx pings a pooled connection before handing it out only when it last
// handed it out more than a second ago. A session killed inside that second
// is found by the probe's own statement, which fails: the case the probe's
// second attempt exists for. So an attempt counts here only when the session
// was killed and probed again within that second of its last use; otherwise
// the ping would have dealt with it and the test would prove nothing.
func TestDBHealthKilledSessionIsNotAnOutage(t *testing.T) {
	admin := dbxtest.OpenPostgres(t)
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	app := "cs_health_" + hex.EncodeToString(b[:])
	u, err := url.Parse(os.Getenv("CORESCOPE_TEST_PG_DSN"))
	if err != nil {
		t.Fatal("unparseable test DSN")
	}
	q := u.Query()
	q.Set("application_name", app)
	u.RawQuery = q.Encode()
	db := newPostgresClientDB(t, u.String())
	logs := captureLogs(t)
	ctx := context.Background()

	sessions := func() (n int) {
		t.Helper()
		if err := admin.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE application_name = ?`, app).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const (
		pingAfter = 900 * time.Millisecond // pgx's second, less a margin
		attempts  = 10
	)
	counted := 0
	for attempt := 1; attempt <= attempts && counted < 2; attempt++ {
		db.probeHealth(ctx) // the pool now holds one live connection
		wantDBHealth(t, db, dbStateOK)
		if n := sessions(); n != 1 {
			t.Fatalf("attempt %d: %d sessions for the handle, want 1", attempt, n)
		}
		taken := time.Now()
		db.probeHealth(ctx) // takes that connection: pgx notes when
		wantDBHealth(t, db, dbStateOK)
		if _, err := admin.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = ?`, app); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, "the terminated session to end", func() bool { return sessions() == 0 })

		db.probeHealth(ctx)
		if time.Since(taken) < pingAfter {
			counted++
		}
		wantDBHealth(t, db, dbStateOK)
	}
	if counted == 0 {
		t.Fatalf("in %d attempts no session was killed and probed again within %v of its last use: the probe's second attempt was never put to the test", attempts, pingAfter)
	}
	if strings.Contains(logs.String(), "[db] health") {
		t.Errorf("a killed session was logged as a failure: %s", logs.String())
	}
}

// stopHealthProbe cancels a probe loop and waits for it to end.
func stopHealthProbe(t *testing.T, cancel context.CancelFunc, done <-chan struct{}) {
	t.Helper()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the probe loop did not stop with its context")
	}
}

// runHealthProbe has probed when it returns, so the server has a state before
// it serves. The interval is an hour here: no tick can add a probe.
func TestRunHealthProbeProbesBeforeItReturns(t *testing.T) {
	db, _ := newSQLiteHealthDB(t)
	setDBHealthTiming(t, time.Hour, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := db.runHealthProbe(ctx)
	if n := healthProbes(db); n != 1 {
		t.Errorf("probes when runHealthProbe returned = %d, want 1", n)
	}
	wantDBHealth(t, db, dbStateOK)
	stopHealthProbe(t, cancel, done)
}

// After the first probe it probes again every interval, until its context is
// done.
func TestRunHealthProbeKeepsProbingUntilStopped(t *testing.T) {
	db, _ := newSQLiteHealthDB(t)
	setDBHealthTiming(t, 20*time.Millisecond, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := db.runHealthProbe(ctx)
	waitUntil(t, "three probes after the first", func() bool { return healthProbes(db) >= 4 })
	stopHealthProbe(t, cancel, done)

	// The loop has ended, so nothing probes any more.
	n := healthProbes(db)
	time.Sleep(10 * dbHealthInterval)
	if got := healthProbes(db); got != n {
		t.Errorf("probes after the stop: %d more", got-n)
	}
}

// What the database fields cost a request: one lock and one clock read.
func BenchmarkDBHealthState(b *testing.B) {
	db := &DB{}
	db.health.record(dbStateOK, nil, time.Now())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		db.healthState()
	}
}
