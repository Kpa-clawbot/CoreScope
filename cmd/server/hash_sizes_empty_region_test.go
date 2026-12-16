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
	const pk = "aabbccdd11223344"
	mustExec(t, db, `INSERT INTO observers (id, iata) VALUES ('west', 'SJC'), ('north', 'PDX'), ('quiet', 'QQQ')`)
	mustExec(t, db, `INSERT INTO nodes (public_key, name, role) VALUES (?, 'Relay', 'repeater')`, pk)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
		VALUES (1, '1141ccddeeff', 'west', ?1, 1, 4, json_object('pubKey', ?2)),
		       (2, '0501aabbcc', 'north', ?1, 1, 1, NULL)`, now.Format(time.RFC3339), pk)
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
		VALUES (1, 1, '["ccdd"]', ?1), (2, 2, '["aa"]', ?1)`, now.Unix())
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
	query := func(region string, total int) response {
		t.Helper()
		var got response
		getJSON(t, http.HandlerFunc(srv.handleAnalyticsHashSizes), "/api/analytics/hash-sizes?region="+region, &got)
		if got.Total != total {
			t.Errorf("region %q: total = %d, want %d", region, got.Total, total)
		}
		return got
	}
	global := query("", 2)
	if len(global.MultiByteCapability) != 1 || global.MultiByteCapability[0].PublicKey != pk || global.MultiByteCapability[0].Status != "confirmed" {
		t.Fatalf("expected a confirmed global adopter, got %+v", global.MultiByteCapability)
	}
	for _, region := range []string{"All", ",+all+,", "+,+"} {
		if !reflect.DeepEqual(query(region, 2), global) {
			t.Errorf("region %q: expected global hash sizes", region)
		}
	}
	query("All,XXX,sJc", 1)
	quiet := query("QQQ", 0)
	zero := map[string]int{"1": 0, "2": 0, "3": 0}
	if !reflect.DeepEqual(quiet.Distribution, zero) || !reflect.DeepEqual(quiet.DistributionByRepeaters, zero) {
		t.Fatalf("expected zero packet and repeater distributions, got %v and %v", quiet.Distribution, quiet.DistributionByRepeaters)
	}
	if quiet.Hourly == nil || len(quiet.Hourly) != 0 || quiet.TopHops == nil || len(quiet.TopHops) != 0 ||
		quiet.MultiByteNodes == nil || len(quiet.MultiByteNodes) != 0 {
		t.Fatalf("expected empty arrays for hourly, topHops and multiByteNodes, got %#v", quiet.HashSizeAnalyticsResponse)
	}
	if !reflect.DeepEqual(quiet.MultiByteCapability, global.MultiByteCapability) {
		t.Fatal("a quiet region lost global capability")
	}
	checkEmpty := func(region string) {
		t.Helper()
		if got := query(region, 0); !reflect.DeepEqual(got, quiet) {
			t.Errorf("region %q: expected the same hash sizes as a quiet observer, got %+v", region, got)
		}
	}
	checkEmpty("XXX,QQQ")
	entries := len(srv.store.hashCache)
	for _, region := range []string{"XXX", "XXX", "XXX,YYY", "ZZZ"} {
		checkEmpty(region)
	}
	if n := len(srv.store.hashCache); n != entries {
		t.Errorf("unmatched regions grew the hash cache from %d to %d entries", entries, n)
	}

	// Observer membership can change before the cached analytics expire.
	query("SJC", 1)
	query("SJC,PDX", 2)
	mustExec(t, db, `UPDATE observers SET iata = 'NEW' WHERE id = 'west'`)
	srv.store.refreshRegionObs()
	checkEmpty("SJC")
	query("SJC,PDX", 1)
	query("+sJc+,PDX", 1)
	query("NEW", 1)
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

	got := store.GetAnalyticsHashSizes("ZZZ", "")
	if got["total"] != 0 || !reflect.DeepEqual(got["multiByteCapability"], caps) {
		t.Errorf("expected empty regional counts with global capability, got %v", got)
	}
	if all := store.GetAnalyticsHashSizes("All", ""); all["total"] != 12 || !reflect.DeepEqual(all["multiByteCapability"], caps) {
		t.Errorf("All should still serve the global snapshot, got %v", all)
	}
}
