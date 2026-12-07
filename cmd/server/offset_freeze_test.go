package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A negative ?offset= used to panic inside the packet store while s.mu was
// read-locked and never released: the next ingest write then blocked and every
// later request queued behind it, so one anonymous GET froze the server until a
// restart. Each request must answer normally and a write lock must still be
// obtainable afterwards.
func TestNegativeOffsetDoesNotFreezeStore(t *testing.T) {
	srv, router := setupTestServer(t)
	for _, u := range []string{
		"/api/packets?offset=-1",
		"/api/packets?offset=-1&order=asc",
		"/api/packets?offset=-999999",
		"/api/packets?offset=-1&groupByHash=true",
		"/api/packets?nodes=aabbccdd11223344,eeff00112233aabb&offset=-1",
		"/api/packets?nodes=aabbccdd11223344,eeff00112233aabb&offset=-1&order=asc",
		"/api/nodes?offset=-1",
		"/api/channels/%23test/messages?offset=-1",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", u, nil))
		if w.Code >= 500 {
			t.Errorf("%s: status %d", u, w.Code)
		}
	}

	locked := make(chan struct{})
	go func() {
		srv.store.mu.Lock()
		srv.store.mu.Unlock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		t.Fatal("packet store lock still held after negative-offset requests")
	}

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/packets?limit=5", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("follow-up /api/packets: status %d", w.Code)
	}
}

func TestQueryOffsetNeverNegative(t *testing.T) {
	for in, want := range map[string]int{"": 0, "-1": 0, "-5000": 0, "abc": 0, "0": 0, "7": 7} {
		r := httptest.NewRequest("GET", "/x?offset="+in, nil)
		if got := queryOffset(r); got != want {
			t.Errorf("offset=%q: got %d, want %d", in, got, want)
		}
	}
}
