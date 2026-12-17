package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// addOldRelayedAdvert appends an advert from pk, relayed through hop
// (2-byte hash), first seen age ago.
func addOldRelayedAdvert(s *PacketStore, id int, pk, hop string, age time.Duration) {
	payloadType := PayloadADVERT
	tx := &StoreTx{
		ID:          id,
		RawHex:      "11" + "41" + hop + "aabb", // flood advert, 1 hop of 2 bytes
		Hash:        "win2731-" + hop,
		FirstSeen:   time.Now().UTC().Add(-age).Format("2006-01-02T15:04:05.000Z"),
		PayloadType: &payloadType,
		DecodedJSON: `{"name":"Win2731","pubKey":"` + pk + `"}`,
		PathJSON:    `["` + hop + `"]`,
	}
	s.mu.Lock()
	s.packets = append(s.packets, tx)
	s.byPayloadType[PayloadADVERT] = append(s.byPayloadType[PayloadADVERT], tx)
	s.mu.Unlock()
}

func hashSizesHasHop(res map[string]interface{}, hex string) bool {
	hops, _ := res["topHops"].([]map[string]interface{})
	for _, h := range hops {
		if h["hex"] == hex {
			return true
		}
	}
	return false
}

func hashSizesHasNode(res map[string]interface{}, pk string) bool {
	nodes, _ := res["multiByteNodes"].([]map[string]interface{})
	for _, n := range nodes {
		if n["pubkey"] == pk {
			return true
		}
	}
	return false
}

// #2731: the packet statistics (total, distribution, hourly, top hops) follow
// the time window; the per-node hash sizes still span all retained data.
func TestHashSizesPacketStatsFollowWindow(t *testing.T) {
	db := setupTestDB(t)
	seedTestData(t, db)
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load failed: %v", err)
	}
	store.WaitIndexesReady(5 * time.Second)

	day := TimeWindow{Since: time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339), Label: "24h"}
	baseAll := store.computeAnalyticsHashSizes("", "", TimeWindow{})
	baseDay := store.computeAnalyticsHashSizes("", "", day)

	pk := "c0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fec0fe"
	addOldRelayedAdvert(store, 9731, pk, "C0FE", 72*time.Hour)

	all := store.computeAnalyticsHashSizes("", "", TimeWindow{})
	if got, want := all["total"].(int), baseAll["total"].(int)+1; got != want {
		t.Fatalf("all data: total=%d, want %d", got, want)
	}
	if !hashSizesHasHop(all, "C0FE") {
		t.Fatal("all data: topHops lacks the 3-day-old hop")
	}

	res := store.computeAnalyticsHashSizes("", "", day)
	if got, want := res["total"].(int), baseDay["total"].(int); got != want {
		t.Errorf("24h: total=%d, want %d (a 3-day-old packet is outside the window)", got, want)
	}
	if got, want := res["distribution"].(map[string]int)["2"], baseDay["distribution"].(map[string]int)["2"]; got != want {
		t.Errorf("24h: distribution[2]=%d, want %d", got, want)
	}
	if hashSizesHasHop(res, "C0FE") {
		t.Error("24h: topHops lists a hop seen only 3 days ago")
	}
	old := time.Now().UTC().Add(-72 * time.Hour).Format("2006-01-02T15")
	hourly, _ := res["hourly"].([]map[string]interface{})
	for _, h := range hourly {
		if h["hour"] == old {
			t.Errorf("24h: hourly has the bucket %s from outside the window", old)
		}
	}
	if !hashSizesHasNode(res, pk) {
		t.Error("24h: multiByteNodes must still list the node: a node's hash size spans all data")
	}
}

// #2731: the endpoint reads ?window= and ?from=/?to=, alone and with a region.
func TestHashSizesEndpointWindowParam(t *testing.T) {
	srv, router := setupTestServer(t)
	addOldRelayedAdvert(srv.store, 9732, "c1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fec1fe", "C1FE", 72*time.Hour)

	get := func(q string) map[string]interface{} {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/hash-sizes"+q, nil))
		if w.Code != 200 {
			t.Fatalf("%s: status %d", q, w.Code)
		}
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return body
	}
	hasHop := func(body map[string]interface{}) bool {
		hops, _ := body["topHops"].([]interface{})
		for _, h := range hops {
			if m, ok := h.(map[string]interface{}); ok && m["hex"] == "C1FE" {
				return true
			}
		}
		return false
	}

	if !hasHop(get("?region=")) {
		t.Fatal("no window: topHops lacks the 3-day-old hop")
	}
	if hasHop(get("?window=24h")) {
		t.Error("window=24h: topHops lists a hop seen only 3 days ago")
	}
	if !hasHop(get("?window=7d")) {
		t.Error("window=7d: topHops lacks a hop seen 3 days ago")
	}
	rfc := func(age time.Duration) string { return time.Now().UTC().Add(-age).Format(time.RFC3339) }
	if !hasHop(get("?from=" + rfc(96*time.Hour) + "&to=" + rfc(48*time.Hour))) {
		t.Error("from=-96h&to=-48h: topHops lacks a hop seen 72h ago")
	}
	if hasHop(get("?to=" + rfc(96*time.Hour))) {
		t.Error("to=-96h: topHops lists a hop seen 72h ago")
	}
	// The relayed advert has no observation, so only the window can tell
	// these two region requests apart; each must get its own cache entry.
	srv.store.mu.Lock()
	srv.store.packets[len(srv.store.packets)-1].Observations = []*StoreObs{{ObserverID: "obs1"}}
	srv.store.mu.Unlock()
	if !hasHop(get("?region=SJC")) {
		t.Fatal("region=SJC: topHops lacks the hop its observer heard")
	}
	if hasHop(get("?region=SJC&window=24h")) {
		t.Error("region=SJC&window=24h: topHops lists a hop seen 3 days ago")
	}
}
