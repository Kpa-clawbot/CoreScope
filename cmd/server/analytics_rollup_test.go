package main

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

func TestAnalyticsRollup_RFTopologyHashAirtimeChannelsObserver(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	now := time.Now().UTC().Truncate(time.Hour)
	dayOld := now.Add(-15 * 24 * time.Hour)
	dayNew := now.Add(-2 * time.Hour)

	if _, err := db.conn.Exec(`INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count) VALUES
		('obs-syd','Sydney Obs','SYD',?,?,100),
		('obs-mel','Melbourne Obs','MEL',?,?,100)`,
		now.Format(time.RFC3339), dayOld.Format(time.RFC3339),
		now.Format(time.RFC3339), dayOld.Format(time.RFC3339),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.conn.Exec(`INSERT INTO nodes (public_key, name, role, last_seen, first_seen, advert_count) VALUES
		('aabbccdd11223344556677889900aabbccdd11223344556677889900aabbccdd','RptA','repeater',?,?,5),
		('eeff0011223344556677889900aabbccddeeff0011223344556677889900eeff','RptB','repeater',?,?,5)`,
		now.Format(time.RFC3339), dayOld.Format(time.RFC3339),
		now.Format(time.RFC3339), dayOld.Format(time.RFC3339),
	); err != nil {
		t.Fatal(err)
	}

	// Flood ADVERT: header 0x11 (route=1 FLOOD, type=4), path_len=0x02 (2x1B: AA, EE) + 8-byte payload
	advRaw := "1102AAEE0102030405060708"
	// Flood 2-byte ADVERT: header 0x11, path_len=0x41 (1x2B: AABB) + 8-byte payload
	adv2Raw := "1141AABB0102030405060708"
	// Flood GRP_TXT: header 0x15 (route=1 FLOOD, type=5), path_len=0x01 (1x1B: AA) + 8-byte payload
	grpRaw := "1501AA1122334455667788"

	seed := func(id int, hash, raw string, pt int, dec string, ts time.Time, obsIdx int, dir string, snr, rssi *float64, path string) {
		t.Helper()
		tsISO := ts.Format(time.RFC3339)
		if _, err := db.conn.Exec(
			`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json) VALUES (?,?,?,?,1,?,?)`,
			id, raw, hash, tsISO, pt, dec,
		); err != nil {
			t.Fatalf("insert tx %d: %v", id, err)
		}
		if _, err := db.conn.Exec(
			`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, direction, path_json, timestamp) VALUES (?,?,?,?,?,?,?)`,
			id, obsIdx, snr, rssi, dir, path, ts.Unix(),
		); err != nil {
			t.Fatalf("insert obs for tx %d: %v", id, err)
		}
	}

	f64 := func(v float64) *float64 { return &v }
	grpDec := `{"type":"GRP_TXT","channel":"Public","channelHash":17,"text":"hello","sender":"Alice","decryptionStatus":"decrypted"}`
	advDecOld := `{"type":"ADVERT","pubKey":"11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff","name":"OldMB"}`
	advDecNew := `{"type":"ADVERT","pubKey":"aabbccdd11223344556677889900aabbccdd11223344556677889900aabbccdd","name":"RptA"}`

	// Historical (15 days ago):
	// tx 1: 2-byte ADVERT heard with SNR=0.0 (measured zero, not absent!), RSSI=-90
	seed(1, "h_old_1", adv2Raw, 4, advDecOld, dayOld, 1, "rx", f64(0.0), f64(-90.0), `["aabb"]`)
	// tx 2: GRP_TXT heard with SNR=4.0, RSSI=-94
	seed(2, "h_old_2", grpRaw, 5, grpDec, dayOld.Add(time.Minute), 1, "rx", f64(4.0), f64(-94.0), `["aa"]`)
	// tx 3: ADVERT with absent SNR/RSSI (nil) + 2-hop path
	seed(3, "h_old_3", advRaw, 4, advDecNew, dayOld.Add(2*time.Minute), 1, "rx", nil, nil, `["aa","ee"]`)
	// Recent (2 hours ago):
	// tx 4: ADVERT heard with SNR=10.0, RSSI=-80
	seed(4, "h_new_1", advRaw, 4, advDecNew, dayNew, 1, "rx", f64(10.0), f64(-80.0), `["aa","ee"]`)
	// tx 5: GRP_TXT heard with SNR=6.0, RSSI=-84
	seed(5, "h_new_2", grpRaw, 5, grpDec, dayNew.Add(time.Minute), 1, "rx", f64(6.0), f64(-84.0), `["aa"]`)

	// Load only newest 24h in RAM (tx 4 & 5), then raise retention to 30d and backfill.
	store := NewPacketStore(db, &PacketStoreConfig{RetentionHours: 24})
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	if len(store.packets) != 2 {
		t.Fatalf("expected 2 live packets in 24h RAM store, got %d", len(store.packets))
	}

	store.retentionHours = 720
	store.chunkedLoadInit()
	store.signalStartupLoadDone()
	store.BackfillAnalyticsRollup(context.Background())

	if !store.rollup.HasData() {
		t.Fatalf("expected rollup to have folded historical transmissions")
	}

	win30d := TimeWindow{Since: now.Add(-30 * 24 * time.Hour).Format(time.RFC3339), Label: "30d"}
	win24h := TimeWindow{Since: now.Add(-24 * time.Hour).Format(time.RFC3339), Label: "24h"}

	// 1. RF Analytics:
	// 30d sees all 5 transmissions; 4 have SNR (0, 4, 10, 6 -> avg 5.0; tx 3 has nil SNR -> absent, NOT zero!).
	rf30 := store.GetAnalyticsRFWithWindow("", "", win30d)
	if got := rf30["totalTransmissions"].(int); got != 5 {
		t.Fatalf("RF 30d totalTransmissions = %d, want 5", got)
	}
	if got := rf30["totalAllPackets"].(int); got != 5 {
		t.Fatalf("RF 30d totalAllPackets = %d, want 5", got)
	}
	if got := rf30["totalPackets"].(int); got != 4 {
		t.Fatalf("RF 30d totalPackets (SNR count) = %d, want 4 (nil SNR must not count as 0)", got)
	}
	snrStats := rf30["snr"].(map[string]interface{})
	if math.Abs(snrStats["avg"].(float64)-5.0) > 0.01 {
		t.Fatalf("RF 30d snr.avg = %v, want 5.0", snrStats["avg"])
	}
	if snrStats["min"].(float64) != 0.0 {
		t.Fatalf("RF 30d snr.min = %v, want 0.0 (measured zero must be preserved)", snrStats["min"])
	}
	if rf30["timeSpanHours"].(float64) < 300 {
		t.Fatalf("RF 30d timeSpanHours = %v, want >300h", rf30["timeSpanHours"])
	}

	// 24h excludes the 15-day-old buckets cleanly.
	rf24 := store.GetAnalyticsRFWithWindow("", "", win24h)
	if got := rf24["totalTransmissions"].(int); got != 2 {
		t.Fatalf("RF 24h totalTransmissions = %d, want 2", got)
	}

	// Unmatched region MUST remain nil (upstream #2630 / #1dab88fe / #12b4ffb9).
	if rfNone := store.GetAnalyticsRFWithWindow("XXX", "", win30d); rfNone != nil {
		t.Fatalf("RF 30d unmatched region = %v, want nil", rfNone)
	}

	// 2. Channels Analytics: 30d sees both historical and live GRP_TXT (global AND regional).
	ch30 := store.GetAnalyticsChannelsWithWindow("", "", win30d)
	chList := ch30["channels"].([]map[string]interface{})
	if len(chList) != 1 || chList[0]["messages"].(int) != 2 {
		t.Fatalf("Channels 30d = %+v, want 1 channel with 2 messages", chList)
	}
	chSYD := store.GetAnalyticsChannelsWithWindow("SYD", "", win30d)
	chSYDList := chSYD["channels"].([]map[string]interface{})
	if len(chSYDList) != 1 || chSYDList[0]["messages"].(int) != 2 {
		t.Fatalf("Channels 30d SYD = %+v, want 1 channel with 2 messages", chSYDList)
	}
	if chEmpty := store.GetAnalyticsChannelsWithWindow("XXX", "", win30d); chEmpty != nil {
		t.Fatalf("Channels 30d unmatched region = %v, want nil", chEmpty)
	}

	// 3. Topology Analytics: 30d sees all 5 paths (1+1+2+2+1 = 7 hops / 5 = 1.4).
	topo30 := store.GetAnalyticsTopologyWithWindow("", "", win30d)
	if math.Abs(topo30["avgHops"].(float64)-1.4) > 0.01 {
		t.Fatalf("Topology 30d avgHops = %v, want 1.4", topo30["avgHops"])
	}
	topo24 := store.GetAnalyticsTopologyWithWindow("", "", win24h)
	if math.Abs(topo24["avgHops"].(float64)-1.5) > 0.01 {
		t.Fatalf("Topology 24h avgHops = %v, want 1.5", topo24["avgHops"])
	}

	// 4. Hash Sizes:
	// Unwindowed: 5 packets (four 1B, one 2B); multiByteNodes includes OldMB from 15d ago.
	hsAll := store.GetAnalyticsHashSizes("", "")
	if got := hsAll["total"].(int); got != 5 {
		t.Fatalf("HashSizes all total = %d, want 5", got)
	}
	mbAll := hsAll["multiByteNodes"].([]map[string]interface{})
	if len(mbAll) != 1 || mbAll[0]["name"] != "OldMB" {
		t.Fatalf("HashSizes all multiByteNodes = %+v, want OldMB", mbAll)
	}
	// 24h window (#2732): packet total is 2 (live only), while multiByteNodes still spans all retained (#2731)!
	hs24 := store.GetAnalyticsHashSizesWithWindow("", "", win24h)
	if got := hs24["total"].(int); got != 2 {
		t.Fatalf("HashSizes 24h total = %d, want 2", got)
	}
	mb24 := hs24["multiByteNodes"].([]map[string]interface{})
	if len(mb24) != 1 || mb24[0]["name"] != "OldMB" {
		t.Fatalf("HashSizes 24h multiByteNodes = %+v, want OldMB preserved across window (#2731)", mb24)
	}

	// 5. Relay Airtime Share: 30d sees all 5 transmissions; changing LoRa preset updates score dynamically!
	air30Default := store.GetRelayAirtimeShareWithWindow(win30d)
	if got := air30Default["total_count"].(int); got != 5 {
		t.Fatalf("RelayAirtime 30d total_count = %d, want 5", got)
	}
	scoreDefault := air30Default["total_score"].(int64)
	if scoreDefault <= 0 {
		t.Fatalf("RelayAirtime 30d score = %d, want >0", scoreDefault)
	}
	// Change LoRa preset to SF11 (much longer Time-on-Air) after folding!
	store.config = &Config{Analytics: &AnalyticsConfig{LoRaPreset: &LoRaPresetConfig{BWkHz: 62.5, SF: 11, CR: 5}}}
	store.invalidateRollupAnalyticsCaches()
	air30SF11 := store.GetRelayAirtimeShareWithWindow(win30d)
	scoreSF11 := air30SF11["total_score"].(int64)
	if scoreSF11 <= scoreDefault*2 {
		t.Fatalf("RelayAirtime SF11 score = %d, want > 2x default (%d) — preset must apply at query time", scoreSF11, scoreDefault)
	}

	// 6. Observer Analytics via HTTP handler merges historical + live without double-counting.
	srv := NewServer(db, &Config{}, NewHub())
	srv.store = store
	router := mux.NewRouter()
	srv.RegisterRoutes(router)
	req := httptest.NewRequest(http.MethodGet, "/api/observers/obs-syd/analytics?days=30", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("observer analytics status = %d: %s", rec.Code, rec.Body.String())
	}
	var obsResp ObserverAnalyticsResponse
	getJSON(t, router, "/api/observers/obs-syd/analytics?days=30", &obsResp)
	if obsResp.ReportsByDirection.RX != 5 {
		t.Fatalf("observer analytics 30d RX = %d, want 5 (3 historical + 2 live, no double-count)", obsResp.ReportsByDirection.RX)
	}

	// 7. Pruning older than 10 days removes the 15-day-old buckets cleanly.
	store.rollup.PruneOlderThan(now.Add(-10 * 24 * time.Hour))
	store.invalidateRollupAnalyticsCaches()
	rfAfterPrune := store.GetAnalyticsRFWithWindow("", "", win30d)
	if got := rfAfterPrune["totalTransmissions"].(int); got != 2 {
		t.Fatalf("RF after pruning >10d = %d, want 2 live only", got)
	}
}

func TestAnalyticsRollup_10MinGranularityAndSyncEviction(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour)
	t1 := now.Add(-50 * time.Minute)
	t2 := now.Add(-20 * time.Minute)
	t3 := now.Add(-5 * time.Minute)

	s := NewPacketStore(nil, &PacketStoreConfig{RetentionHours: 24, MaxMemoryMB: 1})
	pt := 4
	snr1, snr2, snr3 := 2.0, 8.0, 14.0
	mkTx := func(id int, ts time.Time, snr float64) *StoreTx {
		iso := ts.Format(time.RFC3339)
		obs := &StoreObs{ID: id, TransmissionID: id, ObserverID: "obs1", Direction: "rx", SNR: &snr, PathJSON: `["aa"]`, Timestamp: iso}
		return &StoreTx{
			ID: id, Hash: fmt.Sprintf("h%d", id), RawHex: "1101AA0102030405",
			FirstSeen: iso, LatestSeen: iso, PayloadType: &pt,
			Observations: []*StoreObs{obs}, accountedBytes: 600000,
		}
	}

	s.mu.Lock()
	for _, tx := range []*StoreTx{mkTx(1, t1, snr1), mkTx(2, t2, snr2), mkTx(3, t3, snr3)} {
		s.packets = append(s.packets, tx)
		s.byTxID[tx.ID] = tx
		s.byHash[tx.Hash] = tx
		s.trackedBytes += tx.accountedBytes
	}
	// Trigger memory eviction synchronously under s.mu.Lock()!
	evicted := s.EvictStale()
	s.mu.Unlock()

	if evicted == 0 {
		t.Fatalf("expected memory eviction to evict at least 1 packet")
	}
	// Immediately (no sleep, no goroutine race!) RF all-data MUST still see all 3 packets.
	rfAll := s.computeAnalyticsRF(nil, "", TimeWindow{})
	if got := rfAll["totalTransmissions"].(int); got != 3 {
		t.Fatalf("RF after sync eviction totalTransmissions = %d, want 3 (zero gap)", got)
	}
	// A 30-minute window includes t2 (-20m) and t3 (-5m), excluding t1 (-50m) at 10-min bucket granularity!
	win30m := TimeWindow{Since: now.Add(-30 * time.Minute).Format(time.RFC3339)}
	rf30m := s.computeAnalyticsRF(nil, "", win30m)
	if got := rf30m["totalTransmissions"].(int); got != 2 {
		t.Fatalf("RF 30m window totalTransmissions = %d, want 2 (10-min bucket granularity)", got)
	}
}

