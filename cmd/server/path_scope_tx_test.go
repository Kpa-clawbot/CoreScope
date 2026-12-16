package main

import (
	"database/sql"
	"testing"
)

// The longest report may be a transmission. Route statistics should still
// use the longest reception, including reports recorded before direction.
func TestRoutePatternsExcludeObserverTX(t *testing.T) {
	srv := routeServer(t, [][3]interface{}{{1, 2, `["0735","99aa"]`}}, insGamma,
		`INSERT INTO observers (id, name, iata) VALUES
			('obs1', 'Obs1', 'BRU'), ('obs2', 'Obs2', 'BRU'), ('obs3', 'Obs3', 'AMS')`,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json) VALUES
			(2, 'aabb', 'h0002', '2026-01-01T00:02:00Z', 1, 2, 1, '{}'),
			(3, 'aabb', 'h0003', '2026-01-01T00:03:00Z', 1, 2, 1, '{}')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp) VALUES
			(2, 1, 'obs2', 'Obs2', 'tx', 7, -60, 5, '["0735","cc33","99aa"]', '2026-01-01T00:01:01Z'),
			(3, 2, 'obs2', 'Obs2', 'tx', 9, -50, 5, '["0735","99aa"]', '2026-01-01T00:02:00Z'),
			(4, 3, 'obs1', 'Obs1', NULL, -6, -90, 5, '["0735","99aa"]', '2026-01-01T00:03:00Z'),
			(5, 3, 'obs3', 'Obs3', 'tx', 8, -55, 5, '["0735","99aa","cc33"]', '2026-01-01T00:03:01Z'),
			(6, 3, 'obs2', 'Obs2', 'rx', -4, -75, 5, '["0735"]', '2026-01-01T00:03:02Z')`)

	for _, query := range []string{"", "region=BRU"} {
		got := getRoutes(t, srv, query)
		if got.TotalPaths != 2 || len(got.Subpaths) != 1 || got.Subpaths[0].Path != "AQUA → BETA" || got.Subpaths[0].Count != 2 {
			t.Errorf("%q routes = %+v, want only AQUA → BETA twice", query, got)
		}
		d := getRouteDetail(t, srv, []string{"0735", "99aa"}, query)
		if d.TotalMatches != 2 || d.Signal.Samples != 2 || d.Signal.AvgSnr == nil || *d.Signal.AvgSnr != -8 {
			t.Errorf("%q detail = %+v, want two receptions averaging -8 dB", query, d)
		}
		if len(d.Observers) != 1 || d.Observers[0] != (SubpathObserver{Name: "Obs1", Count: 2}) {
			t.Errorf("%q observers = %+v, want Obs1 twice", query, d.Observers)
		}
	}
	if got := getRoutes(t, srv, "region=AMS"); got.TotalPaths != 0 || len(got.Subpaths) != 0 {
		t.Errorf("TX-only region counted routes: %+v", got)
	}

	srv.store.mu.RLock()
	defer srv.store.mu.RUnlock()
	if tx := srv.store.byTxID[1]; tx == nil || tx.Direction != "tx" || tx.PathJSON != `["0735","cc33","99aa"]` || len(tx.Observations) != 2 {
		t.Error("the packet should retain both reports and display the longer TX path")
	}
}

func TestRoutePatternsShowLateRXDespiteLongerTX(t *testing.T) {
	srv := routeServer(t, nil, insGamma,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type)
			VALUES (1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2)`,
		`INSERT INTO observations (id, transmission_id, observer_id, direction, path_json, timestamp)
			VALUES (1, 1, 'obs1', 'tx', '["0735","cc33","99aa"]', '2026-01-01T00:01:00Z')`)
	srv.store.invCooldown = 0
	if got := getRoutes(t, srv, ""); got.TotalPaths != 0 || len(got.Subpaths) != 0 {
		t.Fatalf("TX-only routes = %+v, want none", got)
	}

	writer, err := sql.Open("sqlite3", srv.store.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`INSERT INTO observations (id, transmission_id, observer_id, direction, path_json, timestamp)
		VALUES (2, 1, 'obs2', 'rx', '["0735","99aa"]', '2026-01-01T00:01:01Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.ingestNewObservations(1, 1, nil); err != nil {
		t.Fatal(err)
	}
	got := getRoutes(t, srv, "")
	if got.TotalPaths != 1 || len(got.Subpaths) != 1 || got.Subpaths[0].Path != "AQUA → BETA" || got.Subpaths[0].Count != 1 {
		t.Errorf("routes after late RX = %+v, want AQUA → BETA once", got)
	}
	srv.store.mu.RLock()
	defer srv.store.mu.RUnlock()
	if tx := srv.store.byTxID[1]; tx == nil || tx.Direction != "tx" || tx.PathJSON != `["0735","cc33","99aa"]` {
		t.Error("the longer TX path should still be displayed")
	}
}
