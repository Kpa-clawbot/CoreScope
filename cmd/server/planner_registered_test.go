package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/users"
)

func ptrF(v float64) *float64 { return &v }

func TestPlannerRegisteredFrom(t *testing.T) {
	got := plannerRegisteredFrom([]users.RepeaterInfo{
		{Pubkey: "AA01", HeightM: ptrF(12.4), Status: users.RepeaterStatusActive},
		{Pubkey: "aa02", HeightM: ptrF(150)},
		{Pubkey: "aa03", HeightM: ptrF(0)}, // 0 m: not set
		{Pubkey: "aa07", HeightM: ptrF(0.3)},
		{Pubkey: "aa04", Status: users.RepeaterStatusDecommissioned},
		{Pubkey: "aa05", Status: users.RepeaterStatusMaintenance},
		{Pubkey: "aa06"},
	})
	want := map[string]plannerRegistered{
		"aa01": {AntennaM: 12},
		"aa02": {AntennaM: plannerMaxAntennaM},
		"aa07": {AntennaM: plannerMinAntennaM},
		"aa04": {Decommissioned: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: got %+v want %+v", k, got[k], w)
		}
	}
}

// User management off: no auth service, nothing registered, plans as before.
func TestPlannerRegisteredOffWithoutUserManagement(t *testing.T) {
	if got := (serverPlannerData{s: &Server{}}).registered(); got != nil {
		t.Fatalf("registered without user management: %v", got)
	}
}

func TestSelectPlannerNodesRegistered(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	cLat, cLon := 45.25, -121.75
	all := []nodeInfo{rptr("aa01", cLat, cLon), rptr("AA02", cLat, cLon), rptr("aa03", cLat, cLon)}

	got, _, _ := selectPlannerNodes(all, nil, testArea, 30, plannerNodeFilter{}, now)
	if want := []string{"AA02", "aa01", "aa03"}; !slices.Equal(pubkeys(got), want) {
		t.Fatalf("no registry: got %v want %v", pubkeys(got), want)
	}
	for _, n := range got {
		if n.AntennaM != 0 {
			t.Fatalf("no registry: %s AntennaM %v", n.PubKey, n.AntennaM)
		}
	}

	f := plannerNodeFilter{Registered: map[string]plannerRegistered{
		"aa01": {AntennaM: 25},
		"aa02": {AntennaM: 40, Decommissioned: true},
	}}
	got, _, decom := selectPlannerNodes(all, nil, testArea, 30, f, now)
	if decom != 1 {
		t.Fatalf("decommissioned %d, want 1", decom)
	}
	if want := []string{"aa01", "aa03"}; !slices.Equal(pubkeys(got), want) {
		t.Fatalf("decommissioned kept: got %v want %v", pubkeys(got), want)
	}
	if got[0].AntennaM != 25 || got[1].AntennaM != 0 {
		t.Fatalf("heights %v %v, want 25 and 0", got[0].AntennaM, got[1].AntennaM)
	}
	if got[0].antennaM(5) != 25 || got[1].antennaM(5) != 5 {
		t.Fatalf("antennaM: %v %v", got[0].antennaM(5), got[1].antennaM(5))
	}
}

// ptRidgePair: two repeaters 10 km apart with a 60 m ridge between them.
// At a 2 m mast the ridge blocks the link; at 100 m it clears 60 %.
func ptRidgePair() (terrainView, planInputs) {
	v := &ptBumps{base: 100, bumps: []ptBump{{x: 0, h: 60, sx: 0.5, sy: 1e6}}}
	in := planInputs{Area: ptArea(-6, -2, 6, 2),
		Nodes: []plannerNode{ptNode("w", -5, 0), ptNode("e", 5, 0)}, Params: ptParams()}
	in.Params.Sites, in.Params.ExistingAntennaM = 0, 2
	return v, in
}