func TestAnalyticsRollup_MatchesFullInMemoryStore(t *testing.T) {
	// Build one DB with 300 packets spanning 15 days. Compare:
	//  - Full store (all 300 in RAM)
	//  - Split store (newest ~100 in RAM + oldest ~200 in 10-min rollup)
	db := meshDB(t, 300, 3, 15*24*time.Hour)

	full := loadedStore(t, db, &PacketStoreConfig{RetentionHours: 24 * 30})
	split := NewPacketStore(db, &PacketStoreConfig{RetentionHours: 24 * 30})
	if err := split.Load(); err != nil {
		t.Fatal(err)
	}
	// Force-evict the oldest 200 packets into the rollup by setting a tight budget and evicting in passes.
	split.mu.Lock()
	split.maxMemoryMB = 1
	for len(split.packets) > 100 {
		split.trackedBytes = 10 * 1048576 // trigger 25% eviction pass
		if split.EvictStale() == 0 {
			break
		}
	}
	remaining := len(split.packets)
	split.mu.Unlock()
	if remaining >= 250 {
		t.Fatalf("expected eviction to move packets into rollup, still have %d live", remaining)
	}

	// Compare unfiltered RF, Topology, Hash Sizes, Relay Airtime Share!
	rfFull := full.computeAnalyticsRF(nil, "", TimeWindow{})
	rfSplit := split.computeAnalyticsRF(nil, "", TimeWindow{})
	for _, k := range []string{"totalPackets", "totalAllPackets", "totalTransmissions", "minPacketSize", "maxPacketSize", "avgPacketSize"} {
		if rfFull[k] != rfSplit[k] {
			t.Errorf("RF %s: split=%v, full=%v", k, rfSplit[k], rfFull[k])
		}
	}
	if math.Abs(rfFull["snr"].(map[string]interface{})["avg"].(float64)-rfSplit["snr"].(map[string]interface{})["avg"].(float64)) > 1e-9 {
		t.Errorf("RF snr.avg mismatch: split=%v, full=%v", rfSplit["snr"], rfFull["snr"])
	}
	if math.Abs(rfFull["snr"].(map[string]interface{})["median"].(float64)-rfSplit["snr"].(map[string]interface{})["median"].(float64)) > 1e-9 {
		t.Errorf("RF snr.median mismatch: split=%v, full=%v", rfSplit["snr"], rfFull["snr"])
	}

	topoFull := full.computeAnalyticsTopology("", "", TimeWindow{})
	topoSplit := split.computeAnalyticsTopology("", "", TimeWindow{})
	if math.Abs(topoFull["avgHops"].(float64)-topoSplit["avgHops"].(float64)) > 1e-9 {
		t.Errorf("Topology avgHops: split=%v, full=%v", topoSplit["avgHops"], topoFull["avgHops"])
	}
	if topoFull["maxHops"] != topoSplit["maxHops"] || topoFull["medianHops"] != topoSplit["medianHops"] {
		t.Errorf("Topology hops: split=(%v,%v), full=(%v,%v)", topoSplit["medianHops"], topoSplit["maxHops"], topoFull["medianHops"], topoFull["maxHops"])
	}

	hsFull := full.computeAnalyticsHashSizes("", "", TimeWindow{})
	hsSplit := split.computeAnalyticsHashSizes("", "", TimeWindow{})
	if hsFull["total"] != hsSplit["total"] {
		t.Errorf("HashSizes total: split=%v, full=%v", hsSplit["total"], hsFull["total"])
	}

	airFull := full.computeRelayAirtimeShare(TimeWindow{})
	airSplit := split.computeRelayAirtimeShare(TimeWindow{})
	if airFull["total_count"] != airSplit["total_count"] || airFull["total_score"] != airSplit["total_score"] {
		t.Errorf("RelayAirtime: split=(%v,%v), full=(%v,%v)", airSplit["total_count"], airSplit["total_score"], airFull["total_count"], airFull["total_score"])
	}
}

