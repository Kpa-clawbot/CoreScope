package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// End-to-end guard for the reported bug: a 433 MHz repeater listed 13
// observers on its detail page, twelve of which run on 868 MHz only and
// cannot physically have heard it. They were credited because the node's
// one-byte pubkey prefix collides with ten other repeaters and
// resolveWithContext picks a winner instead of abstaining.
//
// /api/nodes/{pk}/health must now report only observers that received the
// node's own transmission off the air, and count the rest separately.
func TestNodeHealth_RelayedObserverIsNotHeardBy(t *testing.T) {
	srv, router := setupTestServer(t)
	const nodePubkey = "aabbccdd11223344" // seeded by seedTestData
	now := time.Now().UTC().Format(time.RFC3339)

	routeFlood := RouteFlood
	payload := PayloadTXT_MSG
	snr := 3.0
	rssi := -110.0

	// A long flood path that merely passes through the node. The observer
	// at the far end saw the packet; it never heard this node.
	relayed := &StoreTx{
		Hash:             "directrf-relayed",
		FirstSeen:        now,
		RouteType:        &routeFlood,
		PayloadType:      &payload,
		SNR:              &snr,
		RSSI:             &rssi,
		ObservationCount: 1,
		ObserverID:       "farawayobserver",
		ObserverName:     "FarAway",
		Observations: []*StoreObs{{
			ObserverID:   "farawayobserver",
			ObserverName: "FarAway",
			PathJSON:     `["AABB","1234","5678"]`,
			SNR:          &snr,
			RSSI:         &rssi,
		}},
	}

	srv.store.mu.Lock()
	if srv.store.byNode == nil {
		srv.store.byNode = make(map[string][]*StoreTx)
	}
	srv.store.byNode[nodePubkey] = append(srv.store.byNode[nodePubkey], relayed)
	srv.store.packets = append(srv.store.packets, relayed)
	srv.store.mu.Unlock()
	srv.store.publishDirectHeard(srv.store.computeDirectHeard())

	req := httptest.NewRequest(http.MethodGet, "/api/nodes/"+nodePubkey+"/health", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body: %s)", w.Code, w.Body.String())
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("json: %v", err)
	}

	obs, _ := body["observers"].([]interface{})
	for _, raw := range obs {
		row, ok := raw.(map[string]interface{})
		if ok && row["observer_id"] == "farawayobserver" {
			t.Fatalf("an observer that only saw relayed traffic was listed as having heard the node: %v", row)
		}
	}

	relayCount, ok := body["relayObserverCount"].(float64)
	if !ok {
		t.Fatalf("relayObserverCount missing or not a number: %T %v",
			body["relayObserverCount"], body["relayObserverCount"])
	}
	if relayCount < 1 {
		t.Fatalf("relayObserverCount = %v, want at least 1 (the relayed observer must still be counted)", relayCount)
	}
}

