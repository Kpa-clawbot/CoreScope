package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Route Patterns names the relays a packet certainly passed, as Topology
// does, and its list and its detail panel count the same paths.

type routeRow struct {
	Path    string   `json:"path"`
	RawHops []string `json:"rawHops"`
	Count   int      `json:"count"`
	Pct     float64  `json:"pct"`
}

type routeList struct {
	Subpaths       []routeRow `json:"subpaths"`
	TotalPaths     int        `json:"totalPaths"`
	UncertainPaths int        `json:"uncertainPaths"`
}

type routeDetail struct {
	TotalMatches int `json:"totalMatches"`
	Nodes        []struct {
		Name   string  `json:"name"`
		Pubkey *string `json:"pubkey"`
	} `json:"nodes"`
	Signal struct {
		AvgSnr  *float64 `json:"avgSnr"`
		Samples int      `json:"samples"`
	} `json:"signal"`
	ParentPaths []ParentPath      `json:"parentPaths"`
	Observers   []SubpathObserver `json:"observers"`
}

func routeServer(t *testing.T, rows [][3]interface{}, extraSQL ...string) *Server {
	t.Helper()
	store := topologyStoreWith(t, rows, extraSQL...)
	if !store.WaitIndexesReady(5 * time.Second) {
		t.Fatal("indexes never became ready")
	}
	srv := NewServer(store.db, &Config{}, NewHub())
	srv.store = store
	return srv
}

func getRoutes(t *testing.T, srv *Server, query string) routeList {
	t.Helper()
	w := httptest.NewRecorder()
	srv.handleAnalyticsSubpaths(w, httptest.NewRequest("GET", "/api/analytics/subpaths?"+query, nil))
	var out routeList
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return out
}

func getRouteDetail(t *testing.T, srv *Server, hops []string, query string) routeDetail {
	t.Helper()
	w := httptest.NewRecorder()
	srv.handleAnalyticsSubpathDetail(w, httptest.NewRequest("GET",
		"/api/analytics/subpath-detail?hops="+url.QueryEscape(strings.Join(hops, ","))+"&"+query, nil))
	var out routeDetail
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return out
}

const (
	insNodeA = `INSERT INTO nodes (public_key, name, role) VALUES ('ab11223344556677aabbccdd', 'NODE_A', 'Repeater')`
	insNodeB = `INSERT INTO nodes (public_key, name, role) VALUES ('ab11887766554433aabbccdd', 'NODE_B', 'Repeater')`
	insGamma = `INSERT INTO nodes (public_key, name, role) VALUES ('cc33445566778899aabbccdd', 'GAMMA', 'Repeater')`
)

func TestRoutePatternsCountCertainFloodPathsOnly(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`},        // FLOOD, both hops certain: counts
		{2, 2, `["0735","99aa"]`},        // DIRECT: the remaining route
		{2, 9, `["0735","99aa"]`},        // TRACE: SNR bytes
		{1, 2, `["0735","99aa","ab11"]`}, // ab11 is shared by two repeaters
		{1, 2, `["0735","99aa","0735"]`}, // a packet does not revisit a node
		{1, 2, `["0735","dd44"]`},        // dd44 is no known node
		{1, 2, `["0735"]`},               // one hop is no route
	}, insNodeA, insNodeB)
	got := getRoutes(t, srv, "minLen=2&maxLen=8")
	if len(got.Subpaths) != 1 || got.Subpaths[0].Path != "AQUA → BETA" || got.Subpaths[0].Count != 1 {
		t.Errorf("subpaths = %+v, want AQUA → BETA once", got.Subpaths)
	}
	if got.TotalPaths != 1 || got.UncertainPaths != 3 {
		t.Errorf("totalPaths %d uncertainPaths %d, want 1 and 3", got.TotalPaths, got.UncertainPaths)
	}
}

// The list merges the paths that name the same nodes at different hash sizes;
// its row opens a detail that counts those same paths.
func TestRoutePatternDetailMatchesItsRow(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`},
		{1, 2, `["0735","99AA"]`},
		{1, 2, `["0735bc","99aabb"]`},
		{1, 2, `["0735bc","99aabb","cc3344"]`},
		{1, 2, `["0735bc","99aabb","ab11"]`}, // uncertain: in neither
	}, insNodeA, insNodeB, insGamma)
	got := getRoutes(t, srv, "minLen=2&maxLen=2")
	if len(got.Subpaths) == 0 || got.Subpaths[0].Path != "AQUA → BETA" || got.Subpaths[0].Count != 4 {
		t.Fatalf("subpaths = %+v, want AQUA → BETA 4 times on top", got.Subpaths)
	}
	// The longest prefix seen, so the "hide 1-byte hops" filter keeps a route
	// that multibyte packets confirm.
	if raw := strings.Join(got.Subpaths[0].RawHops, ","); !strings.EqualFold(raw, "0735bc,99aabb") {
		t.Errorf("rawHops = %s, want 0735bc,99aabb", raw)
	}
	for _, hops := range [][]string{got.Subpaths[0].RawHops, {"0735", "99aa"}} {
		d := getRouteDetail(t, srv, hops, "")
		if d.TotalMatches != 4 {
			t.Errorf("detail of %v: %d matches, the row counts 4", hops, d.TotalMatches)
		}
		total := 0
		for _, p := range d.ParentPaths {
			total += p.Count
		}
		if len(d.ParentPaths) != 2 || total != 4 {
			t.Errorf("detail of %v: parent paths %+v, want two that add up to 4", hops, d.ParentPaths)
		}
	}
}

