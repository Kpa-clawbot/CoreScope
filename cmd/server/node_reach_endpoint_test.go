package main

import (
	"database/sql"
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	_ "github.com/mattn/go-sqlite3"
	"github.com/meshcore-analyzer/dbschema"
)

func serveReach(srv *Server, path string) *httptest.ResponseRecorder {
	router := mux.NewRouter()
	router.HandleFunc("/api/nodes/{pubkey}/reach", srv.handleNodeReach).Methods("GET")
	req := httptest.NewRequest("GET", path, nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

// pk64 pads a short hex stem to a full 64-char lowercase pubkey.
func pk64(stem string) string { return stem + strings.Repeat("0", 64-len(stem)) }

// resetReachState clears the per-server reach caches so test order cannot
// leak observable state between handler tests (and restores after the test).
// Now operates on *Server (was package globals — Independent r2 #2); accepts
// a variadic *Server so existing call sites that didn't pass one still
// compile but the reset is a no-op (used by tests that build the Server
// fresh and don't need state cleared).
func resetReachState(t *testing.T, servers ...*Server) {
	t.Helper()
	clear := func() {
		for _, s := range servers {
			if s == nil {
				continue
			}
			s.reach.cacheMu.Lock()
			s.reach.cache = map[string]reachCacheEntry{}
			s.reach.cacheMu.Unlock()
			s.reach.degreeMu.Lock()
			s.reach.degreeSnap = nil
			s.reach.degreeMu.Unlock()
		}
	}
	clear()
	t.Cleanup(clear)
}

// newReachIntegrationDB builds a complete observer_idx-schema DB with a target
// node N, two neighbours A/B, and one observation on obsPath so the HTTP handler
// exercises real directional attribution. Pass a path that omits N's token to
// build the zero-reach case (identifiable node, no matching observations).
func newReachIntegrationDB(t *testing.T, obsPath string) (*DB, string) {
	t.Helper()
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	n := pk64("01fa") // target — unique 2-byte token "01fa"
	a := pk64("aabb") // predecessor → we hear A
	b := pk64("ccdd") // successor → B hears us
	now := time.Now().Unix()
	stmts := []string{
		`CREATE TABLE nodes (public_key TEXT, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT, first_seen TEXT, advert_count INTEGER)`,
		`CREATE TABLE transmissions (id INTEGER PRIMARY KEY, from_pubkey TEXT, payload_type INTEGER, route_type INTEGER DEFAULT 1)`,
		`CREATE TABLE observers (idx INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, inactive INTEGER)`,
		`CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, observer_idx INTEGER, direction TEXT, snr REAL, rssi REAL, path_json TEXT, timestamp INTEGER)`,
		`CREATE TABLE neighbor_edges (node_a TEXT, node_b TEXT, count INTEGER)`,
	}
	for _, s := range stmts {
		if _, err := conn.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	ins := []struct {
		q    string
		args []interface{}
	}{
		{`INSERT INTO nodes VALUES (?, 'N', 'repeater', 50.9, 5.4, ?, '2026-06-01T00:00:00Z', 3)`, []interface{}{n, "2026-06-07T00:00:00Z"}},
		{`INSERT INTO nodes VALUES (?, 'A', 'repeater', 51.0, 5.5, ?, '2026-06-01T00:00:00Z', 1)`, []interface{}{a, "2026-06-07T00:00:00Z"}},
		{`INSERT INTO nodes VALUES (?, 'B', 'repeater', 51.1, 5.6, ?, '2026-06-01T00:00:00Z', 1)`, []interface{}{b, "2026-06-07T00:00:00Z"}},
		{`INSERT INTO observers (id) VALUES ('OBS1')`, nil},
		{`INSERT INTO transmissions (id, from_pubkey, payload_type) VALUES (1, '', 5)`, nil},
		{`INSERT INTO observations (id, transmission_id, observer_idx, snr, path_json, timestamp) VALUES (1,1,1,-7.0,?,?)`, []interface{}{obsPath, now}},
	}
	for _, in := range ins {
		if _, err := conn.Exec(in.q, in.args...); err != nil {
			t.Fatal(err)
		}
	}
	return &DB{conn: conn, isV3: true}, n
}

func indexReachObservations(t *testing.T, db *DB) {
	t.Helper()
	if err := dbschema.EnsureObservationHopsSchema(db.conn, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := dbschema.IndexObservationHops(db.conn, 0, math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	mustExecDB(t, db, `UPDATE observation_hops_coverage SET since = 0`)
}

func TestNodeReach_WindowTruncation(t *testing.T) {
	defer func(orig int) { reachScanRowLimit = orig }(reachScanRowLimit)
	reachScanRowLimit = 1
	db, n := newReachIntegrationDB(t, `["01FA"]`)
	defer db.conn.Close()
	// One matching reception in a day, two in a week. Either reception
	// contributes the same evidence, regardless of scan order.
	mustExecDB(t, db, `INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp) VALUES
		(1,1,'tx','["01FA"]',unixepoch()),
		(1,1,'rx','["01FA"]',unixepoch()-2*86400)`)
	for _, mode := range []string{"path_json", "hop_index"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "hop_index" {
				indexReachObservations(t, db)
			}
			cfg := &Config{}
			srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}
			for _, days := range []int{1, 7} {
				rr := serveReach(srv, "/api/nodes/"+n+"/reach?days="+strconv.Itoa(days))
				var resp struct {
					NodeReachResponse
					Window struct {
						Truncated *bool `json:"truncated"`
					} `json:"window"`
				}
				if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &resp) != nil {
					t.Fatalf("unexpected response %d: %s", rr.Code, rr.Body)
				}
				if want := days == 7; resp.Window.Truncated == nil || *resp.Window.Truncated != want {
					t.Errorf("days=%d: want window.truncated=%t, got %s", days, want, rr.Body)
				}
				if resp.Importance.RelayObservations != 1 || len(resp.Links) != 1 || resp.Links[0].TheyHear != 1 ||
					len(resp.DirectObservers) != 1 || resp.DirectObservers[0].Count != 1 {
					t.Errorf("days=%d: want evidence from one reception, got %s", days, rr.Body)
				}
			}
		})
	}
}

func TestNodeReach_DiscardedRowCountsTowardLimit(t *testing.T) {
	defer func(orig int) { reachScanRowLimit = orig }(reachScanRowLimit)
	reachScanRowLimit = 1
	db, _ := newReachIntegrationDB(t, `[]`)
	defer db.conn.Close()
	mustExecDB(t, db, `INSERT INTO observations (id, path_json) VALUES (2, '["01FA"]')`)

	srv := &Server{db: db}
	rows, truncated, err := srv.readReachRows(t.Context(), `SELECT 'obs1', '', 1, 5, path_json, snr, rssi
		FROM observations ORDER BY id LIMIT ?`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(rows) != 0 {
		t.Errorf("truncated=%t, rows=%d, want true and 0", truncated, len(rows))
	}
}

func TestNodeReach_ExcludesTXObservations(t *testing.T) {
	db, n := newReachIntegrationDB(t, `["AABB","01FA"]`)
	defer db.conn.Close()
	// Transmission 1 was both sent by OBS1 and received by OBS2. Transmission 2
	// was only sent by OBS2. The other two current reports have legacy directions.
	mustExecDB(t, db, `UPDATE observations SET direction = 'tx' WHERE id = 1;
		INSERT INTO observers (id) VALUES ('OBS2');
		INSERT INTO transmissions (id, payload_type) VALUES (2,5),(3,5),(4,5),(5,5);
		INSERT INTO observations (id, transmission_id, observer_idx, direction, snr, path_json, timestamp) VALUES
			(2,2,2,'tx',20,'["CCDD","01FA"]',unixepoch()),
			(3,1,2,'rx',-6,'["AABB","01FA"]',unixepoch()),
			(4,3,2,NULL,-2,'["AABB","01FA"]',unixepoch()),
			(5,4,2,'',-4,'["AABB","01FA"]',unixepoch()),
			(6,5,2,'rx',12,'["CCDD","01FA"]',unixepoch()-2*86400)`)
	// Both TX rows precede the three eligible observations. They must not use
	// up slots in the SQL result before directional attribution.
	defer func(orig int) { reachScanRowLimit = orig }(reachScanRowLimit)
	reachScanRowLimit = 4

	for _, mode := range []string{"path_json", "hop_index"} {
		t.Run(mode, func(t *testing.T) {
			cfg := &Config{}
			srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}
			if mode == "hop_index" {
				indexReachObservations(t, db)
				// A broken indexed query would otherwise fall back to path_json.
				rows, _, err := srv.scanReachRowsIndexed(t.Context(), map[string]bool{"01FA": true}, time.Now().Add(-24*time.Hour).Unix())
				if err != nil || len(rows) != 3 {
					t.Errorf("indexed scan returned %d rows, err=%v; want 3 eligible rows", len(rows), err)
				}
			}
			rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=1")
			if rr.Code != http.StatusOK {
				t.Fatalf("status=%d, body=%s", rr.Code, rr.Body)
			}
			var resp NodeReachResponse
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Importance.RelayObservations != 3 {
				t.Errorf("relay observations=%d, want 3", resp.Importance.RelayObservations)
			}
			links := make(map[string][2]int)
			for _, link := range resp.Links {
				links[link.Pubkey] = [2]int{link.WeHear, link.TheyHear}
			}
			want := map[string][2]int{pk64("aabb"): {3, 0}, "obs2": {0, 3}}
			if !maps.Equal(links, want) {
				t.Errorf("directional links=%v, want %v", links, want)
			}
			obs := resp.DirectObservers
			if len(obs) != 1 || obs[0].Pubkey != "obs2" || obs[0].Count != 3 || obs[0].AvgSNR == nil || *obs[0].AvgSNR != -4 {
				t.Errorf("direct observers=%+v, want only OBS2 with count 3 and average SNR -4", obs)
			}
		})
	}
}

func TestClampDays(t *testing.T) {
	cases := []struct{ in, want int }{{0, 1}, {-5, 1}, {1, 1}, {7, 7}, {30, 30}, {31, 30}, {999, 30}}
	for _, c := range cases {
		if got := clampDays(c.in); got != c.want {
			t.Errorf("clampDays(%d)=%d want %d", c.in, got, c.want)
		}
	}
}

func TestNodeReach_UnknownNode(t *testing.T) {
	srv := makeTestServer(makeTestGraph()) // no store/db wired → 404
	rr := serveReach(srv, "/api/nodes/"+pk64("deadbeef")+"/reach")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404", rr.Code)
	}
}

