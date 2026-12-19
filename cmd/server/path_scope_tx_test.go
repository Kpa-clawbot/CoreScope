package main

import (
	"database/sql"
	"testing"
)

// An observer's TX report is route evidence: it forwarded the flood, so its
// path is the path it received plus its own hash. TX reports carry no SNR or
// RSSI, so the signal comes from the longest reception in the scope.
// GAMMA (cc33) is the observer in AMS that forwards; AQUA → BETA is what it
// and the BRU observer received.
func TestRoutePatternsCountObserverTX(t *testing.T) {
	srv := routeServer(t, nil, insGamma,
		`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Obs1', 'BRU'), ('obs3', 'Obs3', 'AMS')`,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json) VALUES
			(1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2, 1, '{}'),
			(2, 'aabb', 'h0002', '2026-01-01T00:02:00Z', 1, 2, 1, '{}')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp) VALUES
			(1, 1, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa","cc33"]', '2026-01-01T00:01:01Z'),
			(2, 2, 'obs1', 'Obs1', NULL, -6, -90, 5, '["0735","99aa"]', '2026-01-01T00:02:00Z'),
			(3, 2, 'obs3', 'Obs3', 'tx', NULL, NULL, 5, '["0735","99aa","cc33"]', '2026-01-01T00:02:01Z')`)

	for _, tc := range []struct {
		query         string
		paths         int
		samples       int
		observer      string
		withGammaHops bool
	}{
		{"", 2, 1, "Obs3", true},
		{"region=AMS", 2, 0, "Obs3", true},
		{"region=BRU", 1, 1, "Obs1", false},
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
		if d.TotalMatches != tc.paths || d.Signal.Samples != tc.samples {
			t.Errorf("%q detail matches=%d samples=%d, want %d and %d", tc.query, d.TotalMatches, d.Signal.Samples, tc.paths, tc.samples)
		}
		if tc.samples > 0 && (d.Signal.AvgSnr == nil || *d.Signal.AvgSnr != -6) {
			t.Errorf("%q avgSnr = %v, want -6 from the reception", tc.query, d.Signal.AvgSnr)
		}
		if len(d.Observers) != 1 || d.Observers[0] != (SubpathObserver{Name: tc.observer, Count: tc.paths}) {
			t.Errorf("%q observers = %+v, want %s %d times", tc.query, d.Observers, tc.observer, tc.paths)
		}
	}
}

// A reception that arrives after a TX report adds the signal the TX report
// lacks, so the route caches must refresh although the displayed path stays.
func TestRoutePatternsLateRXAddsSignalToTX(t *testing.T) {
	srv := routeServer(t, nil, insGamma,
		`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type)
			VALUES (1, 'aabb', 'h0001', '2026-01-01T00:01:00Z', 1, 2)`,
		`INSERT INTO observations (id, transmission_id, observer_id, direction, path_json, timestamp)
			VALUES (1, 1, 'obs1', 'tx', '["0735","99aa","cc33"]', '2026-01-01T00:01:00Z')`)
	srv.store.invCooldown = 0
	if got := getRoutes(t, srv, ""); got.TotalPaths != 1 {
		t.Fatalf("TX-only routes = %+v, want the TX path counted", got)
	}
	if d := getRouteDetail(t, srv, []string{"0735", "99aa"}, ""); d.Signal.Samples != 0 {
		t.Fatalf("TX-only signal samples = %d, want 0", d.Signal.Samples)
	}

	writer, err := sql.Open("sqlite3", srv.store.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`INSERT INTO observations (id, transmission_id, observer_id, direction, snr, path_json, timestamp)
		VALUES (2, 1, 'obs2', 'rx', -4, '["0735","99aa"]', '2026-01-01T00:01:01Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.ingestNewObservations(1, 1, nil); err != nil {
		t.Fatal(err)
	}
	d := getRouteDetail(t, srv, []string{"0735", "99aa"}, "")
	if d.TotalMatches != 1 || d.Signal.Samples != 1 || d.Signal.AvgSnr == nil || *d.Signal.AvgSnr != -4 {
		t.Errorf("detail after late RX = %+v, want one match with the reception's -4 dB", d)
	}
	srv.store.mu.RLock()
	defer srv.store.mu.RUnlock()
	if tx := srv.store.byTxID[1]; tx == nil || tx.Direction != "tx" || tx.PathJSON != `["0735","99aa","cc33"]` {
		t.Error("the longer TX path should still be displayed")
	}
}
