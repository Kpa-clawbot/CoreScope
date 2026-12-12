package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDebugAffinityEndpoint(t *testing.T) {
	now := time.Now()

	edge1 := newEdge("aaaa1111", "bbbb2222", "bb", 50, now)
	edge2 := newEdge("aaaa1111", "", "cc", 10, now)
	edge2.Ambiguous = true
	edge2.Candidates = []string{"cccc3333", "cccc4444"}

	graph := makeTestGraph(edge1, edge2)
	srv := makeTestServer(graph)
	srv.cfg = &Config{APIKey: "test-key", DebugAffinity: true}

	r, _ := http.NewRequest("GET", "/api/debug/affinity", nil)
	r.Header.Set("X-API-Key", "test-key")
	w := httptest.NewRecorder()
	srv.handleDebugAffinity(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var resp DebugAffinityResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}

	if len(resp.Edges) != 2 {
		t.Errorf("expected 2 edges, got %d", len(resp.Edges))
	}

	// Check stats shape
	if resp.Stats.TotalEdges != 2 {
		t.Errorf("expected 2 total edges in stats, got %d", resp.Stats.TotalEdges)
	}
	if resp.Stats.LastRebuild == "" {
		t.Error("expected lastRebuild to be set")
	}
	if resp.Stats.CacheAge == "" {
		t.Error("expected cacheAge to be set")
	}
}

func TestDebugAffinityPrefixFilter(t *testing.T) {
	now := time.Now()
	edge1 := newEdge("aaaa1111", "bbbb2222", "bb", 50, now)
	edge2 := newEdge("aaaa1111", "dddd3333", "dd", 30, now)

	graph := makeTestGraph(edge1, edge2)
	srv := makeTestServer(graph)
	srv.cfg = &Config{APIKey: "test-key"}

	r, _ := http.NewRequest("GET", "/api/debug/affinity?prefix=bb", nil)
	r.Header.Set("X-API-Key", "test-key")
	w := httptest.NewRecorder()
	srv.handleDebugAffinity(w, r)

	var resp DebugAffinityResponse
	json.NewDecoder(w.Body).Decode(&resp)

	if len(resp.Edges) != 1 {
		t.Errorf("expected 1 edge with prefix filter, got %d", len(resp.Edges))
	}
}

func TestDebugAffinityNodeFilter(t *testing.T) {
	now := time.Now()
	edge1 := newEdge("aaaa1111", "bbbb2222", "bb", 50, now)
	edge2 := newEdge("cccc3333", "dddd4444", "dd", 30, now)

	graph := makeTestGraph(edge1, edge2)
	srv := makeTestServer(graph)
	srv.cfg = &Config{APIKey: "test-key"}

	r, _ := http.NewRequest("GET", "/api/debug/affinity?node=aaaa1111", nil)
	r.Header.Set("X-API-Key", "test-key")
	w := httptest.NewRecorder()
	srv.handleDebugAffinity(w, r)

	var resp DebugAffinityResponse
	json.NewDecoder(w.Body).Decode(&resp)

	if len(resp.Edges) != 1 {
		t.Errorf("expected 1 edge with node filter, got %d", len(resp.Edges))
	}
}

func TestDebugAffinityRequiresAuth(t *testing.T) {
	graph := makeTestGraph()
	srv := makeTestServer(graph)
	srv.cfg = &Config{APIKey: "secret"}

	r, _ := http.NewRequest("GET", "/api/debug/affinity", nil)
	r.Header.Set("X-API-Key", "wrong-key")
	w := httptest.NewRecorder()

	// Use the requireAPIKey middleware
	handler := srv.requireAPIKey(http.HandlerFunc(srv.handleDebugAffinity))
	handler.ServeHTTP(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestColdStartCoverage(t *testing.T) {
	edges := []*NeighborEdge{
		{Prefix: "aa", Count: 5},
		{Prefix: "bb", Count: 3},
		{Prefix: "cc", Count: 1}, // below threshold
	}

	srv := &Server{cfg: &Config{}}
	coverage := srv.computeColdStartCoverage(edges)

	// 2 out of 3 prefixes have >=3 observations = 66.7%
	if coverage < 66.0 || coverage > 67.0 {
		t.Errorf("expected ~66.7%% coverage, got %.1f%%", coverage)
	}
}

func TestDebugResponseShape(t *testing.T) {
	edge := newEdge("aaaa1111", "bbbb2222", "bb", 50, time.Now())

	graph := makeTestGraph(edge)
	srv := makeTestServer(graph)
	srv.cfg = &Config{APIKey: "test-key"}

	r, _ := http.NewRequest("GET", "/api/debug/affinity", nil)
	r.Header.Set("X-API-Key", "test-key")
	w := httptest.NewRecorder()
	srv.handleDebugAffinity(w, r)

	var resp map[string]interface{}
	json.NewDecoder(w.Body).Decode(&resp)

	// Verify top-level keys
	for _, key := range []string{"edges", "resolutions", "stats"} {
		if _, ok := resp[key]; !ok {
			t.Errorf("missing top-level key: %s", key)
		}
	}

	stats := resp["stats"].(map[string]interface{})
	for _, key := range []string{"totalEdges", "totalNodes", "resolvedCount", "ambiguousCount", "unresolvedCount", "avgConfidence", "coldStartCoverage", "cacheAge", "lastRebuild"} {
		if _, ok := stats[key]; !ok {
			t.Errorf("missing stats key: %s", key)
		}
	}
}
