package main

import (
	"maps"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestObserverAnalyticsReceptionCharts(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	mixed := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	sent := mixed.Add(time.Hour)
	legacy := mixed.Add(-21 * time.Hour)
	old := mixed.Add(-25 * time.Hour)
	mustExec(t, db, `INSERT INTO observers (idx, id) VALUES (1, 'observer'), (2, 'other')`)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, payload_type, decoded_json) VALUES
		(1, '00', 'mixed', ?1, 4, '{"pubKey":"a1"}'),
		(2, '01', 'sent', ?2, 2, '{"srcHash":"c1"}'),
		(3, '02', 'legacy', ?3, 5, '{}')`, mixed.Format(time.RFC3339), sent.Format(time.RFC3339), old.Format(time.RFC3339))
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, direction, snr, path_json, timestamp) VALUES
		(1, 1, 'tx',  8,    '["ba","bb"]', ?1),
		(1, 1, 'rx', -6,    '["aa"]', ?1 + 60),
		(2, 1, 'tx', 14,    '["cc"]', ?2),
		(2, 2, 'rx', 18,    '["cd"]', ?2),
		(3, 1, NULL,  0,    '["dd"]', ?3),
		(3, 1, '',    NULL, '["dd","ee","ff"]', ?3 + 60),
		(3, 1, 'rx', 20,    '["ab"]', ?4)`, mixed.Unix(), sent.Unix(), legacy.Unix(), old.Unix())

	srv := NewServer(db, &Config{}, NewHub())
	srv.store = phdLoadedStore(t, db)
	var got ObserverAnalyticsResponse
	getJSON(t, setupTestRouter(srv), "/api/observers/observer/analytics?days=1", &got)

	// Gaps are filled from the first bucket with data up to the current hour
	// (legacy is 21 h before mixed, sent is the current hour): 23 buckets,
	// 24 if the hour turned during the test.
	nonzero := func(series []TimeBucket) []int {
		var out []int
		for _, b := range series {
			if b.Count != 0 {
				out = append(out, b.Count)
			}
		}
		return out
	}
	if n := len(got.Timeline); n != 23 && n != 24 {
		t.Errorf("timeline has %d buckets, want 23 (legacy hour to now, zero-filled)", n)
	}
	if n := len(got.NodesTimeline); n != len(got.Timeline) {
		t.Errorf("nodesTimeline has %d buckets, timeline %d: both fill to now", n, len(got.Timeline))
	}
	if nodes := nonzero(got.NodesTimeline); !slices.Equal(nodes, []int{3, 2}) {
		t.Errorf("nodesTimeline counts = %v, want [3 2] (legacy hops, then mixed RX hop and source)", nodes)
	}
	if want := []SnrDistributionEntry{{Range: "-6 to -4", Count: 1}, {Range: "0 to 2", Count: 1}}; !slices.Equal(got.SnrDistribution, want) {
		t.Errorf("snrDistribution = %v, want %v", got.SnrDistribution, want)
	}
	if timeline := nonzero(got.Timeline); !slices.Equal(timeline, []int{2, 2, 1}) {
		t.Errorf("timeline counts = %v, want [2 2 1] including TX", timeline)
	}
	if want := map[string]int{"2": 1, "4": 2, "5": 2}; !maps.Equal(got.PacketTypes, want) {
		t.Errorf("packetTypes = %v, want %v", got.PacketTypes, want)
	}
	if recent := got.RecentPackets; len(recent) != 5 ||
		recent[0]["hash"] != "sent" || recent[0]["direction"] != "tx" ||
		recent[1]["hash"] != "mixed" || recent[1]["direction"] != "rx" ||
		recent[2]["hash"] != "mixed" || recent[2]["direction"] != "tx" {
		t.Errorf("recentPackets should retain the sent report and both mixed reports, got %v", recent)
	}
}

// TestObserverAnalyticsBucketDur pins the bucket-size table copied from the
// legacy handler (#1828 Phase A).
func TestObserverAnalyticsBucketDur(t *testing.T) {
	cases := []struct {
		days int
		want time.Duration
	}{
		{1, time.Hour},
		{7, 4 * time.Hour},
		{8, 24 * time.Hour},
		{30, 24 * time.Hour},
	}
	for _, c := range cases {
		if got := observerAnalyticsBucketDur(c.days); got != c.want {
			t.Errorf("bucketDur(%d) = %v, want %v", c.days, got, c.want)
		}
	}
}

// TestObserverAnalyticsFormatLabel pins the label formatting per day range.
func TestObserverAnalyticsFormatLabel(t *testing.T) {
	ts := time.Date(2026, 3, 4, 15, 30, 0, 0, time.UTC)
	if got := observerAnalyticsFormatLabel(1)(ts); got != "15:30" {
		t.Errorf("days=1 label = %q, want %q", got, "15:30")
	}
	if got := observerAnalyticsFormatLabel(7)(ts); got != "Wed 15:30" {
		t.Errorf("days=7 label = %q, want %q", got, "Wed 15:30")
	}
	if got := observerAnalyticsFormatLabel(30)(ts); got != "Mar 04" {
		t.Errorf("days=30 label = %q, want %q", got, "Mar 04")
	}
}