func TestNodeReach_InvalidPubkey(t *testing.T) {
	srv := makeTestServer(makeTestGraph())
	for _, bad := range []string{"deadbeef", "xyz", pk64("01") + "zz"} {
		rr := serveReach(srv, "/api/nodes/"+bad+"/reach")
		if rr.Code != http.StatusBadRequest {
			t.Errorf("pubkey %q: status=%d want 400", bad, rr.Code)
		}
	}
}

func TestNodeReach_ValidPubkeyNotInNodes(t *testing.T) {
	resetReachState(t)
	db := setupTestDBv2(t)
	cfg := &Config{}
	srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}
	// Syntactically valid pubkey that was never inserted → real 404 path.
	rr := serveReach(srv, "/api/nodes/"+pk64("beef")+"/reach")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404 (body=%s)", rr.Code, rr.Body.String())
	}
}

func TestNodeReach_BlacklistedReturns404(t *testing.T) {
	pk := pk64("01fa")
	cfg := &Config{NodeBlacklist: []string{pk}}
	srv := &Server{cfg: cfg}
	rr := serveReach(srv, "/api/nodes/"+pk+"/reach")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("blacklisted pubkey: status=%d want 404", rr.Code)
	}
}

func TestNodeReach_AttributionAndCacheHit(t *testing.T) {
	resetReachState(t)
	db, n := newReachIntegrationDB(t, `["AABB","01FA","CCDD"]`)
	defer db.conn.Close()
	cfg := &Config{}
	srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}

	rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=30")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 (body=%s)", rr.Code, rr.Body.String())
	}
	var resp NodeReachResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if resp.Importance.RelayObservations < 1 {
		t.Fatalf("expected ≥1 relay observation, got %d", resp.Importance.RelayObservations)
	}
	var weHearA, theyHearB bool
	for _, l := range resp.Links {
		if l.Name == "A" && l.WeHear >= 1 {
			weHearA = true
		}
		if l.Name == "B" && l.TheyHear >= 1 {
			theyHearB = true
		}
	}
	if !weHearA {
		t.Errorf("expected we_hear≥1 for neighbour A, links=%+v", resp.Links)
	}
	if !theyHearB {
		t.Errorf("expected they_hear≥1 for neighbour B, links=%+v", resp.Links)
	}

	// Cache hit: the key (now generation-suffixed, #1629) must be populated
	// and a second request must 200.
	wantKey := n + "|30|g" + strconv.FormatUint(srv.cfg.BlacklistGeneration(), 10) + "|v" + srv.nodeVisibilityGen()
	if _, ok := srv.reachCacheGet(wantKey); !ok {
		t.Fatalf("expected reach response to be cached under %q", wantKey)
	}
	rr2 := serveReach(srv, "/api/nodes/"+n+"/reach?days=30")
	if rr2.Code != http.StatusOK || rr2.Body.String() != rr.Body.String() {
		t.Fatalf("cache-hit response differs: code=%d", rr2.Code)
	}
}