func TestCoveragePlanUsesRegisteredHeight(t *testing.T) {
	v, in := ptRidgePair()
	if resp := ptPlan(t, v, in); resp.Baseline.Components != 2 || resp.Baseline.Isolated != 2 {
		t.Fatalf("2 m masts: baseline %+v, want 2 isolated components", resp.Baseline)
	}
	in.Nodes[0].AntennaM, in.Nodes[1].AntennaM = 100, 100
	resp := ptPlan(t, v, in)
	if resp.Baseline.Components != 1 || resp.Baseline.Isolated != 0 {
		t.Fatalf("registered 100 m: baseline %+v, want one component", resp.Baseline)
	}
	if len(resp.Edges) != 1 || resp.Edges[0].Class != "solid" {
		t.Fatalf("edges %+v, want one solid", resp.Edges)
	}
	if resp.Nodes[0].AntennaM != 100 {
		t.Fatalf("node out antenna_m %v, want the registered 100", resp.Nodes[0].AntennaM)
	}
}

func TestViewshedLinksUseRegisteredHeight(t *testing.T) {
	v, in := ptRidgePair()
	site := ptGeo(-5, 0)
	far := in.Nodes[1]
	lp := losParams{FreqMHz: 869.525, KFactor: 4.0 / 3.0}
	links := viewshedLinks(v, site, []plannerNode{far}, 30, lp, 100, 2)
	if len(links) != 1 || links[0].Link.Verdict != "blocked" {
		t.Fatalf("2 m rx: %+v, want blocked", links)
	}
	far.AntennaM = 100
	links = viewshedLinks(v, site, []plannerNode{far}, 30, lp, 100, 2)
	if len(links) != 1 || links[0].Link.Verdict == "blocked" || links[0].Link.ClearancePct < 60 {
		t.Fatalf("registered 100 m: %+v, want clear", links)
	}
}