func TestNodeHealth_RelayObserverCountUsesReceptions(t *testing.T) {
	const pk = "aabbccdd11223344" // seeded repeater
	type health struct {
		PublicKey          string `json:"public_key"`
		RelayObserverCount int
		Observers          []HealthObserverRow
		Stats              struct{ TotalTransmissions, TotalObservations int }
	}

	// The longest path makes the TX report the display copy.
	txReport := &StoreObs{ObserverID: "sender", Direction: "tx", PathJSON: `["AABB","1234","5678"]`}
	otherBranch := &StoreObs{ObserverID: "other", Direction: "rx", PathJSON: `["1234","5678"]`}
	for _, tc := range []struct {
		name                  string
		decoded               string
		obs                   []*StoreObs
		wantRelay, wantDirect int
	}{
		{"tx only", "", []*StoreObs{txReport}, 0, 0},
		{"relay only on tx branch", "", []*StoreObs{txReport, otherBranch}, 0, 0},
		{"payload destination on all branches", `{"destPubKey":"` + pk + `"}`, []*StoreObs{
			txReport, otherBranch,
			{ObserverID: "receiver", Direction: "rx", PathJSON: `["AABB","1234"]`},
		}, 2, 0},
		{"mixed", "", []*StoreObs{
			txReport,
			{ObserverID: "receiver", Direction: "rx", PathJSON: `["AABB","1234"]`},
			{ObserverID: "receiver", Direction: "rx", PathJSON: `["AABB","5678"]`},
			{ObserverID: "legacy", PathJSON: `["AABB","1234"]`},
			{ObserverID: "direct", Direction: "rx", PathJSON: `["AABB"]`},
			{ObserverID: "direct", Direction: "rx", PathJSON: `["AABB","1234"]`},
			{ObserverID: pk, Direction: "rx", PathJSON: `["AABB","1234"]`},
		}, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, router := setupTestServer(t)
			tx := dhTx(RouteFlood, PayloadTXT_MSG, tc.decoded)
			tx.Hash, tx.FirstSeen = "relay-receptions", time.Now().UTC().Format(time.RFC3339)
			tx.Observations, tx.ObservationCount = tc.obs, len(tc.obs)
			pickBestObservation(tx)
			srv.store.mu.Lock()
			srv.store.packets = []*StoreTx{tx}
			srv.store.byNode[pk] = srv.store.packets
			srv.store.mu.Unlock()
			srv.store.publishDirectHeard(srv.store.computeDirectHeard())

			check := func(endpoint string, got health) {
				t.Helper()
				if got.RelayObserverCount != tc.wantRelay {
					t.Errorf("%s relayObserverCount = %d, want %d", endpoint, got.RelayObserverCount, tc.wantRelay)
				}
				if len(got.Observers) != tc.wantDirect || (tc.wantDirect == 1 && got.Observers[0].ObserverID != "direct") {
					t.Errorf("%s unexpected direct listeners: %+v", endpoint, got.Observers)
				}
				if got.Stats.TotalTransmissions != 1 || got.Stats.TotalObservations != len(tc.obs) {
					t.Errorf("%s stats = %+v, want 1 transmission and %d observations", endpoint, got.Stats, len(tc.obs))
				}
			}
			var detail health
			getJSON(t, router, "/api/nodes/"+pk+"/health", &detail)
			check("health", detail)
			var bulk []health
			getJSON(t, router, "/api/nodes/bulk-health", &bulk)
			for _, row := range bulk {
				if row.PublicKey == pk {
					check("bulk-health", row)
					return
				}
			}
			t.Fatalf("bulk-health missing node %s", pk)
		})
	}
}

func TestNodeHealth_DisplayOnlyReceiver(t *testing.T) {
	srv, _ := setupTestServer(t)
	const pk = "aabbccdd11223344" // seeded repeater
	for _, tc := range []struct {
		id, direction string
		want          int
	}{
		{"display", "tx", 0},
		{"display", "rx", 1},
		{"display", "", 1},
		{"", "rx", 0},
	} {
		srv.store.mu.Lock()
		srv.store.byNode[pk] = []*StoreTx{{ObserverID: tc.id, Direction: tc.direction}}
		srv.store.mu.Unlock()
		health, err := srv.store.GetNodeHealth(pk)
		if err != nil {
			t.Fatal(err)
		}
		if got := health["relayObserverCount"]; got != tc.want {
			t.Errorf("display observer %q direction %q relayObserverCount = %v, want %d", tc.id, tc.direction, got, tc.want)
		}
	}
}

