package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/meshcore-analyzer/packetpath"
)

// neighbourOf returns the edge of pk whose prefix is prefix, nil without one.
func neighbourOf(g *NeighborGraph, pk, prefix string) *NeighborEdge {
	for _, e := range g.Neighbors(pk) {
		if e.Prefix == prefix {
			return e
		}
	}
	return nil
}

// A hop names a neighbour under the rule of certainHopNode: a recently retired
// namesake makes it ambiguous, an observer that does not repeat is no
// candidate.
func TestNeighborGraphNamesCertainNodesOnly(t *testing.T) {
	const origin, obs = "aaaa1111", "0bb50001"
	nodes := []nodeInfo{
		{Role: "companion", PublicKey: origin}, {Role: "companion", PublicKey: obs},
		{Role: "repeater", PublicKey: "b1b10001"},
		{Role: "repeater", PublicKey: "c2c20001"},
		{Role: "repeater", PublicKey: "d3d30001"}, {Role: "repeater", PublicKey: "d3d30002"},
	}
	var txs []*StoreTx
	for i, hop := range []string{"b1b1", "c2c2", "d3d3"} {
		txs = append(txs, ngMakeTx(i+1, PayloadADVERT, ngFromNodeJSON(origin), []*StoreObs{
			ngMakeObs(obs, `["`+hop+`","`+hop+`"]`, nowStr, nil)}))
	}
	store := ngTestStore(nodes, txs)
	store.nodePM.retired = map[string]struct{}{"c2c2": {}}
	store.nodePM.markNonRelay([]string{"d3d30002"})
	g := BuildFromStore(store)

	for _, known := range []string{origin, obs} {
		if e := neighbourOf(g, known, "b1b1"); e == nil || e.Ambiguous {
			t.Errorf("%s, unique prefix: %+v, want a named neighbour", known, e)
		}
		if e := neighbourOf(g, known, "c2c2"); e == nil || !e.Ambiguous || len(e.Candidates) != 1 {
			t.Errorf("%s, retired namesake: %+v, want ambiguous with the known candidate", known, e)
		}
		if e := neighbourOf(g, known, "d3d3"); e == nil || e.Ambiguous {
			t.Errorf("%s, listener namesake: %+v, want the repeater", known, e)
		}
	}
}

// A neighbour over packetpath.FarLinkKm away needs a 3-byte hash or a direct
// reception.
func TestNeighborGraphFarEdgeNeedsProof(t *testing.T) {
	const origin, obs = "aaaa1111", "0bb50001"
	nodes := []nodeInfo{
		{Role: "companion", PublicKey: origin, Lat: 50, Lon: 4, HasGPS: true},
		{Role: "companion", PublicKey: obs},
		{Role: "repeater", PublicKey: "b1b1b100", Lat: 51.5, Lon: 4, HasGPS: true}, // 167 km
		{Role: "repeater", PublicKey: "c2c2c200", Lat: 50.5, Lon: 4, HasGPS: true}, // 56 km
	}
	build := func(hops ...string) *NeighborGraph {
		var txs []*StoreTx
		for i, hop := range hops {
			txs = append(txs, ngMakeTx(i+1, PayloadADVERT, ngFromNodeJSON(origin), []*StoreObs{
				ngMakeObs(obs, `["`+hop+`"]`, nowStr, nil)}))
		}
		return BuildFromStore(ngTestStore(nodes, txs))
	}
	has := func(g *NeighborGraph, pk string) bool {
		for _, e := range g.Neighbors(origin) {
			if e.NodeA == pk || e.NodeB == pk {
				return true
			}
		}
		return false
	}

	g := build("b1b1", "c2c2")
	if has(g, "b1b1b100") || g.UnprovenFarEdges != 1 {
		t.Errorf("a 2-byte hash proved a link of 167 km (left out: %d)", g.UnprovenFarEdges)
	}
	if !has(g, "c2c2c200") {
		t.Error("a link of 56 km was left out")
	}
	if len(g.Neighbors("b1b1b100")) != 1 {
		t.Errorf("far node keeps %d edges, want the one to the observer without a position", len(g.Neighbors("b1b1b100")))
	}
	if g := build("b1b1", "b1b1b1"); !has(g, "b1b1b100") || g.UnprovenFarEdges != 0 {
		t.Error("a 3-byte hash did not prove the far link")
	}

	direct := ngMakeTx(1, PayloadADVERT, ngFromNodeJSON(origin), []*StoreObs{ngMakeObs("b1b1b100", `[]`, nowStr, nil)})
	if g := BuildFromStore(ngTestStore(nodes, []*StoreTx{direct})); !has(g, "b1b1b100") {
		t.Error("a direct reception did not prove the far link")
	}
}

// Reach names a hop under the rule of certainHopNode too.
func TestReachTokensCertainOnly(t *testing.T) {
	const pk = "01fa326b0000"
	pm := buildPrefixMap([]nodeInfo{{PublicKey: pk, Role: "repeater"}})
	pm.retired = map[string]struct{}{"01fa": {}}
	pm.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 2}
	if got := reliableTokens(pk, pm); len(got) != 1 || !got["01FA32"] {
		t.Errorf("tokens = %v, want 01FA32 only: 01 is too short, 01FA has a retired namesake", got)
	}
	if got := uniqueResolve(pm, "01FA"); got != "" {
		t.Errorf("01FA resolved to %s", got)
	}
}

func TestReachLeavesOutUnprovenFarLinks(t *testing.T) {
	for _, tc := range []struct {
		path string
		far  bool
	}{{`["AABB","01FA","CCDD"]`, false}, {`["AABB00","01FA00","CCDD00"]`, true}} {
		resetReachState(t)
		db, n := newReachIntegrationDB(t, tc.path)
		defer db.conn.Close()
		if _, err := db.conn.Exec(`UPDATE nodes SET lat = 53 WHERE name = 'A'`); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{}
		srv := &Server{store: newTestStoreWithDB(t, db, cfg), db: db, cfg: cfg, perfStats: NewPerfStats()}
		rr := serveReach(srv, "/api/nodes/"+n+"/reach?days=30")
		var resp NodeReachResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("status %d, %v", rr.Code, err)
		}
		names := map[string]bool{}
		for _, l := range resp.Links {
			names[l.Name] = true
		}
		wantLeft := 1
		if tc.far {
			wantLeft = 0
		}
		if names["A"] != tc.far || !names["B"] || resp.FarLinksLeftOut != wantLeft {
			t.Errorf("path %s: links %v, left out %d, want A (234 km) listed = %v", tc.path, names, resp.FarLinksLeftOut, tc.far)
		}
	}
}

// A node is not in the path of its own flood.
func TestReachIgnoresNamesakeInOwnFlood(t *testing.T) {
	rows := []pathRow{{routeType: RouteFlood, payloadType: PayloadADVERT, fromPubkey: "me", observerPK: "obs", path: []string{"AABB", "01FA"}}}
	d := attributeDirections(rows, map[string]bool{"01FA": true}, "me", func(string) string { return "other" })
	if d.relay != 0 || len(d.we) != 0 || len(d.they) != 0 {
		t.Errorf("own flood counted as relayed: %+v", d)
	}
}