func TestRelaySearchUsesRegisteredHeight(t *testing.T) {
	v, nodes, p := ptRelayCase()
	nodes[len(nodes)-1].AntennaM = 35 // "hill"
	resp, err := runRelaySearch(context.Background(), v, nodes, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, o := range resp.Existing {
		want := p.ExistingAntennaM
		if o.Name == "hill" {
			want, seen = 35, true
		}
		if o.AntennaM != want {
			t.Errorf("%s antenna %v, want %v", o.Name, o.AntennaM, want)
		}
	}
	if !seen {
		t.Fatal("hill not listed")
	}
}

func TestCoveragePlanNamesWhichCapWasHit(t *testing.T) {
	var nodes []plannerNode
	for r := 0; r < 10; r++ {
		for c := 0; c < 7; c++ {
			nodes = append(nodes, ptNode("n", float64(c)*0.5, float64(r)*0.5))
		}
	}
	in := planInputs{Area: ptArea(-1, -1, 4, 5.5), Nodes: nodes, Params: ptParams()}
	in.Params.Sites, in.Params.ExistingAntennaM, in.Params.RangeKm = 0, 40, 10
	resp := ptPlan(t, &ptBumps{base: 200}, in)
	if !resp.EdgesTruncated || resp.NodesTruncated || !resp.Truncated {
		t.Errorf("edge cap: edges %v nodes %v any %v, want true false true",
			resp.EdgesTruncated, resp.NodesTruncated, resp.Truncated)
	}

	v, small := ptFlatClusterCase()
	small.Truncated = true
	resp = ptPlan(t, v, small)
	if resp.EdgesTruncated || !resp.NodesTruncated || !resp.Truncated {
		t.Errorf("node cap: edges %v nodes %v any %v, want false true true",
			resp.EdgesTruncated, resp.NodesTruncated, resp.Truncated)
	}
}

// The coverage job reads the registry: a decommissioned repeater is not in
// the plan, a registered height reaches the node.
func TestPlannerAPICoverageReadsRegistry(t *testing.T) {
	h := newPlannerHarness(t)
	h.p.fastWait = plannerFastWait
	h.data.mu.Lock()
	h.data.reg = map[string]plannerRegistered{"aa02": {Decommissioned: true}, "aa03": {AntennaM: 30}}
	h.data.mu.Unlock()
	if w := h.get(plannerCovPath, "198.51.100.12"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	h.stubs.mu.Lock()
	in := h.stubs.lastPlan
	h.stubs.mu.Unlock()
	var keys []string
	for _, n := range in.Nodes {
		keys = append(keys, n.PubKey)
		if want := map[string]float64{"aa03": 30}[n.PubKey]; n.AntennaM != want {
			t.Errorf("%s AntennaM %v, want %v", n.PubKey, n.AntennaM, want)
		}
	}
	if !slices.Equal(keys, []string{"aa01", "aa03"}) {
		t.Fatalf("nodes %v, want aa01 aa03", keys)
	}
}

// An observed edge's terrain clearance is computed at the registered heights.
func TestCoveragePlanObservedEdgeAtRegisteredHeight(t *testing.T) {
	v, in := ptRidgePair()
	in.Params.Baseline = "observed"
	in.Observed = []plannerEdge{{A: 0, B: 1, Class: "observed"}}
	resp := ptPlan(t, v, in)
	if len(resp.Edges) != 1 || resp.Edges[0].ClearancePct >= 0 {
		t.Fatalf("2 m masts: %+v, want one observed edge, blocked", resp.Edges)
	}
	in.Nodes[0].AntennaM, in.Nodes[1].AntennaM = 100, 100
	resp = ptPlan(t, v, in)
	if len(resp.Edges) != 1 || resp.Edges[0].ClearancePct < 60 {
		t.Fatalf("registered 100 m: %+v, want the observed edge at >= 60%% clearance", resp.Edges)
	}
}

// ptSiteWalls: a 300 m hill at (0, 0) is the only candidate site. P (-6, 0)
// sees it over flat ground. A thin 80 m wall at (5, 0) hides N (6, 0) from
// the hill unless N's mast is high; a 71 m wall at (0, -5) leaves M (0, -6)
// a marginal link at 30 m and blocks it at 2 m.
func ptSiteWalls() (terrainView, planInputs) {
	v := &ptBumps{base: 100, bumps: []ptBump{
		{x: 0, y: 0, h: 300, sx: 1, sy: 1},
		{x: 5, y: 0, h: 80, sx: 0.2, sy: 0.2},
		{x: 0, y: -5, h: 71, sx: 0.2, sy: 0.2},
	}}
	in := planInputs{Area: ptArea(-8, -8, 8, 8), Params: ptParams(),
		Nodes: []plannerNode{ptNode("p", -6, 0), ptNode("n", 6, 0), ptNode("m", 0, -6)}}
	in.Params.Sites, in.Params.ExistingAntennaM = 1, 2
	in.Nodes[1].AntennaM, in.Nodes[2].AntennaM = 100, 30
	return v, in
}

// A site's links (the solid ones from the candidate search and the marginal
// ones siteOut adds) are computed at the node's registered height.
func TestCoveragePlanSiteLinksAtRegisteredHeight(t *testing.T) {
	v, in := ptSiteWalls()
	resp := ptPlan(t, v, in)
	if len(resp.Sites) != 1 {
		t.Fatalf("sites %+v, want one", resp.Sites)
	}
	byNode := map[int]PlannerSiteLink{}
	for _, l := range resp.Sites[0].Links {
		byNode[l.Node] = l
	}
	if l, ok := byNode[1]; !ok || l.Class != "solid" || l.ClearancePct < 60 {
		t.Errorf("link to N (registered 100 m): %+v (listed %v), want solid", l, ok)
	}
	if l, ok := byNode[2]; !ok || l.Class != "marginal" || l.ClearancePct <= 0 {
		t.Errorf("link to M (registered 30 m): %+v (listed %v), want marginal above 0%%", l, ok)
	}
}

// ptRelayWalls: A and B 20 km apart, 30 m bumps at x = ±5 on the line. R1
// (0, 0) relays only on its registered 100 m mast; R2 (0, 6) relays over
// flat ground at the 10 m default.
func ptRelayWalls() (terrainView, []plannerNode, PlannerRelayParams) {
	v := &ptBumps{base: 100, bumps: []ptBump{
		{x: -5, y: 0, h: 30, sx: 0.5, sy: 0.5},
		{x: 5, y: 0, h: 30, sx: 0.5, sy: 0.5},
	}}
	r1, r2 := ptNode("r1", 0, 0), ptNode("r2", 0, 6)
	r1.AntennaM = 100
	a, b := ptGeo(-10, 0), ptGeo(10, 0)
	return v, []plannerNode{r1, r2}, PlannerRelayParams{
		A: geoPointJSON{a.Lat, a.Lon}, B: geoPointJSON{b.Lat, b.Lon},
		AntennaAM: 10, AntennaBM: 10, RelayAntennaM: 10, ExistingAntennaM: 10, RangeKm: 15,
		FrequencyMHz: 869.525, KFactor: 4.0 / 3.0,
	}
}

// The relay search ranks and reports an existing node's legs at its
// registered height: R1 is usable and listed with clear legs.
func TestRelaySearchLegsAtRegisteredHeight(t *testing.T) {
	v, nodes, p := ptRelayWalls()
	resp, err := runRelaySearch(context.Background(), v, nodes, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	var r1, r2 *PlannerRelayOption
	for i := range resp.Existing {
		switch resp.Existing[i].Name {
		case "r1":
			r1 = &resp.Existing[i]
		case "r2":
			r2 = &resp.Existing[i]
		}
	}
	if r2 == nil || r2.BottleneckPct < 0 {
		t.Fatalf("r2 %+v, want a usable default-height option (the case needs it)", r2)
	}
	if r1 == nil {
		t.Fatalf("r1 not listed: %+v", resp.Existing)
	}
	if r1.LegA.ClearancePct < 60 || r1.LegB.ClearancePct < 60 {
		t.Errorf("r1 legs %v / %v, want both >= 60%% at 100 m", r1.LegA.ClearancePct, r1.LegB.ClearancePct)
	}
}

// Relay and viewshed jobs read the registry too (node selection with no
// margin): a decommissioned repeater is not offered or linked.
func TestPlannerAPIRelayAndViewshedReadRegistry(t *testing.T) {
	h := newPlannerHarness(t)
	h.p.fastWait = plannerFastWait
	h.data.mu.Lock()
	h.data.reg = map[string]plannerRegistered{"aa02": {Decommissioned: true}, "aa01": {AntennaM: 30}}
	h.data.mu.Unlock()
	if w := h.get(plannerRelayPath, "198.51.100.13"); w.Code != 200 {
		t.Fatalf("relay %d %s", w.Code, w.Body.String())
	}
	h.stubs.mu.Lock()
	nodes := h.stubs.relayNodes
	h.stubs.mu.Unlock()
	if keys := pubkeys(nodes); !slices.Equal(keys, []string{"aa01"}) || nodes[0].AntennaM != 30 {
		t.Fatalf("relay nodes %v (aa01 at %v m), want only aa01, at 30 m", keys, nodes[0].AntennaM)
	}

	w := h.pollUntil(t, plannerViewshedResultPath, "198.51.100.14", 200)
	resp, _ := decodeViewshed(t, w)
	var keys []string
	for _, l := range resp.Links {
		keys = append(keys, l.PubKey)
	}
	if !slices.Equal(keys, []string{"aa01"}) {
		t.Fatalf("viewshed links %v, want only aa01", keys)
	}
}

// An area whose only repeaters are decommissioned has nothing to plan, and
// a plan counts the decommissioned ones it left out.
func TestPlannerAPICoverageDecommissioned(t *testing.T) {
	h := newPlannerHarness(t)
	h.p.fastWait = plannerFastWait
	h.data.mu.Lock()
	h.data.reg = map[string]plannerRegistered{"aa02": {Decommissioned: true}}
	h.data.mu.Unlock()
	if w := h.get(plannerCovPath, "198.51.100.15"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	h.stubs.mu.Lock()
	in := h.stubs.lastPlan
	h.stubs.mu.Unlock()
	if in.Decommissioned != 1 {
		t.Fatalf("plan inputs decommissioned %d, want 1", in.Decommissioned)
	}

	h2 := newPlannerHarness(t)
	h2.data.mu.Lock()
	h2.data.reg = map[string]plannerRegistered{
		"aa01": {Decommissioned: true}, "aa02": {Decommissioned: true}, "aa03": {Decommissioned: true}}
	h2.data.mu.Unlock()
	w := h2.get(plannerCovPath, "198.51.100.16")
	if w.Code != 400 || !strings.Contains(w.Body.String(), plannerErrNoNodes) {
		t.Fatalf("all decommissioned: %d %s, want 400 %s", w.Code, w.Body.String(), plannerErrNoNodes)
	}
}

func TestCoveragePlanCountsDecommissioned(t *testing.T) {
	v, in := ptRidgePair()
	in.Decommissioned = 3
	resp := ptPlan(t, v, in)
	if resp.Baseline.DecommissionedExcluded != 3 || resp.Final.DecommissionedExcluded != 3 {
		t.Fatalf("baseline %+v final %+v, want 3 decommissioned excluded", resp.Baseline, resp.Final)
	}
}