func TestNodeReach_OnlyListsVisibleLinksAndObservers(t *testing.T) {
	db, target := newReachIntegrationDB(t, `["AABB","01FA"]`)
	defer db.conn.Close()
	a, b := pk64("aabb"), pk64("ccdd")
	// Each neighbour sends to the target and hears its final hop.
	mustExecDB(t, db, `ALTER TABLE observers ADD COLUMN name TEXT;
		UPDATE observers SET id = '`+a+`', name = 'A' WHERE idx = 1;
		INSERT INTO observers(id, name) VALUES ('`+b+`', 'B');
		INSERT INTO observations(transmission_id, observer_idx, direction, path_json, timestamp)
			VALUES(1, 2, 'rx', '["CCDD","01FA"]', unixepoch())`)
	for _, tc := range []struct {
		name string
		cfg  *Config
		want int
	}{
		{"visible", &Config{}, 2},
		{"node blacklist", &Config{NodeBlacklist: []string{a}}, 1},
		{"hidden name", &Config{HiddenNamePrefixes: []string{"A"}}, 1},
		{"observer blacklist", &Config{ObserverBlacklist: []string{a}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{store: newTestStoreWithDB(t, db, tc.cfg), db: db, cfg: tc.cfg, perfStats: NewPerfStats()}
			rr := serveReach(srv, "/api/nodes/"+target+"/reach?days=1")
			var resp NodeReachResponse
			if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &resp) != nil {
				t.Fatalf("unexpected response %d: %s", rr.Code, rr.Body)
			}
			if len(resp.Links) != tc.want || resp.Importance.BidirectionalLinks != tc.want ||
				len(resp.DirectObservers) != tc.want || resp.Importance.DirectObservers != tc.want {
				t.Fatalf("links=%d, two-way=%d, observers=%d, direct count=%d; want %d each",
					len(resp.Links), resp.Importance.BidirectionalLinks, len(resp.DirectObservers), resp.Importance.DirectObservers, tc.want)
			}
			if resp.Importance.RelayObservations != 2 {
				t.Errorf("relay observations=%d; want both valid receptions", resp.Importance.RelayObservations)
			}
			if tc.want == 1 && (resp.Links[0].Pubkey != b || resp.DirectObservers[0].Pubkey != b) {
				t.Error("expected the visible neighbour in both lists")
			}
		})
	}
}

