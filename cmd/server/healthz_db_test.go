package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbx/dbxtest"
)

// healthzReady makes /api/healthz answer as a loaded server for one test,
// with no ingestor stats file.
func healthzReady(t *testing.T) {
	t.Helper()
	previous := readiness.Load()
	readiness.Store(1)
	t.Cleanup(func() { readiness.Store(previous) })
	t.Setenv("CORESCOPE_INGESTOR_STATS", filepath.Join(t.TempDir(), "absent.json"))
	resetSourceLivenessCache()
	t.Cleanup(resetSourceLivenessCache)
}

type healthzDBBody struct {
	Ready        bool                              `json:"ready"`
	DB           string                            `json:"db"`
	DBLastOkUnix *int64                            `json:"dbLastOkUnix"`
	Liveness     map[string]SourceLivenessSnapshot `json:"ingest_liveness"`
}

// getHealthz serves /api/healthz from srv. Whatever the database does, the
// answer must be 200 with both database fields.
func getHealthz(t *testing.T, srv *Server) (healthzDBBody, string) {
	t.Helper()
	w := httptest.NewRecorder()
	srv.handleHealthz(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
	raw := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("/api/healthz: status %d, content type %q, body %s; want 200 application/json", w.Code, w.Header().Get("Content-Type"), raw)
	}
	var body healthzDBBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("/api/healthz: %v: %s", err, raw)
	}
	if !body.Ready || body.DBLastOkUnix == nil {
		t.Fatalf("/api/healthz: ready and dbLastOkUnix are always sent: %s", raw)
	}
	return body, raw
}