func TestAnalyticsRollup_OwnTXDistanceRule(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Hour)
	iso := now.Add(-2 * time.Hour).Format(time.RFC3339)
	pt := 4
	pm := buildPrefixMap([]nodeInfo{
		{PublicKey: "aa11223344556677889900aabbccddeeff0011223344556677889900aabbccdd", Name: "RptA", Role: "repeater"},
		{PublicKey: "bb11223344556677889900aabbccddeeff0011223344556677889900aabbccdd", Name: "ObsSelf", Role: "repeater"},
	})
	trust := PathTrustConfig{MinHashBytesForMapping: 1}
	pm.trust = &trust

	// TX report ending with observer itself ["aa","bb"]: RptA distance is 1 (2-0-1), ObsSelf distance is 0 (excluded).
	rt := RouteFlood
	tx := &StoreTx{
		ID: 1, Hash: "tx1", RawHex: "1102AABB01020304",
		FirstSeen: iso, LatestSeen: iso, RouteType: &rt, PayloadType: &pt,
		Direction: "tx", ObserverID: "obs1", ObserverName: "Obs1", PathJSON: `["aa","bb"]`,
		Observations: []*StoreObs{
			{ID: 1, TransmissionID: 1, ObserverID: "obs1", ObserverName: "Obs1", Direction: "tx", PathJSON: `["aa","bb"]`, Timestamp: iso},
		},
	}

	r := newAnalyticsRollup()
	r.foldBatch([]*StoreTx{tx}, pm, false)

	hopCounts := map[int]int{}
	nodeCount := map[string]int{}
	pairCount := map[string]int{}
	longestHop := map[string]string{}
	observerMap := map[string]string{}
	perObserverPK := map[string]map[string]*topoReachTally{}
	r.mergeTopology(TimeWindow{}, hopCounts, nodeCount, pairCount, longestHop, observerMap, perObserverPK)

	reach := perObserverPK["obs1"]
	if reach == nil {
		t.Fatalf("expected obs1 reach map")
	}
	if got := reach["aa11223344556677889900aabbccddeeff0011223344556677889900aabbccdd"]; got == nil || got.minDist != 1 || got.maxDist != 1 {
		t.Fatalf("RptA reach = %+v, want minDist=1, maxDist=1 (ownTX distance rule)", got)
	}
	if _, selfPresent := reach["bb11223344556677889900aabbccddeeff0011223344556677889900aabbccdd"]; selfPresent {
		t.Fatalf("observer's own trailing hop must not appear in perObserverPK reach")
	}
}

