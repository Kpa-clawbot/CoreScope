package main

import (
	"net/http/httptest"
	"testing"
	"time"
)

// region=All selects the whole network on every endpoint whose handler passes
// the parameter on, and a list that names a region keeps it (#770, #2630).
func TestRegionParamAll(t *testing.T) {
	srv, router := setupTestServer(t)
	// Subpath detail needs a path of 2-byte hops that each name a relay.
	mustExecDB(t, srv.db, `UPDATE observations SET path_json = '["aabb","1122"]' WHERE transmission_id = 2`)
	srv.store = NewPacketStore(srv.db, nil)
	if err := srv.store.Load(); err != nil {
		t.Fatal(err)
	}
	if !srv.store.WaitIndexesReady(5 * time.Second) {
		t.Fatal("background indexes never became ready")
	}
	get := func(url string) string {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", url, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, url := range []string{
		"/api/packets?limit=50",
		"/api/packets?limit=50&groupByHash=true",
		"/api/analytics/topology?area=",
		"/api/analytics/distance?area=",
		"/api/analytics/subpaths?minLen=2",
		"/api/analytics/subpaths-bulk?groups=2-2:50",
		"/api/analytics/subpath-detail?hops=aabb,1122",
	} {
		all, none, sjc := get(url), get(url+"&region=XXX"), get(url+"&region=SJC")
		if all == none || sjc == none {
			t.Errorf("%s: the fixture cannot tell a region without observers apart", url)
		}
		for _, region := range []string{"All", "all", "%20ALL%20,"} {
			if got := get(url + "&region=" + region); got != all {
				t.Errorf("%s&region=%s: %s, want the whole network", url, region, got)
			}
		}
		if got := get(url + "&region=All,sjc"); got != sjc {
			t.Errorf("%s&region=All,sjc: %s, want %s", url, got, sjc)
		}
	}
}