// A hop that names no certain node matches nothing and is shown as sent.
func TestRoutePatternDetailOfUncertainHop(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{{1, 2, `["0735","ab11"]`}}, insNodeA, insNodeB)
	d := getRouteDetail(t, srv, []string{"0735", "ab11"}, "")
	if d.TotalMatches != 0 {
		t.Errorf("%d matches, want 0", d.TotalMatches)
	}
	if len(d.Nodes) != 2 || d.Nodes[0].Name != "AQUA" || d.Nodes[1].Name != "ab11" || d.Nodes[1].Pubkey != nil {
		t.Errorf("nodes = %+v, want AQUA and the bare prefix ab11", d.Nodes)
	}
}

// Two repeaters with one name are two routes.
func TestRoutePatternsKeepNamesakesApart(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`},
		{1, 2, `["0735","cc33"]`},
	}, `INSERT INTO nodes (public_key, name, role) VALUES ('cc33445566778899aabbccdd', 'BETA', 'Repeater')`)
	got := getRoutes(t, srv, "minLen=2&maxLen=2")
	if len(got.Subpaths) != 2 || got.Subpaths[0].Count != 1 || got.Subpaths[1].Count != 1 {
		t.Errorf("subpaths = %+v, want two rows of 1", got.Subpaths)
	}
}

// A region shows the paths its own observers received, not the longer path an
// observer elsewhere has of the same packet.
func TestRoutePatternsRegionUsesItsOwnObservations(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{{1, 2, `["0735","99aa"]`}}, insGamma,
		`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Obs1', 'BRU'), ('obs2', 'Obs2', 'AMS')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp)
			VALUES (100, 1, 'obs2', 'Obs2', 'RX', 7, -60, 5, '["0735","cc33","99aa"]', '2026-01-01T00:01:00Z')`)
	paths := func(query string) string {
		var out []string
		for _, r := range getRoutes(t, srv, "minLen=2&maxLen=2"+query).Subpaths {
			out = append(out, r.Path)
		}
		return strings.Join(out, "; ")
	}
	if got := paths("&region=BRU"); got != "AQUA → BETA" {
		t.Errorf("BRU: %q, want its own path AQUA → BETA", got)
	}
	if got := paths("&region=AMS"); strings.Contains(got, "AQUA → BETA") || !strings.Contains(got, "AQUA → GAMMA") {
		t.Errorf("AMS: %q, want the path over GAMMA", got)
	}
	if got := paths("&region=ZZZ"); got != "" {
		t.Errorf("a region without observers received %q", got)
	}

	d := getRouteDetail(t, srv, []string{"0735", "99aa"}, "region=BRU")
	if d.TotalMatches != 1 || d.Signal.AvgSnr == nil || *d.Signal.AvgSnr != -10 {
		t.Errorf("BRU detail: %+v, want one match with the SNR of its own observer (-10)", d)
	}
	if len(d.Observers) != 1 || d.Observers[0].Name != "Obs1" {
		t.Errorf("BRU detail observers = %+v, want Obs1", d.Observers)
	}
	if d := getRouteDetail(t, srv, []string{"0735", "99aa"}, "region=AMS"); d.TotalMatches != 0 {
		t.Errorf("AMS detail: %d matches, want 0", d.TotalMatches)
	}
}

func TestRoutePatternDetailHonorsWindow(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{ // 00:01 and 00:02
		{1, 2, `["0735","99aa"]`},
		{1, 2, `["0735","99aa"]`},
	})
	q := "from=2026-01-01T00:01:30Z&to=2026-01-01T01:00:00Z"
	if got := getRoutes(t, srv, "minLen=2&maxLen=2&"+q); len(got.Subpaths) != 1 || got.Subpaths[0].Count != 1 {
		t.Fatalf("fixture: windowed list = %+v", got)
	}
	if d := getRouteDetail(t, srv, []string{"0735", "99aa"}, q); d.TotalMatches != 1 {
		t.Errorf("windowed detail: %d matches, the row counts 1", d.TotalMatches)
	}
}
