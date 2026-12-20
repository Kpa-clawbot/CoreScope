package main

import (
	"database/sql"
	"testing"
)

// GAMMA (cc33) is the AMS observer that forwards: it reports AQUA → BETA as
// received and AQUA → BETA → GAMMA as sent. Its TX report is route evidence,
// since a node adds its own hash only when it forwards. TX reports carry no
// SNR or RSSI, so the signal is GAMMA's own reception, never another
// observer's.
const txRouteSQL = `INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Obs1', 'BRU'), ('obs3', 'Obs3', 'AMS')`

func TestRoutePatternsCountObserverTX(t *testing.T) {
	srv := routeServer(t, nil, insGamma, txRouteSQL,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json) VALUES
			(1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2, 1, '{}'),
			(2, 'aabb', 'h0002', '2026-01-01T00:02:00Z', 1, 2, 1, '{}')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp) VALUES
			(1, 1, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa","cc33"]', '2026-01-01T00:01:01Z'),
			(2, 2, 'obs1', 'Obs1', NULL, -6, -90, 5, '["0735","99aa"]', '2026-01-01T00:02:00Z'),
			(3, 2, 'obs3', 'Obs3', 'rx', -3, -80, 5, '["0735","99aa"]', '2026-01-01T00:02:00Z'),
			(4, 2, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa","cc33"]', '2026-01-01T00:02:01Z')`)

	for _, tc := range []struct {
		query         string
		paths         int
		avgSnr        float64 // one sample: transmission 2 only
		observer      string
		withGammaHops bool
	}{
		{"", 2, -3, "Obs3", true},
		{"region=AMS", 2, -3, "Obs3", true},
		{"region=BRU", 1, -6, "Obs1", false},
	} {
		got := getRoutes(t, srv, tc.query)
		if got.TotalPaths != tc.paths {
			t.Errorf("%q totalPaths = %d, want %d: %+v", tc.query, got.TotalPaths, tc.paths, got)
		}
		gamma := false
		for _, r := range got.Subpaths {
			if r.Path == "AQUA → BETA → GAMMA" && r.Count == tc.paths {
				gamma = true
			}
		}
		if gamma != tc.withGammaHops {
			t.Errorf("%q AQUA → BETA → GAMMA counted = %v, want %v: %+v", tc.query, gamma, tc.withGammaHops, got.Subpaths)
		}
		d := getRouteDetail(t, srv, []string{"0735", "99aa"}, tc.query)
		if d.TotalMatches != tc.paths || d.Signal.Samples != 1 || d.Signal.AvgSnr == nil || *d.Signal.AvgSnr != tc.avgSnr {
			t.Errorf("%q detail matches=%d samples=%d avgSnr=%v, want %d, 1 and %v", tc.query, d.TotalMatches, d.Signal.Samples, d.Signal.AvgSnr, tc.paths, tc.avgSnr)
		}
		if len(d.Observers) != 1 || d.Observers[0] != (SubpathObserver{Name: tc.observer, Count: tc.paths}) {
			t.Errorf("%q observers = %+v, want %s %d times", tc.query, d.Observers, tc.observer, tc.paths)
		}
	}
}

// A reception wins a tie with a TX report of the same length.
func TestRoutePatternsReceptionWinsTie(t *testing.T) {
	srv := routeServer(t, nil, insGamma, txRouteSQL,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json)
			VALUES (1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2, 1, '{}')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp) VALUES
			(1, 1, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa"]', '2026-01-01T00:01:00Z'),
			(2, 1, 'obs1', 'Obs1', 'rx', -5, -85, 5, '["99aa","0735"]', '2026-01-01T00:01:01Z')`)
	for _, query := range []string{"", "region=AMS,BRU"} {
		got := getRoutes(t, srv, query)
		if len(got.Subpaths) != 1 || got.Subpaths[0].Path != "BETA → AQUA" {
			t.Errorf("%q routes = %+v, want the reception's BETA → AQUA", query, got.Subpaths)
		}
	}
}

// Reach counts the hops a forwarding observer received the packet through:
// its TX report ends with itself, which is no ring of its own reach.
func TestTopologyReachOfObserverTX(t *testing.T) {
	store := topologyStoreWith(t, nil, insGamma, txRouteSQL,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json)
			VALUES (1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2, 1, '{}')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp) VALUES
			(1, 1, 'obs3', 'Obs3', 'rx', -3, -80, 5, '["0735","99aa"]', '2026-01-01T00:01:00Z'),
			(2, 1, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa","cc33"]', '2026-01-01T00:01:01Z')`)
	result := store.computeAnalyticsTopology("", "", TimeWindow{})
	if c := repeaterCounts(result)["GAMMA"]; c != 1 {
		t.Errorf("GAMMA counted %d times, want 1: its TX report shows it forwarding", c)
	}
	reach, _ := result["perObserverReach"].(map[string]interface{})["obs3"].(map[string]interface{})
	if reach == nil {
		t.Fatalf("no reach for obs3: %+v", result["perObserverReach"])
	}
	got := map[string]int{}
	for _, ring := range reach["rings"].([]map[string]interface{}) {
		for _, n := range ring["nodes"].([]map[string]interface{}) {
			got[n["hop"].(string)] = ring["hops"].(int)
			if n["distRange"] != nil {
				t.Errorf("%v has distRange %v, want one distance", n["name"], n["distRange"])
			}
		}
	}
	if len(got) != 2 || got["99aa"] != 1 || got["0735"] != 2 {
		t.Errorf("obs3 reach rings = %v, want BETA (99aa) at 1 and AQUA (0735) at 2, GAMMA absent", got)
	}
}

// A reception that arrives after a TX report can change the counted route
// (it wins a tie) and the signal while the TX stays the display path, so the
// cached route list must refresh.
func TestRoutePatternsLateRXRefreshesRoutes(t *testing.T) {
	srv := routeServer(t, nil, insGamma,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type)
			VALUES (1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2)`,
		`INSERT INTO observations (id, transmission_id, observer_id, direction, path_json, timestamp)
			VALUES (1, 1, 'obs1', 'tx', '["0735","99aa","cc33"]', '2026-01-01T00:01:00Z')`)
	srv.store.invCooldown = 0
	if !hasRoute(getRoutes(t, srv, ""), "AQUA → BETA → GAMMA") {
		t.Fatal("TX-only routes should count the TX path")
	}

	writer, err := sql.Open("sqlite3", srv.store.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`INSERT INTO observations (id, transmission_id, observer_id, direction, snr, path_json, timestamp)
		VALUES (2, 1, 'obs2', 'rx', -4, '["99aa","0735","cc33"]', '2026-01-01T00:01:01Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.ingestNewObservations(1, 1, nil); err != nil {
		t.Fatal(err)
	}
	got := getRoutes(t, srv, "")
	if !hasRoute(got, "BETA → AQUA → GAMMA") || hasRoute(got, "AQUA → BETA → GAMMA") {
		t.Errorf("routes after late RX = %+v, want the reception's BETA → AQUA → GAMMA instead of the TX route", got.Subpaths)
	}
	srv.store.mu.RLock()
	defer srv.store.mu.RUnlock()
	if tx := srv.store.byTxID[1]; tx == nil || tx.Direction != "tx" || tx.PathJSON != `["0735","99aa","cc33"]` {
		t.Error("the TX path should still be displayed")
	}
}

func hasRoute(l routeList, path string) bool {
	for _, r := range l.Subpaths {
		if r.Path == path {
			return true
		}
	}
	return false
}
