package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// ─── resolveWithContext unit tests ─────────────────────────────────────────────

func TestResolveWithContext_UniquePrefix(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1b2c3d4", Name: "Node-A", HasGPS: true, Lat: 1, Lon: 2},
	})
	ni, confidence, _ := pm.resolveWithContext("a1b2c3d4", nil, nil)
	if ni == nil || ni.Name != "Node-A" {
		t.Fatal("expected Node-A")
	}
	if confidence != "unique_prefix" {
		t.Fatalf("expected unique_prefix, got %s", confidence)
	}
}

func TestResolveWithContext_NoMatch(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1b2c3d4", Name: "Node-A"},
	})
	ni, confidence, _ := pm.resolveWithContext("ff", nil, nil)
	if ni != nil {
		t.Fatal("expected nil")
	}
	if confidence != "no_match" {
		t.Fatalf("expected no_match, got %s", confidence)
	}
}

func TestResolveWithContext_AffinityWins(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "Node-A1"},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "Node-A2"},
	})

	graph := NewNeighborGraph()
	for i := 0; i < 100; i++ {
		graph.upsertEdge("c0c0c0c0", "a1aaaaaa", "a1", "obs1", nil, time.Now())
	}

	ni, confidence, score := pm.resolveWithContext("a1", []string{"c0c0c0c0"}, graph)
	if ni == nil || ni.Name != "Node-A1" {
		t.Fatalf("expected Node-A1, got %v", ni)
	}
	if confidence != "neighbor_affinity" {
		t.Fatalf("expected neighbor_affinity, got %s", confidence)
	}
	if score <= 0 {
		t.Fatalf("expected positive score, got %f", score)
	}
}

func TestResolveWithContext_AffinityTooClose_FallsToGeo(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "Node-A1", HasGPS: true, Lat: 10, Lon: 20},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "Node-A2", HasGPS: true, Lat: 11, Lon: 21},
		{Role: "repeater", PublicKey: "c0c0c0c0", Name: "Ctx", HasGPS: true, Lat: 10.1, Lon: 20.1},
	})

	graph := NewNeighborGraph()
	for i := 0; i < 50; i++ {
		graph.upsertEdge("c0c0c0c0", "a1aaaaaa", "a1", "obs1", nil, time.Now())
		graph.upsertEdge("c0c0c0c0", "a1bbbbbb", "a1", "obs1", nil, time.Now())
	}

	ni, confidence, _ := pm.resolveWithContext("a1", []string{"c0c0c0c0"}, graph)
	if ni == nil {
		t.Fatal("expected a result")
	}
	if confidence != "geo_proximity" {
		t.Fatalf("expected geo_proximity, got %s", confidence)
	}
	if ni.Name != "Node-A1" {
		t.Fatalf("expected Node-A1 (closer to context), got %s", ni.Name)
	}
}

func TestResolveWithContext_GPSPreference(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "NoGPS"},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "HasGPS", HasGPS: true, Lat: 1, Lon: 2},
	})

	ni, confidence, _ := pm.resolveWithContext("a1", nil, nil)
	if ni == nil || ni.Name != "HasGPS" {
		t.Fatalf("expected HasGPS, got %v", ni)
	}
	if confidence != "gps_preference" {
		t.Fatalf("expected gps_preference, got %s", confidence)
	}
}

func TestResolveWithContext_FirstMatchFallback(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "First"},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "Second"},
	})

	ni, confidence, _ := pm.resolveWithContext("a1", nil, nil)
	if ni == nil || ni.Name != "First" {
		t.Fatalf("expected First, got %v", ni)
	}
	if confidence != "observation_count_fallback" {
		t.Fatalf("expected observation_count_fallback, got %s", confidence)
	}
}

func TestResolveWithContext_NilGraphFallsToGPS(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "NoGPS"},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "HasGPS", HasGPS: true, Lat: 1, Lon: 2},
	})

	ni, confidence, _ := pm.resolveWithContext("a1", []string{"someone"}, nil)
	if ni == nil || ni.Name != "HasGPS" {
		t.Fatalf("expected HasGPS, got %v", ni)
	}
	if confidence != "gps_preference" {
		t.Fatalf("expected gps_preference, got %s", confidence)
	}
}

