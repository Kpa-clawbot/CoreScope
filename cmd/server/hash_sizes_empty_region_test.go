package main

import (
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestHashSizesRegionWithoutObservers(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	now := time.Now().UTC()
	old := now.Add(-72 * time.Hour)
	const pk = "aabbccdd11223344"
	mustExec(t, db, `INSERT INTO observers (id, iata) VALUES ('west', 'SJC'), ('north', 'PDX'), ('quiet', 'QQQ')`)
	mustExec(t, db, `INSERT INTO nodes (public_key, name, role) VALUES (?, 'Relay', 'repeater')`, pk)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
		VALUES (1, '1141ccddeeff', 'west', ?, 1, 4, json_object('pubKey', ?)),
		       (2, '0501aabbcc', 'north', ?, 1, 1, NULL)`, old.Format(time.RFC3339), pk, now.Format(time.RFC3339))
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
		VALUES (1, 1, '["ccdd"]', ?), (2, 2, '["aa"]', ?)`, old.Unix(), now.Unix())
	srv := NewServer(db, &Config{}, NewHub())
	srv.store = NewPacketStore(db, nil)
	if err := srv.store.Load(); err != nil {
		t.Fatal(err)
	}
	if !srv.store.WaitIndexesReady(5 * time.Second) {
		t.Fatal("store indexes did not finish loading")
	}

	type response struct {
		HashSizeAnalyticsResponse
		DistributionByRepeaters map[string]int      `json:"distributionByRepeaters"`
		AttributionMethod       string              `json:"attributionMethod"`
		MultiByteCapability     []MultiByteCapEntry `json:"multiByteCapability"`
	}
	query := func(q string, total int) response {
		t.Helper()
		var got response
		getJSON(t, http.HandlerFunc(srv.handleAnalyticsHashSizes), "/api/analytics/hash-sizes?region="+q, &got)
		if got.Total != total {
			t.Errorf("region=%s: total = %d, want %d", q, got.Total, total)
		}
		return got
	}
	global := query("", 2)
	if len(global.MultiByteCapability) != 1 || global.MultiByteCapability[0].PublicKey != pk || global.MultiByteCapability[0].Status != "confirmed" {
		t.Fatalf("expected a confirmed global adopter, got %+v", global.MultiByteCapability)
	}
	for _, region := range []string{"All", ",+all+,", "+,+"} {
		query(region, 2)
	}
	query("All,XXX,sJc", 1)

	zero := map[string]int{"1": 0, "2": 0, "3": 0}
	empty := response{
		HashSizeAnalyticsResponse: HashSizeAnalyticsResponse{
			Distribution: zero, Hourly: []HashSizeHourly{}, TopHops: []HashSizeHop{}, MultiByteNodes: []MultiByteNode{},
		},
		DistributionByRepeaters: zero,
		AttributionMethod:       "observer",
		MultiByteCapability:     global.MultiByteCapability,
	}
	checkEmpty := func(q string) {
		t.Helper()
		if got := query(q, 0); !reflect.DeepEqual(got, empty) {
			t.Errorf("region=%s: expected empty regional statistics and global capability, got %#v", q, got)
		}
	}
	checkEmpty("XXX,QQQ")
	entries := len(srv.store.hashCache)
	for _, q := range []string{"XXX", "XXX", "XXX,YYY", "ZZZ&window=24h"} {
		checkEmpty(q)
	}
	if n := len(srv.store.hashCache); n != entries {
		t.Errorf("unmatched regions grew the hash cache from %d to %d entries", entries, n)
	}

	// SJC's only advert predates the window. Its repeater still counts.
	query("SJC", 1)
	west := query("SJC&window=24h", 0)
	if west.DistributionByRepeaters["2"] != 1 || len(west.MultiByteNodes) != 1 || west.MultiByteNodes[0].Pubkey != pk ||
		!reflect.DeepEqual(west.MultiByteCapability, global.MultiByteCapability) {
		t.Errorf("expected SJC's all-time repeater and global capability, got %+v", west)
	}
	query("SJC,PDX", 2)
	query("SJC,PDX&window=24h", 1)

	// Observer membership can change before the cached analytics expire.
	mustExec(t, db, `UPDATE observers SET iata = 'NEW' WHERE id = 'west'`)
	srv.store.refreshRegionObs()
	checkEmpty("SJC")
	checkEmpty("SJC&window=24h")
	query("SJC,PDX", 1)
	query("+sJc+,PDX", 1)
	if got := query("SJC,PDX&window=24h", 1); !reflect.DeepEqual(got, query("PDX&window=24h", 1)) {
		t.Errorf("mixed region retained stale repeater statistics: %+v", got)
	}
	query("NEW", 1)
}

func TestHashSizesRegionRefreshChangesRepeaterHome(t *testing.T) {
	store := newRegionTestStore(t, map[string]string{"north": "SEA", "south": "SJC", "other": "YVR"})
	defer store.db.Close()
	const pk = "ccdd112233445566"
	mustExec(t, store.db, `INSERT INTO nodes (public_key, name, role) VALUES (?, 'Relay', 'repeater')`, pk)
	direct := mkHomeRegionAdvert(1, pk, homeZeroHopDirect, "north", "south", "other")
	for _, obs := range direct.Observations {
		obs.PathJSON = "[]"
		obs.relayHopHexLen, obs.reception = observedFrameEvidence(direct.RawHex, obs.PathJSON, "rx")
	}
	relayed := mkPathAdvert(2, pk, map[string]string{"north": `["AABB"]`})
	relayed.PathJSON = relayed.Observations[0].PathJSON
	addToStore(store, direct, relayed)

	check := func(region string, want int) {
		t.Helper()
		got := store.GetAnalyticsHashSizes(region, "")
		nodes := got["multiByteNodes"].([]map[string]any)
		repeaters := got["distributionByRepeaters"].(map[string]int)["2"]
		if got["total"] != 1 || len(nodes) != want || repeaters != want {
			t.Errorf("%s: total=%v nodes=%v two-byte repeaters=%d, want one packet and %d repeaters", region, got["total"], nodes, repeaters, want)
		}
	}
	// SEA wins the three-way tie. Its observers stay the same when SJC wins 2–1.
	check("sea", 1)
	mustExec(t, store.db, `UPDATE observers SET iata = 'SJC' WHERE id = 'other'`)
	store.refreshRegionObs()
	check("SEA", 0)
}

func TestHashSizesRegionWithoutObserversKeepsSnapshotCapability(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	// This adopter only exists in the global snapshot.
	const pk = "ff00000000000001"
	caps := []MultiByteCapEntry{{PublicKey: pk, Status: "confirmed", Evidence: "advert", MaxHashSize: 3}}
	rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() any {
		return map[string]any{
			"total":               12,
			"multiByteNodes":      []map[string]any{{"pubkey": pk, "hashSize": 3}},
			"multiByteCapability": caps,
		}
	})
	rc.Start()
	defer rc.Stop()
	store.recompHashSizes = rc

	got := store.GetAnalyticsHashSizesWithWindow("ZZZ", "", TimeWindow{Since: "2026-01-01T00:00:00Z"})
	if got["total"] != 0 || !reflect.DeepEqual(got["multiByteCapability"], caps) {
		t.Errorf("expected empty regional counts with global capability, got %v", got)
	}
	if all := store.GetAnalyticsHashSizes("All", ""); all["total"] != 12 || !reflect.DeepEqual(all["multiByteCapability"], caps) {
		t.Errorf("All should still serve the global snapshot, got %v", all)
	}
}
