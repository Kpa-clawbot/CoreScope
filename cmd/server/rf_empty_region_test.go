package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestRFRegionWithoutObservers(t *testing.T) {
	srv, router := setupTestServer(t)
	// A real region with one observer but no reports defines the empty wire shape.
	mustExecDB(t, srv.db, "INSERT INTO observers (id, iata) VALUES ('quiet', 'QQQ')")
	query := func(q string, reports int) any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/rf?"+q, nil))
		var got any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%q: expected RF response, got %d: %s", q, w.Code, w.Body)
		}
		if n := got.(map[string]any)["totalAllPackets"]; n != float64(reports) {
			t.Errorf("%q: got %v reports, want %d", q, n, reports)
		}
		return got
	}
	query("", 4)
	query("region=All", 4)
	query("region=,+all+,", 4)
	query("region=All,XXX,sJc", 3)
	empty := query("region=QQQ", 0)
	entries := len(srv.store.rfCache)
	for _, q := range []string{"region=XXX", "region=XXX", "region=XXX,YYY", "region=ZZZ&window=24h"} {
		if got := query(q, 0); !reflect.DeepEqual(got, empty) {
			t.Errorf("%q: expected the same RF payload as a quiet observer", q)
		}
	}
	if n := len(srv.store.rfCache); n != entries {
		t.Errorf("unmatched regions grew the RF cache from %d to %d entries", entries, n)
	}

	// A refreshed selection must take precedence over an old RF cache hit.
	query("region=SJC", 3)
	mustExecDB(t, srv.db, "UPDATE observers SET iata = 'NEW' WHERE iata = 'SJC'")
	srv.store.refreshRegionObs()
	query("region=SJC", 0)
	query("region=NEW", 3)
}

func TestRFAllKeepsDefaultWarmup(t *testing.T) {
	srv, router := setupTestServer(t)
	block := make(chan struct{})
	defer close(block)
	srv.store.installWarmupBlocker_1659(block)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/rf?region=,+ALL+,", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Errorf("All should wait for the global RF snapshot, got %d", w.Code)
	}
}