func TestResolveWithContext_BackwardCompatResolve(t *testing.T) {
	// Verify original resolve() still works unchanged
	pm := buildPrefixMap([]nodeInfo{
		{Role: "repeater", PublicKey: "a1aaaaaa", Name: "NoGPS"},
		{Role: "repeater", PublicKey: "a1bbbbbb", Name: "HasGPS", HasGPS: true, Lat: 1, Lon: 2},
	})
	ni := pm.resolve("a1")
	if ni == nil || ni.Name != "HasGPS" {
		t.Fatalf("expected HasGPS from resolve(), got %v", ni)
	}
}

// ─── geoDistApprox ─────────────────────────────────────────────────────────────

func TestGeoDistApprox_SamePoint(t *testing.T) {
	d := geoDistApprox(37.0, -122.0, 37.0, -122.0)
	if d != 0 {
		t.Fatalf("expected 0, got %f", d)
	}
}

func TestGeoDistApprox_Ordering(t *testing.T) {
	d1 := geoDistApprox(37.0, -122.0, 37.01, -122.01)
	d2 := geoDistApprox(37.0, -122.0, 38.0, -121.0)
	if d1 >= d2 {
		t.Fatal("closer point should have smaller distance")
	}
}

// ─── handleResolveHops (API tests) ─────────────────────────────────────────────

// A hop has a name only when its node is certain (certainHopNode).
func TestResolveHopsAPI_NamesCertainNodesOnly(t *testing.T) {
	srv, router := setupTestServer(t)
	for _, n := range [][2]string{
		{"ff11223344", "Unique"}, {"ee1aaaaaaa", "E1"}, {"ee1bbbbbbb", "E2"},
		{"dd1aaaaaaa", "Retired namesake"}, {"b1b2aaaaaa", "Hidden one"}, {"b1b2bbbbbb", "B2"},
	} {
		if _, err := srv.db.conn.Exec("INSERT INTO nodes (public_key, name, lat, lon, role) VALUES (?, ?, 37.0, -122.0, 'repeater')", n[0], n[1]); err != nil {
			t.Fatal(err)
		}
	}
	srv.store.InvalidateNodeCache()
	_, pm := srv.store.getCachedNodesAndPM()
	pm.retired = map[string]struct{}{"dd1a": {}}
	pm.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 2}
	srv.cfg.SetHiddenNamePrefixes([]string{"Hidden"})

	req := httptest.NewRequest("GET", "/api/resolve-hops?hops=FF11,ff,ee1a,ee,dd1a,b1b2,0000,ff11223344", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	var got ResolveHopsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		hop, name, confidence string
		candidates            int
	}{
		{"FF11", "Unique", "unique_prefix", 1},
		{"ff11223344", "Unique", "unique_prefix", 1},
		{"ff", "", "ambiguous", 1}, // below pathTrust
		{"ee1a", "E1", "unique_prefix", 1},
		{"ee", "", "ambiguous", 2},
		{"dd1a", "", "ambiguous", 1},
		{"b1b2", "", "ambiguous", 1}, // the other one has a hidden name
		{"0000", "", "no_match", 0},
	} {
		hr := got.Resolved[tc.hop]
		if hr == nil {
			t.Errorf("%s: missing", tc.hop)
			continue
		}
		name := ""
		if hr.Name != nil {
			name = *hr.Name
		}
		if name != tc.name || (hr.Pubkey != "") != (tc.name != "") || hr.Confidence != tc.confidence ||
			hr.Ambiguous != (tc.confidence == "ambiguous") || len(hr.Candidates) != tc.candidates {
			t.Errorf("%s: %+v name %q, want %+v", tc.hop, *hr, name, tc)
		}
		for _, c := range hr.Candidates {
			if c.Lat == nil || *c.Lat != 37 || c.Name == "Hidden one" {
				t.Errorf("%s: candidate %+v", tc.hop, c)
			}
		}
	}
}

// ─── Helpers used only in this test file ───────────────────────────────────────