// Zero-reach happy path: a node that IS identifiable (has reliable tokens) but
// whose observations contain none of its tokens must return 200 with empty
// arrays — NOT 404. A wrong implementation that 404s here passes every other
// test. (docs/api-spec.md contract.)
func TestNodeReach_ZeroReach(t *testing.T) {
	resetReachState(t)
	db, n := newReachIntegrationDB(t, `["AABB","CCDD"]`) // path omits N's "01FA" token
	defer db.conn.Close()
	cfg := &Config{}
	srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}

	rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=30")
	if rr.Code != http.StatusOK {
		t.Fatalf("zero-reach must be 200 not 404, got %d (body=%s)", rr.Code, rr.Body.String())
	}
	var resp NodeReachResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if len(resp.ReliableTokens) == 0 {
		t.Fatalf("node should still be identifiable (reliable tokens present)")
	}
	if len(resp.Links) != 0 || len(resp.DirectObservers) != 0 || resp.Importance.RelayObservations != 0 {
		t.Fatalf("expected empty reach, got links=%d obs=%d relay=%d",
			len(resp.Links), len(resp.DirectObservers), resp.Importance.RelayObservations)
	}
}

func TestNodeReach_ShapeAndClamp(t *testing.T) {
	resetReachState(t)
	db := setupTestDBv2(t)
	const pk = "01fa326b475800a31105abcb9e4cac000b3e5d9e2b5ba0739981ce8d5f3a6754"
	mustExecDB(t, db, `INSERT INTO nodes (public_key, name, role, lat, lon, last_seen, first_seen, advert_count)
		VALUES ('`+pk+`', 'BE-Test', 'repeater', 50.9, 5.4, '2026-06-07T00:00:00Z', '2026-06-01T00:00:00Z', 3)`)
	// scanReachRows joins observations on observer_idx; the v2 schema's
	// observations table lacks that column. Previously the scan error was
	// swallowed (issue #1631) and the test still saw empty arrays. With the
	// fix that returns 500, we rebuild observations to the observer_idx
	// shape (empty — no rows needed for shape/clamp assertions).
	mustExecDB(t, db, `DROP TABLE observations`)
	// PREFLIGHT: async=true reason="test-only in-memory schema rebuild; not a production migration"
	mustExecDB(t, db, `CREATE TABLE observations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		transmission_id INTEGER,
		observer_idx INTEGER,
		direction TEXT,
		snr REAL,
		rssi REAL,
		path_json TEXT,
		timestamp INTEGER
	)`)

	cfg := &Config{}
	srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}

	rr := serveReach(srv, "/api/nodes/"+pk+"/reach?days=999")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 (body=%s)", rr.Code, rr.Body.String())
	}
	var resp NodeReachResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	if resp.Window.Days != 30 {
		t.Fatalf("days not clamped to 30: %d", resp.Window.Days)
	}
	if resp.Links == nil || resp.DirectObservers == nil || resp.ReliableTokens == nil {
		t.Fatalf("array fields must be non-nil (never null)")
	}
	if !contains(resp.ReliableTokens, "01FA") {
		t.Fatalf("expected 01FA reliable token, got %v", resp.ReliableTokens)
	}
	if resp.Node.FirstSeen != "2026-06-01T00:00:00Z" {
		t.Fatalf("first_seen not sourced from nodes table: %q", resp.Node.FirstSeen)
	}
}