// buildObsForTest constructs a StoreObs with the parsed-time cache primed so
// tests don't depend on time.Parse in the helpers.
func buildObsForTest(txID int, ts time.Time, snr *float64, pathJSON string) *StoreObs {
	o := &StoreObs{
		TransmissionID: txID,
		Timestamp:      ts.UTC().Format(time.RFC3339Nano),
		SNR:            snr,
		PathJSON:       pathJSON,
	}
	// Prime the cache by calling ParsedTime once.
	o.ParsedTime()
	return o
}

func newStoreForAnalyticsTest() *PacketStore {
	return &PacketStore{
		mu:     sync.RWMutex{},
		byTxID: map[int]*StoreTx{},
	}
}

// TestBuildPacketTypesDirectRead verifies the packet-type histogram builds
// from store.byTxID, and skips obs whose tx or tx.PayloadType is missing.
func TestBuildPacketTypesDirectRead(t *testing.T) {
	store := newStoreForAnalyticsTest()
	pt3, pt5 := 3, 5
	store.byTxID[1] = &StoreTx{ID: 1, PayloadType: &pt3}
	store.byTxID[2] = &StoreTx{ID: 2, PayloadType: &pt5}
	store.byTxID[3] = &StoreTx{ID: 3, PayloadType: nil} // no type → skip
	// tx=4 not in map → skip

	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	filtered := []*StoreObs{
		buildObsForTest(1, now, nil, "[]"),
		buildObsForTest(1, now, nil, "[]"),
		buildObsForTest(2, now, nil, "[]"),
		buildObsForTest(3, now, nil, "[]"),
		buildObsForTest(4, now, nil, "[]"),
	}
	got := buildPacketTypes(filtered, store.byTxID)
	if got["3"] != 2 {
		t.Errorf("packetTypes[3] = %d, want 2", got["3"])
	}
	if got["5"] != 1 {
		t.Errorf("packetTypes[5] = %d, want 1", got["5"])
	}
	if _, ok := got["0"]; ok {
		t.Errorf("packetTypes should not contain missing-type entries: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("packetTypes has %d keys, want 2 (got %v)", len(got), got)
	}
}

// TestBuildTimelineBuckets asserts that the timeline aggregates by bucketDur
// and returns entries sorted by bucket time.
func TestBuildTimelineBuckets(t *testing.T) {
	base := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	filtered := []*StoreObs{
		buildObsForTest(1, base, nil, "[]"),
		buildObsForTest(1, base.Add(30*time.Minute), nil, "[]"),
		buildObsForTest(1, base.Add(2*time.Hour), nil, "[]"),
	}
	// days=1 → 1-hour buckets → two buckets, counts 2 and 1
	got := buildTimeline(filtered, 1)
	if len(got) != 2 {
		t.Fatalf("timeline entries = %d, want 2 (got %+v)", len(got), got)
	}
	if got[0].Count != 2 || got[1].Count != 1 {
		t.Errorf("timeline counts = [%d, %d], want [2, 1]", got[0].Count, got[1].Count)
	}
}

// TestBuildSnrDistribution asserts 2-unit floor bucketing over SNR values.
func TestBuildSnrDistribution(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	filtered := []*StoreObs{
		buildObsForTest(1, now, f(12.5), "[]"), // bucket 12
		buildObsForTest(1, now, f(13.9), "[]"), // bucket 12
		buildObsForTest(1, now, f(-1.0), "[]"), // bucket -2
		buildObsForTest(1, now, nil, "[]"),     // no SNR → skip
	}
	got := buildSnrDistribution(filtered)
	if len(got) != 2 {
		t.Fatalf("snr entries = %d, want 2 (got %+v)", len(got), got)
	}
	// sorted ascending by bucket
	if got[0].Range != "-2 to 0" || got[0].Count != 1 {
		t.Errorf("snr[0] = %+v, want {Range:'-2 to 0', Count:1}", got[0])
	}
	if got[1].Range != "12 to 14" || got[1].Count != 2 {
		t.Errorf("snr[1] = %+v, want {Range:'12 to 14', Count:2}", got[1])
	}
}

// TestBuildRecentPacketsLimit asserts that recentPackets returns at most
// `limit` entries taken from the head of `filtered`.
func TestBuildRecentPacketsLimit(t *testing.T) {
	store := newStoreForAnalyticsTest()
	pt := 3
	store.byTxID[1] = &StoreTx{ID: 1, PayloadType: &pt}
	base := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	filtered := make([]*StoreObs, 0, 25)
	for i := 0; i < 25; i++ {
		filtered = append(filtered, buildObsForTest(1, base.Add(-time.Duration(i)*time.Minute), nil, "[]"))
	}
	got := buildRecentPackets(store, filtered, 20, store.byTxID)
	if len(got) != 20 {
		t.Errorf("recentPackets len = %d, want 20", len(got))
	}
}

// TestBuildRecentPacketsSkipsUnparseableTimestamp asserts obs with an
// unparseable Timestamp are dropped BEFORE the top-N slice — matching the
// legacy pre-refactor loop (routes.go pre-#1828: `if !ok { continue }` sits
// above the `i < 20` gate). Regression guard for #1839 MAJOR.
func TestBuildRecentPacketsSkipsUnparseableTimestamp(t *testing.T) {
	store := newStoreForAnalyticsTest()
	pt := 3
	store.byTxID[1] = &StoreTx{ID: 1, PayloadType: &pt}
	base := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

	filtered := make([]*StoreObs, 0, 23)
	// 3 head observations with an unparseable timestamp — legacy skipped them
	// before the index-gate, so they must NOT consume slots in the top-20.
	for i := 0; i < 3; i++ {
		filtered = append(filtered, &StoreObs{
			TransmissionID: 1,
			Timestamp:      "not-a-timestamp",
			PathJSON:       "[]",
		})
	}
	// 20 good observations after them.
	for i := 0; i < 20; i++ {
		filtered = append(filtered, buildObsForTest(1, base.Add(-time.Duration(i)*time.Minute), nil, "[]"))
	}

	got := buildRecentPackets(store, filtered, 20, store.byTxID)

	// Legacy loop: index 0-2 skipped (bad ts), index 3-19 appended under the
	// i<20 gate (17 entries), index 20-22 dropped (i>=20). Result len = 17.
	if len(got) != 17 {
		t.Errorf("recentPackets len = %d, want 17 (unparseable-ts obs at head must be skipped before top-N gate)", len(got))
	}
	// Sanity: no entry should carry the bad Timestamp string.
	for i, e := range got {
		if ts, _ := e["timestamp"].(string); ts == "not-a-timestamp" {
			t.Errorf("recentPackets[%d] contains unparseable-ts obs (timestamp=%q)", i, ts)
		}
	}
}

// TestBuildNodesTimelineDistinct asserts that nodes-timeline counts distinct
// nodes per bucket (path hops + decoded pubKey/srcHash/destHash).
func TestBuildNodesTimelineDistinct(t *testing.T) {
	store := newStoreForAnalyticsTest()
	pt := 4
	// tx=1 has decoded_json with a pubKey
	store.byTxID[1] = &StoreTx{
		ID:          1,
		PayloadType: &pt,
		DecodedJSON: `{"pubKey":"aaaa"}`,
	}
	base := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	filtered := []*StoreObs{
		buildObsForTest(1, base, nil, `["bb","cc"]`),                // bucket A: nodes {aaaa, bb, cc}
		buildObsForTest(1, base.Add(10*time.Minute), nil, `["bb"]`), // same bucket: dedup
	}
	got := buildNodesTimeline(filtered, 1, store.byTxID)
	if len(got) != 1 {
		t.Fatalf("nodes timeline entries = %d, want 1 (got %+v)", len(got), got)
	}
	if got[0].Count != 3 {
		t.Errorf("nodes timeline count = %d, want 3 (distinct: aaaa, bb, cc)", got[0].Count)
	}
}

// fillTimelineGaps adds zero buckets between the first bucket with data and
// the one holding now, and none before the first.
func TestFillTimelineGaps(t *testing.T) {
	start := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	series := buildTimelineBuckets(map[int64]int{
		start.Unix():                    4,
		start.Add(3 * time.Hour).Unix(): 1,
	}, 1)
	now := start.Add(5*time.Hour + 20*time.Minute)
	got := fillTimelineGaps(series, 1, now)
	var counts []int
	var starts []string
	for _, b := range got {
		counts = append(counts, b.Count)
		starts = append(starts, *b.Bucket)
	}
	if !slices.Equal(counts, []int{4, 0, 0, 1, 0, 0}) {
		t.Errorf("counts = %v, want [4 0 0 1 0 0] (10:00 to 15:00)", counts)
	}
	if starts[0] != "2026-03-04T10:00:00Z" || starts[5] != "2026-03-04T15:00:00Z" {
		t.Errorf("bucket starts = %v", starts)
	}
	if *got[1].Label != "11:00" {
		t.Errorf("filled bucket label = %q, want 11:00", *got[1].Label)
	}
	// A bucket after now (a future-dated row) is kept, never filled up to.
	future := buildTimelineBuckets(map[int64]int{
		start.Unix():                           4,
		start.Add(24 * 365 * time.Hour).Unix(): 1,
	}, 1)
	if got := fillTimelineGaps(future, 1, now); len(got) != 7 || got[6].Count != 1 {
		t.Errorf("future bucket: %d buckets, want 7 (10:00 to 15:00, then the future one)", len(got))
	}
	if out := fillTimelineGaps(nil, 1, now); len(out) != 0 {
		t.Errorf("empty series = %v, want empty", out)
	}
	// 7 days: 4-hour buckets, 08:00 to the one holding 19:00.
	four := start.Add(-2 * time.Hour)
	week := fillTimelineGaps(buildTimelineBuckets(map[int64]int{four.Unix(): 1}, 7), 7, start.Add(9*time.Hour))
	if len(week) != 3 {
		t.Errorf("7-day series = %d buckets, want 3 (08:00, 12:00, 16:00)", len(week))
	}
}
