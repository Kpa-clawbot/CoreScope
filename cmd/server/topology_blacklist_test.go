package main

import (
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
)

// storeShapedTopology mirrors what computeAnalyticsTopology returns:
// []map[string]interface{} lists and map-shaped reach rings.
func storeShapedTopology() map[string]interface{} {
	return map[string]interface{}{
		"topRepeaters": []map[string]interface{}{{"hop": "ba", "pubkey": "bad1", "name": "x"}, {"hop": "aa", "pubkey": "aa01", "name": "keep"}},
		"topPairs": []map[string]interface{}{
			{"pubkeyA": "aa01", "pubkeyB": "bad1", "nameA": "keep", "nameB": "x"},
			{"pubkeyA": "aa01", "pubkeyB": "aa02", "nameA": "keep", "nameB": "Hidden-1"},
			{"pubkeyA": "aa01", "pubkeyB": "aa03", "nameA": "keep", "nameB": "ok"},
		},
		"bestPathList":  []map[string]interface{}{{"pubkey": "bad1"}, {"pubkey": "aa02", "name": "ok"}},
		"multiObsNodes": []map[string]interface{}{{"pubkey": "bad1"}, {"pubkey": "aa01", "name": "keep"}},
		"perObserverReach": map[string]interface{}{
			"obs1": map[string]interface{}{"observer_name": "o", "rings": []map[string]interface{}{
				{"hops": 1, "nodes": []map[string]interface{}{{"pubkey": "bad1"}, {"pubkey": "aa01", "name": "keep"}}},
			}},
		},
	}
}

func reachNodes(m map[string]interface{}) []map[string]interface{} {
	obs := m["perObserverReach"].(map[string]interface{})["obs1"].(map[string]interface{})
	return obs["rings"].([]map[string]interface{})[0]["nodes"].([]map[string]interface{})
}

func TestFilterBlacklistedFromTopologyStoreShapes(t *testing.T) {
	s := &Server{cfg: &Config{NodeBlacklist: []string{"bad1"}, HiddenNamePrefixes: []string{"Hidden"}}}
	src := storeShapedTopology()

	out := s.filterBlacklistedFromTopology(src)

	for key, want := range map[string]int{"topRepeaters": 1, "topPairs": 1, "bestPathList": 1, "multiObsNodes": 1} {
		if got := len(out[key].([]map[string]interface{})); got != want {
			t.Errorf("filtered %s = %d entries, want %d", key, got, want)
		}
	}
	if got := len(reachNodes(out)); got != 1 {
		t.Errorf("filtered reach ring nodes = %d, want 1", got)
	}

	// data is the shared snapshot: it must keep every entry.
	for key, want := range map[string]int{"topRepeaters": 2, "topPairs": 3, "bestPathList": 2, "multiObsNodes": 2} {
		if got := len(src[key].([]map[string]interface{})); got != want {
			t.Errorf("source %s changed to %d entries, want %d", key, got, want)
		}
	}
	if got := len(reachNodes(src)); got != 2 {
		t.Errorf("source reach ring nodes changed to %d, want 2", got)
	}
}

// Run with -race: concurrent requests filtering the same snapshot must not
// write to it.
func TestFilterBlacklistedFromTopologyConcurrent(t *testing.T) {
	s := &Server{cfg: &Config{NodeBlacklist: []string{"bad1"}}}
	src := storeShapedTopology()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = s.filterBlacklistedFromTopology(src)
				_ = reachNodes(src)
			}
		}()
	}
	wg.Wait()
}

// End to end: a node that appears in the topology is absent from the response
// once it is blacklisted. The store holds one flood path of certain hops; the
// shared seed data has none, so it names no repeater.
func TestAnalyticsTopologyOmitsBlacklistedNode(t *testing.T) {
	srv, router := setupTestServer(t)
	srv.store = topologyStoreWith(t, [][3]interface{}{{1, 2, `["0735","99aa"]`}})
	get := func() map[string]interface{} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/topology", nil))
		if w.Code != 200 {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	var target string
	for _, r := range get()["topRepeaters"].([]interface{}) {
		if pk, ok := r.(map[string]interface{})["pubkey"].(string); ok && pk != "" {
			target = pk
			break
		}
	}
	if target == "" {
		t.Fatal("topology has no resolved repeater to blacklist")
	}

	// A fresh Config, not a copy: Config holds atomic.Pointer caches (no copy).
	srv.cfg = &Config{Port: 3000, NodeBlacklist: []string{target}}
	for _, r := range get()["topRepeaters"].([]interface{}) {
		if pk, _ := r.(map[string]interface{})["pubkey"].(string); pk == target {
			t.Errorf("blacklisted %s still in topRepeaters", target)
		}
	}
}