// Issue #1631: a DB failure inside scanReachRows must surface as 500, not
// as a misleading "no reach" 200 or 404. We warm the integration DB, drop
// the observations table so the next reach scan query fails inside
// QueryContext, then assert the handler returns 500 (not 200 with empty
// arrays, which is the buggy current behavior — scanReachRows swallows the
// error and returns nil).
func TestNodeReach_ScanDBErrorReturns500(t *testing.T) {
	resetReachState(t)
	db, n := newReachIntegrationDB(t, `["AABB","01FA","CCDD"]`)
	defer db.conn.Close()
	cfg := &Config{}
	srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}

	// Warm the store's node cache (so buildNodeInfoMap on the failing call
	// still finds the target node). One healthy call also primes the
	// reach response cache — clear it below so the next call recomputes.
	if rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=30"); rr.Code != http.StatusOK {
		t.Fatalf("warm-up call: status=%d want 200 (body=%s)", rr.Code, rr.Body.String())
	}
	srv.reach.cacheMu.Lock()
	srv.reach.cache = map[string]reachCacheEntry{}
	srv.reach.cacheMu.Unlock()

	// Break the table that scanReachRows reads from. nodes / observers /
	// neighbor_edges remain intact so the failure is isolated to the
	// scanReachRows QueryContext path.
	if _, err := db.conn.Exec("DROP TABLE observations"); err != nil {
		t.Fatalf("drop observations: %v", err)
	}

	rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=30")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on DB error inside scanReachRows, got %d (body=%s)", rr.Code, rr.Body.String())
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
