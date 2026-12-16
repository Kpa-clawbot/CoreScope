package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestChannelsRegionWithoutObservers(t *testing.T) {
	srv, router := setupTestServer(t)
	query := func(q string, want int) map[string]any {
		t.Helper()
		var got map[string]any
		getJSON(t, router, "/api/analytics/channels?"+q, &got)
		if n := got["activeChannels"]; n != float64(want) {
			t.Errorf("%q: got %v active channels, want %d", q, n, want)
		}
		return got
	}

	query("", 1)
	query("region=All", 1)
	query("region=,+,", 1)
	query("region=All,XXX,sJc", 1)
	query("region=All,XXX,sFo", 0)
	empty := query("region=SFO", 0)
	entries := len(srv.store.chanCache)
	for _, q := range []string{"region=XXX", "region=XXX", "region=XXX,YYY", "region=ZZZ&window=7d"} {
		if got := query(q, 0); !reflect.DeepEqual(got, empty) {
			t.Errorf("%q: expected the same channel payload as a quiet observer", q)
		}
	}
	if n := len(srv.store.chanCache); n != entries {
		t.Errorf("unmatched regions grew the channel cache from %d to %d entries", entries, n)
	}

	query("region=SJC", 1)
	query("region=SJC,SFO", 1)
	mustExecDB(t, srv.db, "UPDATE observers SET iata = 'NEW' WHERE iata = 'SJC'")
	srv.store.refreshRegionObs()
	query("region=SJC", 0)
	query("region=All,sjc,sfo", 0)
	query("region=SJC,SFO", 0)
	query("region=NEW", 1)
}

func TestChannelsAllKeepsDefaultWarmup(t *testing.T) {
	srv, router := setupTestServer(t)
	block := make(chan struct{})
	defer close(block)
	srv.store.installWarmupBlocker_1659(block)
	for _, q := range []string{"region=,+ALL+,", "region=,+,"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/channels?"+q, nil))
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
			t.Errorf("%q: expected 503 with Retry-After 5, got %d with Retry-After %q", q, w.Code, w.Header().Get("Retry-After"))
		}
	}
}