func TestAnalyticsRollup_OutOfOrderIDsNoDoubleCount(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	now := time.Now().UTC().Truncate(time.Hour)
	if _, err := db.conn.Exec(`INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count) VALUES ('obs1','Obs 1','SYD',?,?,10)`,
		now.Format(time.RFC3339), now.Add(-10*24*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	// Insert rows where ID order disagrees with first_seen order:
	// id=10 is old (5d ago), id=5 is recent (1h ago), id=20 is old (6d ago), id=15 is recent (2h ago).
	rows := []struct {
		id int
		ts time.Time
	}{
		{10, now.Add(-5 * 24 * time.Hour)},
		{5, now.Add(-1 * time.Hour)},
		{20, now.Add(-6 * 24 * time.Hour)},
		{15, now.Add(-2 * time.Hour)},
	}
	for _, r := range rows {
		iso := r.ts.Format(time.RFC3339)
		if _, err := db.conn.Exec(
			`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json) VALUES (?,'1101AA0102030405',?,?,1,4,'{}')`,
			r.id, fmt.Sprintf("oo_%d", r.id), iso,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := db.conn.Exec(
			`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, direction, path_json, timestamp) VALUES (?,1,6.0,-90.0,'rx','["aa"]',?)`,
			r.id, r.ts.Unix(),
		); err != nil {
			t.Fatal(err)
		}
	}

	s := NewPacketStore(db, &PacketStoreConfig{RetentionHours: 24})
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if len(s.packets) != 2 {
		t.Fatalf("expected 2 recent packets in RAM (id 5 and 15), got %d", len(s.packets))
	}
	s.retentionHours = 720
	s.chunkedLoadInit()
	s.signalStartupLoadDone()
	s.BackfillAnalyticsRollup(context.Background())

	rf := s.computeAnalyticsRF(nil, "", TimeWindow{})
	if got := rf["totalTransmissions"].(int); got != 4 {
		t.Fatalf("out-of-order IDs totalTransmissions = %d, want 4 (neither missed nor double-counted)", got)
	}
}

func BenchmarkAnalyticsRollupFoldAndMerge(b *testing.B) {
	// Fold 30 days of synthetic packets (10,000 txs across 4,320 10-min buckets)
	// and measure merge latency for a 30-day RF query.
	now := time.Now().UTC().Truncate(time.Hour)
	pt := 4
	snr, rssi := 6.5, -88.0
	txs := make([]*StoreTx, 10000)
	for i := range txs {
		ts := now.Add(-time.Duration(i) * 4 * time.Minute).Format(time.RFC3339)
		obs := &StoreObs{
			ID: i + 1, TransmissionID: i + 1, ObserverID: "obs1", Direction: "rx",
			SNR: &snr, RSSI: &rssi, PathJSON: `["aa","bb"]`, Timestamp: ts,
		}
		txs[i] = &StoreTx{
			ID: i + 1, Hash: fmt.Sprintf("bh%d", i), RawHex: "1102AABB010203040506",
			FirstSeen: ts, LatestSeen: ts, PayloadType: &pt,
			Observations: []*StoreObs{obs},
		}
	}
	r := newAnalyticsRollup()
	r.foldBatch(txs, nil, false)
	win30d := TimeWindow{Since: now.Add(-30 * 24 * time.Hour).Format(time.RFC3339), Label: "30d"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dst := newRFStats()
		r.mergeRF(dst, win30d)
		_ = dst.response()
	}
}

func TestRollupHopPrefixStaysInWindow(t *testing.T) {
	const key = "aa11223344556677889900aabbccddeeff0011223344556677889900aabbccdd"
	pm := buildPrefixMap([]nodeInfo{{PublicKey: key, Role: "repeater"}})
	pm.trust = &PathTrustConfig{MinHashBytesForMapping: 1}
	r := newAnalyticsRollup()
	start := time.Now().UTC().Truncate(time.Hour)
	add := func(id int, at time.Time, raw, path string) {
		rt, pt := RouteFlood, 4
		iso := at.Format(time.RFC3339)
		tx := &StoreTx{
			ID: id, Hash: fmt.Sprint(id), RawHex: raw, FirstSeen: iso, LatestSeen: iso,
			RouteType: &rt, PayloadType: &pt, Direction: "rx", ObserverID: "obs", PathJSON: path,
			Observations: []*StoreObs{{ID: id, TransmissionID: id, ObserverID: "obs", Direction: "rx", PathJSON: path, Timestamp: iso}},
		}
		r.foldBatch([]*StoreTx{tx}, pm, false)
	}
	add(1, start.Add(-time.Hour), "1141AA1101020304", `["aa11"]`)
	add(2, start, "1101AA01020304", `["aa"]`)
	check := func(window TimeWindow, want string) {
		t.Helper()
		longest := map[string]string{}
		r.mergeTopology(window, map[int]int{}, map[string]int{}, map[string]int{}, longest,
			map[string]string{}, map[string]map[string]*topoReachTally{})
		if got := longest[key]; got != want {
			t.Errorf("longest hop = %q, want %q", got, want)
		}
	}
	check(TimeWindow{}, "aa11")
	check(TimeWindow{Since: start.Format(time.RFC3339)}, "aa")
	r.PruneOlderThan(start)
	check(TimeWindow{}, "aa")
}

// TestRollupChurnBoundsInternTables simulates long-running pubkey, observer,
// and hop-prefix churn across rolling windows and verifies that PruneOlderThan
// reclaims expired identifiers while preserving exact aggregates for surviving
// buckets.
func TestRollupChurnBoundsInternTables(t *testing.T) {
	const (
		totalDays      = 60
		retentionDays  = 30
		nodesPerDay    = 20 // 1,200 unique pubkeys/hops across 60 days
		obsPerDay      = 4  // 240 unique observers across 60 days
		baseEpochHours = 24 * totalDays
	)
	r := newAnalyticsRollup()
	origin := time.Now().UTC().Truncate(time.Hour).Add(-time.Duration(baseEpochHours) * time.Hour)

	mkKey := func(idx int) string {
		return fmt.Sprintf("%04x%060x", idx+1, idx+1)
	}
	mkHop := func(idx int) string {
		return fmt.Sprintf("%04X", idx+1)
	}

	txID := 0
	for day := 0; day < totalDays; day++ {
		dayNodes := make([]nodeInfo, nodesPerDay)
		for i := 0; i < nodesPerDay; i++ {
			id := day*nodesPerDay + i
			dayNodes[i] = nodeInfo{PublicKey: mkKey(id), Name: fmt.Sprintf("Node-%d", id), Role: "repeater"}
		}
		pm := buildPrefixMap(dayNodes)
		pm.trust = &PathTrustConfig{MinHashBytesForMapping: 2}

		ts := origin.Add(time.Duration(day)*24*time.Hour + 30*time.Minute)
		iso := ts.Format(time.RFC3339)
		rt, pt := RouteFlood, PayloadADVERT

		batch := make([]*StoreTx, 0, nodesPerDay)
		for i := 0; i < nodesPerDay; i++ {
			txID++
			id := day*nodesPerDay + i
			hop1 := mkHop(day*nodesPerDay + (i+1)%nodesPerDay)
			hop2 := mkHop(day*nodesPerDay + (i+2)%nodesPerDay)
			obsID := fmt.Sprintf("obs-%04d", day*obsPerDay+(i%obsPerDay))
			pathJSON := fmt.Sprintf(`["%s","%s"]`, hop1, hop2)
			raw := "1142" + hop1 + hop2 + "01020304"
			dj := fmt.Sprintf(`{"pubKey":"%s","name":"Node-%d"}`, mkKey(id), id)
			batch = append(batch, &StoreTx{
				ID: txID, Hash: fmt.Sprintf("tx-%d", txID), RawHex: raw,
				FirstSeen: iso, LatestSeen: iso, RouteType: &rt, PayloadType: &pt,
				Direction: "rx", ObserverID: obsID, ObserverName: obsID,
				PathJSON: pathJSON, DecodedJSON: dj,
				Observations: []*StoreObs{{
					ID: txID, TransmissionID: txID, ObserverID: obsID, ObserverName: obsID,
					Direction: "rx", PathJSON: pathJSON, Timestamp: iso,
				}},
			})
		}
		r.foldBatch(batch, pm, false)

		if day >= retentionDays {
			cutoff := origin.Add(time.Duration(day-retentionDays+1) * 24 * time.Hour)
			r.PruneOlderThan(cutoff)
		}
	}

	// Only the last retentionDays buckets should remain, and intern tables
	// should stay close to active counts (not 60 days' worth of churn).
	if got := r.BucketCount(); got != retentionDays {
		t.Fatalf("BucketCount = %d, want %d", got, retentionDays)
	}
	r.mu.RLock()
	pkLen, obsLen, hopLen := len(r.pkStr), len(r.obsStr), len(r.hopStr)
	r.mu.RUnlock()

	maxExpectedPK := retentionDays*nodesPerDay + 256
	maxExpectedObs := retentionDays*obsPerDay + 64
	maxExpectedHop := retentionDays*nodesPerDay + 256
	if pkLen > maxExpectedPK || obsLen > maxExpectedObs || hopLen > maxExpectedHop {
		t.Fatalf("intern tables grew unbounded after churn: pk=%d (max %d) obs=%d (max %d) hop=%d (max %d)",
			pkLen, maxExpectedPK, obsLen, maxExpectedObs, hopLen, maxExpectedHop)
	}
	t.Logf("after %d-day churn (%d total pubkeys, %d total obs): retained buckets=%d pk=%d obs=%d hop=%d",
		totalDays, totalDays*nodesPerDay, totalDays*obsPerDay, r.BucketCount(), pkLen, obsLen, hopLen)

	// Surviving newest day's data must still merge with exact keys, pairs, hops, and observers.
	lastDay := totalDays - 1
	lastNodeKey := mkKey(lastDay*nodesPerDay + 2)
	lastHop := mkHop(lastDay*nodesPerDay + 2)
	lastObs := fmt.Sprintf("obs-%04d", lastDay*obsPerDay)
	// Node 2 is hop2 of i=0 (obs-0) and hop1 of i=1 (obs-1).

	hopCounts := map[int]int{}
	nodeCount := map[string]int{}
	pairCount := map[string]int{}
	longestHop := map[string]string{}
	obsMap := map[string]string{}
	perObs := map[string]map[string]*topoReachTally{}
	r.mergeTopology(TimeWindow{}, hopCounts, nodeCount, pairCount, longestHop, obsMap, perObs)

	if nodeCount[lastNodeKey] != 2 {
		t.Errorf("surviving nodeCount[%s] = %d, want 2", lastNodeKey[:8], nodeCount[lastNodeKey])
	}
	if longestHop[lastNodeKey] != lastHop {
		t.Errorf("surviving longestHop[%s] = %q, want %q", lastNodeKey[:8], longestHop[lastNodeKey], lastHop)
	}
	if obsMap[lastObs] != lastObs || perObs[lastObs][lastNodeKey] == nil {
		t.Errorf("surviving observer reach missing for %s -> %s", lastObs, lastNodeKey[:8])
	}
	// Expired day 0 keys must be gone from merged results.
	if nodeCount[mkKey(0)] != 0 {
		t.Errorf("expired day-0 node still present in topology: %d", nodeCount[mkKey(0)])
	}

	// Pruning past all buckets resets every intern table to 0.
	r.PruneOlderThan(origin.Add(time.Duration(totalDays+2) * 24 * time.Hour))
	r.mu.RLock()
	pkLen, obsLen, hopLen = len(r.pkStr), len(r.obsStr), len(r.hopStr)
	r.mu.RUnlock()
	if pkLen != 0 || obsLen != 0 || hopLen != 0 {
		t.Errorf("expected empty intern tables after full prune, got pk=%d obs=%d hop=%d", pkLen, obsLen, hopLen)
	}
}