// The body is what it was before the database fields, with db and
// dbLastOkUnix in front (keys in order, as the map it replaced encoded them);
// the loading answer is untouched.
func TestHealthzBody(t *testing.T) {
	healthzReady(t)
	get := func(srv *Server) (int, string) {
		w := httptest.NewRecorder()
		srv.handleHealthz(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
		return w.Code, w.Body.String()
	}
	const rest = `"from_pubkey_backfill":{"done":true,"processed":0,"total":0},"loadedObs":0,"loadedTx":0,"ready":true}` + "\n"

	readiness.Store(0)
	if code, body := get(&Server{}); code != http.StatusServiceUnavailable || body != `{"ready":false,"reason":"loading"}`+"\n" {
		t.Errorf("loading: %d %s", code, body)
	}
	readiness.Store(1)

	// No probe has run: the database is not known to be reachable.
	if code, body := get(&Server{}); code != http.StatusOK || body != `{"db":"unreachable","dbLastOkUnix":0,`+rest {
		t.Errorf("no database handle: %d %s", code, body)
	}

	db := &DB{}
	srv := &Server{db: db}
	now := time.Now()
	db.health.record(dbStateOK, nil, now)
	if code, body := get(srv); code != http.StatusOK || body != fmt.Sprintf(`{"db":"ok","dbLastOkUnix":%d,`, now.Unix())+rest {
		t.Errorf("ok: %d %s", code, body)
	}
	for _, state := range []string{dbStateBusy, dbStateUnreachable} {
		db.health.record(state, errors.New("dial tcp 192.0.2.7:5432: connect: connection refused"), now.Add(time.Second))
		if code, body := get(srv); code != http.StatusOK || body != fmt.Sprintf(`{"db":%q,"dbLastOkUnix":%d,`, state, now.Unix())+rest {
			t.Errorf("%s: %d %s", state, code, body)
		}
	}
}

// A request never asks the database: it reads the last probe's result. With
// every pool connection in use, 800 concurrent requests are all answered with
// that result, and no probe runs for them.
func TestHealthzNeverAsksTheDatabase(t *testing.T) {
	healthzReady(t)
	db, _ := newSQLiteHealthDB(t)
	db.probeHealth(context.Background())
	srv := &Server{db: db}
	holdPool(t, db)

	const clients, each = 16, 50
	failures := make(chan string, clients)
	var wg sync.WaitGroup
	for c := 0; c < clients; c++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				w := httptest.NewRecorder()
				srv.handleHealthz(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
				if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"db":"ok"`) {
					failures <- fmt.Sprintf("%d %s", w.Code, w.Body.String())
					return
				}
			}
		}()
	}
	wg.Wait()
	close(failures)
	for f := range failures {
		t.Errorf("request: %s", f)
	}
	if n := healthProbes(db); n != 1 {
		t.Errorf("probes = %d after %d requests; want only the one that ran before them", n, clients*each)
	}
}

// The field means the same on both backends.
func TestHealthzDBStateOnBothBackends(t *testing.T) {
	healthzReady(t)
	for _, b := range healthBackends {
		t.Run(b.name, func(t *testing.T) {
			db := b.open(t)
			srv := &Server{db: db}
			if body, raw := getHealthz(t, srv); body.DB != dbStateUnreachable || *body.DBLastOkUnix != 0 {
				t.Errorf("before a probe: %s", raw)
			}
			start := time.Now().Unix()
			db.probeHealth(context.Background())
			if body, raw := getHealthz(t, srv); body.DB != dbStateOK || *body.DBLastOkUnix < start {
				t.Errorf("after a probe: %s", raw)
			}
		})
	}
}

// Why the database is unreachable goes to the server log. The response is
// public and carries fixed strings only: no host, port, role or driver text.
func TestHealthzNeverSaysWhyTheDatabaseIsUnreachable(t *testing.T) {
	healthzReady(t)
	addr := closedLocalAddr(t)
	db := newPostgresClientDB(t, "postgres://leakuser:leakpass@"+addr+"/leakdb?sslmode=disable")
	logs := captureLogs(t)
	db.probeHealth(context.Background())

	_, raw := getHealthz(t, &Server{db: db})
	const want = `{"db":"unreachable","dbLastOkUnix":0,"from_pubkey_backfill":{"done":true,"processed":0,"total":0},"loadedObs":0,"loadedTx":0,"ready":true}` + "\n"
	if raw != want {
		t.Errorf("body = %s\nwant   %s", raw, want)
	}
	logged := logs.String()
	if _, port, _ := net.SplitHostPort(addr); !strings.Contains(logged, "[db] health: unreachable: ") || !strings.Contains(logged, port) {
		t.Errorf("the log does not say why (port %s): %q", port, logged)
	}
	if strings.Contains(logged, "leakpass") {
		t.Errorf("the log carries the password: %q", logged)
	}
}

// A database that stops answering while every pool connection is in use
// leaves the probe no connection to ask on. Queries without a deadline (most
// of the server's) hang on it, and so do the dials of new connections, which
// the pool counts as in use. The probe cannot tell that from a pool that is
// merely busy, so for as long as the connections hang it reports busy (or
// unreachable, when the outage was known before the pool filled up), never
// ok. The endpoint still answers 200 at once, without the liveness row.
func TestHealthzStallWithFullPoolIsNeverOK(t *testing.T) {
	healthzReady(t)
	proxy := dbxtest.NewProxy(t, "127.0.0.1:1") // never dialled: the proxy stays stalled
	proxy.Stall()
	db := newPostgresClientDB(t, "postgres://probe@"+proxy.Addr+"/corescope?sslmode=disable")
	db.conn.SetMaxOpenConns(2)
	setDBHealthTiming(t, time.Hour, 300*time.Millisecond)
	answered := time.Now()
	db.health.record(dbStateOK, nil, answered) // the database answered a moment ago

	// Two requests without a deadline: each dials a connection, and hangs.
	var hung sync.WaitGroup
	for i := 0; i < 2; i++ {
		hung.Add(1)
		go func() {
			defer hung.Done()
			var n int
			_ = db.conn.QueryRow(`SELECT 1`).Scan(&n)
		}()
	}
	t.Cleanup(func() { proxy.Cut(); hung.Wait() })
	waitUntil(t, "both connections to hang", func() bool { return db.conn.Stats().InUse == 2 })

	for probe := 1; probe <= 2; probe++ {
		db.probeHealth(context.Background())
		start := time.Now()
		body, raw := getHealthz(t, &Server{db: db})
		if took := time.Since(start); took > pgIngestorStatsTimeout/2 {
			t.Errorf("probe %d: /api/healthz took %v", probe, took)
		}
		if body.DB != dbStateBusy && body.DB != dbStateUnreachable {
			t.Fatalf("probe %d: db = %q while the database answers nothing; want %q or %q: %s", probe, body.DB, dbStateBusy, dbStateUnreachable, raw)
		}
		if *body.DBLastOkUnix != answered.Unix() || body.Liveness != nil {
			t.Errorf("probe %d: %s; want dbLastOkUnix %d and no ingest_liveness", probe, raw, answered.Unix())
		}
	}
}

// openProxiedPostgresDB opens the server's Postgres handle as production does
// (OpenPostgresDB, a read-only role) with every connection going through a
// proxy that can be cut or stalled. seed is a direct connection that owns the
// schema. Skips without $CORESCOPE_TEST_PG_DSN.
func openProxiedPostgresDB(t *testing.T) (db *DB, proxy *dbxtest.Proxy, seed *sql.DB) {
	t.Helper()
	seed = pgSchemaSeed(t)
	_, _, dsn := pgTestRole(t, seed, pgReadOnlyGrants...)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("unparseable test DSN")
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	proxy = dbxtest.NewProxy(t, net.JoinHostPort(u.Hostname(), port))
	u.Host = proxy.Addr
	db, err = OpenPostgresDB(u.String())
	if err != nil {
		t.Fatalf("OpenPostgresDB through the proxy: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, proxy, seed
}

// The reviewer's outage, end to end on a real Postgres: the server keeps
// answering 200 while the database is down, says so in db, and says ok again
// when it is back. Twice: Postgres stopped (connections refused), and
// Postgres that stops answering (a black hole).
func TestHealthzThroughPostgresOutage(t *testing.T) {
	db, proxy, seed := openProxiedPostgresDB(t)
	healthzReady(t)
	logs := captureLogs(t)
	srv := &Server{db: db}
	ctx := context.Background()

	now := time.Now().UTC()
	payload := fmt.Sprintf(`{"sampledAt":%q,"source_liveness":{"local":{"lastReceiptUnix":10,"lastMessageUnix":11}}}`, now.Format(time.RFC3339))
	if _, err := seed.Exec(`INSERT INTO ingestor_stats (id, updated_at, payload) VALUES (1, ?, ?)`, now.Format(time.RFC3339Nano), payload); err != nil {
		t.Fatal(err)
	}
	// up asserts a healthy answer: db ok, and the ingestor's liveness row read
	// from the same database.
	up := func(when string) int64 {
		t.Helper()
		resetSourceLivenessCache()
		body, raw := getHealthz(t, srv)
		if body.DB != dbStateOK || body.Liveness["local"].LastMessageUnix != 11 {
			t.Fatalf("%s: %s; want db ok and the liveness row", when, raw)
		}
		return *body.DBLastOkUnix
	}
	// down asserts the answer during an outage. It must not ask the database
	// for the liveness row either: through the stalled proxy that read would
	// take its own timeout (pgIngestorStatsTimeout).
	down := func(when string, lastOK int64) {
		t.Helper()
		resetSourceLivenessCache()
		start := time.Now()
		body, raw := getHealthz(t, srv)
		if took := time.Since(start); took > pgIngestorStatsTimeout/2 {
			t.Errorf("%s: /api/healthz took %v", when, took)
		}
		if body.DB != dbStateUnreachable || *body.DBLastOkUnix != lastOK || body.Liveness != nil {
			t.Errorf("%s: %s; want db unreachable, dbLastOkUnix %d and no ingest_liveness", when, raw, lastOK)
		}
		for _, leak := range []string{proxy.Addr, "cs_test_", "refused", "timeout", "dial"} {
			if strings.Contains(raw, leak) {
				t.Errorf("%s: the body contains %q: %s", when, leak, raw)
			}
		}
	}

	started := time.Now().Unix()
	db.probeHealth(ctx)
	lastOK := up("before the outage")
	if lastOK < started {
		t.Errorf("dbLastOkUnix = %d, want the probe's time (>= %d)", lastOK, started)
	}

	// Postgres stops: its port is closed and its connections are dropped.
	proxy.Cut()
	start := time.Now()
	db.probeHealth(ctx)
	if took := time.Since(start); took > dbHealthTimeout/2 && !slowRefusal {
		t.Errorf("the probe took %v to see refused connections", took)
	}
	down("Postgres stopped", lastOK)
	if got := logs.String(); !strings.Contains(got, "[db] health: unreachable: ") {
		t.Errorf("the outage was not logged: %q", got)
	}

	proxy.Restore()
	db.probeHealth(ctx)
	up("Postgres started again")
	if got := logs.String(); !strings.Contains(got, "[db] health: ok again after ") {
		t.Errorf("the recovery was not logged: %q", got)
	}

	// Postgres stops answering: connections stay open, nothing comes back.
	setDBHealthTiming(t, dbHealthInterval, time.Second)
	lastOK = up("before the black hole")
	proxy.Stall()
	start = time.Now()
	returnsWithin(t, dbHealthTimeout+3*time.Second, "the probe of a Postgres that stopped answering", func() { db.probeHealth(ctx) })
	if took := time.Since(start); took < dbHealthTimeout*9/10 {
		t.Errorf("the probe gave up after %v, before its timeout (%v)", took, dbHealthTimeout)
	}
	down("Postgres not answering", lastOK)

	// A request does not wait for a probe in flight.
	probing := make(chan struct{})
	before := healthProbes(db)
	go func() { defer close(probing); db.probeHealth(ctx) }()
	waitUntil(t, "the next probe to start", func() bool { return healthProbes(db) > before })
	down("Postgres not answering, a probe in flight", lastOK)
	if isClosedForTest(probing) {
		t.Error("the probe in flight had already finished: the request above proved nothing")
	}
	<-probing

	proxy.Restore()
	db.probeHealth(ctx)
	up("Postgres answering again")
}

// main must start the probe before it serves: a server that never probes
// reports its database unreachable for ever (TestDBHealthBeforeAnyProbe).
func TestMainRunsTheDatabaseHealthProbe(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	opened := strings.Index(src, "defer dbClose()")
	probe := strings.Index(src, "database.runHealthProbe(")
	serve := strings.Index(src, "httpServer.ListenAndServe()")
	if opened < 0 || serve < 0 {
		t.Fatal("main.go no longer has the markers this test looks for; update it")
	}
	if probe < opened || probe > serve {
		t.Errorf("main.go must call database.runHealthProbe after opening the database and before httpServer.ListenAndServe")
	}
}