// The node-level stats.avgSnr on /health and /bulk-health must come from
// direct receptions only. A relayed copy carries the SNR of whichever node
// last transmitted it, so adding one with an extreme SNR must not move the
// number.
func TestNodeHealth_AvgSnrIgnoresRelayedCopies(t *testing.T) {
	srv, router := setupTestServer(t)
	const nodePubkey = "aabbccdd11223344" // seeded by seedTestData
	srv.store.publishDirectHeard(srv.store.computeDirectHeard())

	avgSnr := func(url string, pick func(map[string]interface{}) map[string]interface{}) interface{} {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d (body: %s)", url, w.Code, w.Body.String())
		}
		var body interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: json: %v", url, err)
		}
		var node map[string]interface{}
		switch b := body.(type) {
		case map[string]interface{}:
			node = b
		case []interface{}:
			for _, raw := range b {
				if m, ok := raw.(map[string]interface{}); ok && m["public_key"] == nodePubkey {
					node = m
				}
			}
		}
		if node == nil {
			t.Fatalf("%s: node %s missing from response", url, nodePubkey)
		}
		stats, _ := pick(node)["stats"].(map[string]interface{})
		if stats == nil {
			t.Fatalf("%s: stats missing", url)
		}
		return stats["avgSnr"]
	}
	self := func(m map[string]interface{}) map[string]interface{} { return m }
	healthURL := "/api/nodes/" + nodePubkey + "/health"
	bulkURL := "/api/nodes/bulk-health?limit=500"

	beforeHealth := avgSnr(healthURL, self)
	beforeBulk := avgSnr(bulkURL, self)

	now := time.Now().UTC().Format(time.RFC3339)
	routeFlood := RouteFlood
	payload := PayloadTXT_MSG
	snr := -99.0
	relayed := &StoreTx{
		Hash: "directrf-avgsnr-relayed", FirstSeen: now,
		RouteType: &routeFlood, PayloadType: &payload, SNR: &snr,
		ObservationCount: 1, ObserverID: "farawayobserver", ObserverName: "FarAway",
		Observations: []*StoreObs{{
			ObserverID: "farawayobserver", ObserverName: "FarAway",
			PathJSON: `["AABB","1234","5678"]`, SNR: &snr,
		}},
	}
	srv.store.mu.Lock()
	if srv.store.byNode == nil {
		srv.store.byNode = make(map[string][]*StoreTx)
	}
	srv.store.byNode[nodePubkey] = append(srv.store.byNode[nodePubkey], relayed)
	srv.store.packets = append(srv.store.packets, relayed)
	srv.store.mu.Unlock()
	srv.store.publishDirectHeard(srv.store.computeDirectHeard())

	if got := avgSnr(healthURL, self); got != beforeHealth {
		t.Fatalf("/health avgSnr moved from %v to %v after a relayed copy", beforeHealth, got)
	}
	if got := avgSnr(bulkURL, self); got != beforeBulk {
		t.Fatalf("/bulk-health avgSnr moved from %v to %v after a relayed copy", beforeBulk, got)
	}
}

// The walk runs over every observation in the store on each recompute pass.
// The reference deployment holds 2.9M of them; this pins that a full pass
// stays well inside one recompute interval.
func BenchmarkBuildDirectHeardIndex(b *testing.B) {
	const (
		txCount  = 60000
		perTx    = 50 // 3M observations total
		hopCount = 8
	)
	nodes := make([]nodeInfo, 0, 64)
	for i := 0; i < 64; i++ {
		nodes = append(nodes, nodeInfo{
			Role:      "repeater",
			PublicKey: string([]byte{hexDigit(i / 16), hexDigit(i % 16)}) + "00112233445566778899aabbccddeeff00112233445566778899aabbccddee",
		})
	}
	pm := buildPrefixMap(nodes)

	routeFlood := RouteFlood
	payload := PayloadTXT_MSG
	path := `["AABB","1234","5678","9ABC","DEF0","0011","2233","4455"]`
	packets := make([]*StoreTx, 0, txCount)
	for i := 0; i < txCount; i++ {
		obsList := make([]*StoreObs, 0, perTx)
		for j := 0; j < perTx; j++ {
			snr := float64((i+j)%40) - 20
			obsList = append(obsList, &StoreObs{ObserverID: "obs", PathJSON: path, SNR: &snr, Timestamp: benchObsTime(i*perTx + j)})
		}
		packets = append(packets, &StoreTx{
			RouteType:    &routeFlood,
			PayloadType:  &payload,
			Observations: obsList,
		})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = buildDirectHeardIndex(packets, pm)
	}
	_ = hopCount
}

// benchObsTime spreads benchmark observations over 7 days, one every 0.2 s.
func benchObsTime(i int) string {
	return time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * 200 * time.Millisecond).Format(time.RFC3339)
}

func hexDigit(v int) byte {
	if v < 10 {
		return byte('0' + v)
	}
	return byte('a' + v - 10)
}
