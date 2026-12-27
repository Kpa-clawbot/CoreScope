package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// The Scope Audit had no region selector, unlike every other page. With
// ?region=<IATA,...> both views count only forwarding heard by observers in
// those regions: "as heard by", the same meaning region= has on /api/nodes
// and /api/packets, not "located in".

// setupScopeRegionServer is setupScopeAuditServer with observers and the v3
// observations.observer_idx column, so a hop can be attributed to the
// observer that heard it.
func setupScopeRegionServer(t *testing.T) (*Server, *mux.Router) {
	t.Helper()
	srv, router := setupScopeAuditServer(t)
	for _, ddl := range []string{
		`CREATE TABLE observers (idx INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, name TEXT, iata TEXT)`,
		`ALTER TABLE observations ADD COLUMN observer_idx INTEGER`,
		`INSERT INTO observers (idx, id, name, iata) VALUES (1, 'obs-sfo', 'San Francisco', 'SFO'), (2, 'obs-bru', 'Brussels', 'BRU')`,
	} {
		if _, err := srv.db.conn.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.db.detectSchema(context.Background(), srv.db.conn); err != nil {
		t.Fatal(err)
	}
	if !srv.db.isV3 {
		t.Fatal("fixture must be v3 (observer_idx) or the test exercises nothing")
	}
	return srv, router
}

var heardCounter int

// seedHeard inserts one flood transmission forwarded by hop, heard by the
// observer with the given rowid.
func seedHeard(t *testing.T, srv *Server, hop string, seed scopeSeed, observerRowid int) {
	t.Helper()
	heardCounter++
	res, err := srv.db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, code1, code2, scope_name)
		VALUES ('AA', ?, ?, ?, 1, ?, '00', ?)`, fmt.Sprintf("heard%d", heardCounter),
		time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), RouteFlood, seed.code1, seed.scopeName)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	path := fmt.Sprintf(`["%s"]`, strings.ToUpper(hop))
	if observerRowid == 0 { // v2 fixture: the caller attributes observer_id itself
		_, err = srv.db.conn.Exec(`INSERT INTO observations (transmission_id, path_json, timestamp) VALUES (?, ?, ?)`, id, path, time.Now().Unix())
	} else {
		_, err = srv.db.conn.Exec(`INSERT INTO observations (transmission_id, path_json, timestamp, observer_idx) VALUES (?, ?, ?, ?)`, id, path, time.Now().Unix(), observerRowid)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A declared "be", heard carrying #be by San Francisco and #de by Brussels.
func seedRegionalForwarding(t *testing.T, srv *Server) {
	t.Helper()
	insertDeclared(t, srv, testFullPubkeyA, time.Now().UTC().Format(time.RFC3339), "be", 0)
	addRepeater(t, srv, testFullPubkeyA, "Alpha")
	addRepeater(t, srv, testFullPubkeyB, "Bravo")
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 1)
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#de"), 2)
	seedHeard(t, srv, testFullPubkeyB[:4], scopeMatched("#fr"), 2)
}

func TestScopeAudit_RegionCountsOnlyHopsHeardThere(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	seedRegionalForwarding(t, srv)

	all := findScopeAuditRow(t, getScopeAudit(t, router, "").Repeaters, testFullPubkeyA)
	if len(all.UndeclaredObserved) != 1 || all.UndeclaredObserved[0].Scope != "de" {
		t.Fatalf("without a region, #de heard in Brussels should be undeclared-observed: %+v", all.UndeclaredObserved)
	}
	sfo := getScopeAudit(t, router, "?region=SFO")
	row := findScopeAuditRow(t, sfo.Repeaters, testFullPubkeyA)
	if len(row.UndeclaredObserved) != 0 {
		t.Errorf("region=SFO must not count #de heard only in Brussels: %+v", row.UndeclaredObserved)
	}
	if len(row.NotObserved) != 0 {
		t.Errorf("region=SFO: #be was heard in San Francisco, notObserved = %v", row.NotObserved)
	}
	if sfo.Region != "SFO" {
		t.Errorf("region = %q, want the normalised codes echoed", sfo.Region)
	}
}

// An observer's TX copy of a flood is forwarding evidence. Firmware starts a
// flood with no hops (Mesh::sendFlood) and a node adds its own hash only when
// it forwards (Mesh::routeRecvPacket), and the TX is logged after the send.
// So every hop in a TX path transmitted the packet: the hops the observer
// received it through, then the observer itself.
func TestScopeAudit_ForwardingCountsObserverTX(t *testing.T) {
	srv, _ := setupScopeRegionServer(t)
	// SFO transmitted both packets. Only the #be packet was also heard in BRU.
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 1)
	seedHeard(t, srv, testFullPubkeyB[:4], scopeMatched("#de"), 1)
	mustExecDB(t, srv.db, `UPDATE observations SET direction = 'tx';
		INSERT INTO observations (transmission_id, path_json, timestamp, observer_idx, direction)
		SELECT o.transmission_id, o.path_json, o.timestamp, 2, 'rx'
		FROM observations o JOIN transmissions t ON t.id = o.transmission_id
		WHERE t.scope_name = '#be'`)
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 1) // legacy NULL direction

	since := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for _, tc := range []struct {
		regions []string
		wantBE  int
		wantDE  int
	}{
		{nil, 2, 1},
		{[]string{"SFO"}, 2, 1},
		{[]string{"BRU"}, 1, 0},
	} {
		got, evidence, err := srv.store.ScopeAuditForwardingHeardIn(since, []string{testFullPubkeyA, testFullPubkeyB}, tc.regions)
		if err != nil {
			t.Fatal(err)
		}
		a := got[testFullPubkeyA]
		if a == nil || a.scopes["be"] == nil || a.scopes["be"].Packets != int64(tc.wantBE) || evidence["be"] != tc.wantBE {
			t.Errorf("regions=%v: want %d #be packets and matching evidence, got A=%+v evidence=%v", tc.regions, tc.wantBE, a, evidence)
		}
		b := got[testFullPubkeyB]
		var gotDE int64
		if b != nil && b.scopes["de"] != nil {
			gotDE = b.scopes["de"].Packets
		}
		if gotDE != int64(tc.wantDE) || evidence["de"] != tc.wantDE {
			t.Errorf("regions=%v: want %d #de packets from the TX-only copy, got B=%+v evidence=%v", tc.regions, tc.wantDE, b, evidence)
		}
	}
}

func TestScopeTransport_RegionListsOnlyRepeatersHeardThere(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	seedRegionalForwarding(t, srv)
	got := getScopeTransport(t, router, "&region=bru")
	if got.Region != "BRU" {
		t.Errorf("region = %q, want BRU", got.Region)
	}
	a := transportRow(t, got.Repeaters, testFullPubkeyA)
	if len(a.Transported) != 1 || a.Transported[0].Scope != "de" {
		t.Errorf("A as heard in Brussels: transported = %+v, want only de", a.Transported)
	}
	transportRow(t, got.Repeaters, testFullPubkeyB)
	sfo := getScopeTransport(t, router, "&region=SFO")
	for _, r := range sfo.Repeaters {
		if r.PublicKey == testFullPubkeyB {
			t.Fatal("B was only heard in Brussels and must not be listed for region=SFO")
		}
	}
}

func TestScopeAudit_RegionAllMeansNoFilter(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	seedRegionalForwarding(t, srv)
	got := getScopeAudit(t, router, "?region=All")
	row := findScopeAuditRow(t, got.Repeaters, testFullPubkeyA)
	if len(row.UndeclaredObserved) != 1 || got.Region != "" {
		t.Fatalf("region=All must behave like no region: undeclared=%+v region=%q", row.UndeclaredObserved, got.Region)
	}
}

func TestScopeAudit_RegionsAreCachedSeparately(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	seedRegionalForwarding(t, srv)
	getScopeAudit(t, router, "?region=SFO") // fills the SFO entry first
	row := findScopeAuditRow(t, getScopeAudit(t, router, "").Repeaters, testFullPubkeyA)
	if len(row.UndeclaredObserved) != 1 {
		t.Fatalf("the unfiltered view must not be served from the SFO cache entry: %+v", row.UndeclaredObserved)
	}
	tr := getScopeTransport(t, router, "&region=SFO")
	if len(transportRow(t, tr.Repeaters, testFullPubkeyA).Transported) != 1 {
		t.Fatal("transport view for SFO should count only #be")
	}
}

func TestScopeAudit_RegionWithNoObserversMatchesNothing(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	seedRegionalForwarding(t, srv)
	got := getScopeTransport(t, router, "&region=ZZZ")
	if len(got.Repeaters) != 0 {
		t.Fatalf("a region with no observers must match no forwarding, got %d rows", len(got.Repeaters))
	}
}

// On the v2 schema an observation names its observer by observers.id in
// observer_id rather than by rowid; the filter must follow it.
func TestScopeTransport_RegionOnV2Schema(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	for _, ddl := range []string{
		`CREATE TABLE observers (idx INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, name TEXT, iata TEXT)`,
		`ALTER TABLE observations ADD COLUMN observer_id TEXT`,
		`INSERT INTO observers (id, name, iata) VALUES ('obs-sfo', 'San Francisco', 'SFO'), ('obs-bru', 'Brussels', 'BRU')`,
	} {
		if _, err := srv.db.conn.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.db.detectSchema(context.Background(), srv.db.conn); err != nil {
		t.Fatal(err)
	}
	if srv.db.isV3 {
		t.Fatal("fixture must be v2")
	}
	addRepeater(t, srv, testFullPubkeyA, "Alpha")
	addRepeater(t, srv, testFullPubkeyB, "Bravo")
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 0)
	seedHeard(t, srv, testFullPubkeyB[:4], scopeMatched("#fr"), 0)
	if _, err := srv.db.conn.Exec(`UPDATE observations SET observer_id = CASE WHEN path_json LIKE ? THEN 'obs-sfo' ELSE 'obs-bru' END`,
		`%`+strings.ToUpper(testFullPubkeyA[:4])+`%`); err != nil {
		t.Fatal(err)
	}
	got := getScopeTransport(t, router, "&region=SFO")
	if len(got.Repeaters) != 1 || got.Repeaters[0].PublicKey != testFullPubkeyA {
		t.Fatalf("v2 region=SFO should list only A, got %+v", got.Repeaters)
	}
}

// With an index on observations(observer_idx), as every real database has,
// SQLite drives "o.observer_idx IN (...)" from that index: every observation
// the region's observers ever made, then the window check per row. On a
// live-shaped database that was 13.4s for one region over 24h against 0.25s when
// the scan starts from the first_seen window as the unfiltered scan does.
func TestScopeAudit_RegionScanKeepsTheTimeIndex(t *testing.T) {
	srv, _ := setupScopeRegionServer(t)
	for _, ddl := range []string{
		`CREATE INDEX IF NOT EXISTS idx_transmissions_first_seen ON transmissions(first_seen)`,
		`CREATE INDEX IF NOT EXISTS idx_observations_transmission_id ON observations(transmission_id)`,
		`CREATE INDEX IF NOT EXISTS idx_observations_observer_idx ON observations(observer_idx)`,
	} {
		if _, err := srv.db.conn.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	clause, args, err := srv.db.observerRegionClause(srv.db.conn, []string{"SFO"})
	if err != nil || clause == "" {
		t.Fatalf("clause=%q err=%v", clause, err)
	}
	rows, err := srv.db.conn.Query("EXPLAIN QUERY PLAN "+srv.db.scopeAuditForwarderScanQuery()+clause,
		append([]interface{}{"2000-01-01T00:00:00Z"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	joined := strings.Join(plan, " | ")
	if strings.Contains(joined, "idx_observations_observer_idx") || !strings.Contains(joined, "idx_transmissions_first_seen") {
		t.Fatalf("the region scan must start from the first_seen window, not the observer index: %s", joined)
	}
}
