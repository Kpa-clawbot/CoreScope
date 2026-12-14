package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// One recent report for every 30 retained, interleaved with older traffic.
func observerWindowServer(n int) *Server {
	s := newStoreForAnalyticsTest()
	obs := make([]*StoreObs, n)
	now := time.Now().UTC().Truncate(time.Hour)
	pt := 4
	for i := range obs {
		ts := now.Add(-time.Duration(i%30) * 24 * time.Hour)
		obs[i] = buildObsForTest(i, ts, nil, "[]")
		s.byTxID[i] = &StoreTx{ID: i, Hash: "sample", PayloadType: &pt}
	}
	s.byObserver = map[string][]*StoreObs{"station": obs}
	return &Server{store: s}
}

func observerWindowResponse(srv *Server, days string) []byte {
	req := httptest.NewRequest("GET", "/api/observers/station/analytics?days="+days, nil)
	req = mux.SetURLVars(req, map[string]string{"id": "station"})
	w := httptest.NewRecorder()
	srv.handleObserverAnalytics(w, req)
	return w.Body.Bytes()
}

func TestObserverWindowSnapshot(t *testing.T) {
	srv := observerWindowServer(3)
	now := time.Now().UTC()
	// An old observation arrives before an in-window copy of the same TX.
	// The offset timestamp cannot be represented by the UTC cache.
	srv.store.byObserver["station"] = []*StoreObs{
		buildObsForTest(1, now.Add(-48*time.Hour), nil, "[]"),
		{TransmissionID: 2, Timestamp: "invalid"},
		{TransmissionID: 1, Timestamp: now.Format(time.RFC3339Nano)},
		{TransmissionID: 0, Timestamp: now.Add(-time.Hour).In(time.FixedZone("offset", 3600)).Format(time.RFC3339Nano)},
	}
	cold := observerWindowResponse(srv, "1")
	warm := observerWindowResponse(srv, "1")
	var got ObserverAnalyticsResponse
	if err := json.Unmarshal(cold, &got); err != nil {
		t.Fatal(err)
	}
	if got.PacketTypes["4"] != 2 || len(got.RecentPackets) != 2 || !bytes.Equal(cold, warm) {
		t.Fatalf("expected two matching reports on both reads, cold %s, warm %s", cold, warm)
	}
}

func TestObserverWindowSkipsExpiredCopies(t *testing.T) {
	// Compare identical responses with and without a large expired tail.
	const extra = 1024
	srv := observerWindowServer(extra + 1)
	all := srv.store.byObserver["station"]
	old := time.Now().UTC().Add(-48 * time.Hour)
	for i := 1; i < len(all); i++ {
		all[i] = buildObsForTest(i, old, nil, "[]")
	}
	measure := func() float64 {
		return testing.AllocsPerRun(5, func() { observerWindowResponse(srv, "1") })
	}
	full := measure()
	srv.store.byObserver["station"] = all[:1]
	base := measure()
	// Allow for slice, map and HTTP overhead, but no per-expired-TX copy.
	if full-base > extra/4 {
		t.Fatalf("%d expired observations added %.0f allocations", extra, full-base)
	}
}

func BenchmarkObserverWindow(b *testing.B) {
	srv := observerWindowServer(30000)
	for _, days := range []string{"1", "30"} {
		b.Run(days+"d", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				observerWindowResponse(srv, days)
			}
		})
	}
}
