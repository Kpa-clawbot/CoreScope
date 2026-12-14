package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

func TestObserverWindowDirectionCounts(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	now := time.Now().UTC().Add(-time.Hour)
	mustExec(t, db, "INSERT INTO observers (idx, id) VALUES (1, 'sample'), (2, 'other')")
	mustExec(t, db, "INSERT INTO transmissions (id, raw_hex, hash, first_seen, payload_type, route_type) VALUES (1, '00', 'sample', ?, 4, 1)", now.Format(time.RFC3339))
	// One transmission heard over more paths than the recent list can show.
	for i := 1; i <= 21; i++ {
		mustExec(t, db, "INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp) VALUES (1, 1, 'rx', ?, ?)",
			fmt.Sprintf(`["%02x"]`, i), now.Unix()+int64(i))
	}
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp) VALUES
		(1, 1, 'tx', '[]', ?1), (1, 1, NULL, '["aa"]', ?1),
		(1, 1, 'other', '["bb"]', ?1), (1, 2, 'tx', '[]', ?1),
		(1, 1, 'rx', '["cc"]', ?2)`, now.Unix(), now.Add(-48*time.Hour).Unix())
	srv := NewServer(db, &Config{}, NewHub())
	srv.store = phdLoadedStore(t, db)
	router := setupTestRouter(srv)
	check := func(query string, rx, tx, unknown int) {
		t.Helper()
		var got struct {
			Reports       map[string]int `json:"reportsByDirection"`
			Timeline      []TimeBucket
			RecentPackets []any
		}
		getJSON(t, router, "/api/observers/"+query, &got)
		want := map[string]int{"rx": rx, "tx": tx, "unknown": unknown}
		if !maps.Equal(got.Reports, want) {
			t.Errorf("%s reportsByDirection = %v, want %v", query, got.Reports, want)
		}
		total := 0
		for _, bucket := range got.Timeline {
			total += bucket.Count
		}
		if total != rx+tx+unknown || len(got.RecentPackets) != min(total, 20) {
			t.Errorf("%s timeline total %d, recent length %d", query, total, len(got.RecentPackets))
		}
	}
	check("sample/analytics?days=1", 21, 1, 2)
	check("sample/analytics?days=7", 22, 1, 2)
	check("other/analytics?days=1", 0, 1, 0)
	check("empty/analytics?days=1", 0, 0, 0)
}

func TestObserverAnalyticsReceptionCharts(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	mixed := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	sent := mixed.Add(time.Hour)
	legacy := mixed.Add(-21 * time.Hour)
	old := mixed.Add(-25 * time.Hour)
	mustExec(t, db, `INSERT INTO observers (idx, id) VALUES (1, 'observer'), (2, 'other')`)
	mustExec(t, db, `INSERT INTO nodes (public_key, name, role) VALUES (?1, 'relay', 'repeater')`, chC)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, payload_type, route_type, decoded_json) VALUES
		(1, '00', 'mixed', ?1, 4, 1, '{"pubKey":"a1"}'),
		(2, '01', 'sent', ?2, 2, 1, '{"srcHash":"c1"}'),
		(3, '02', 'legacy', ?3, 5, 1, '{}')`, mixed.Format(time.RFC3339), sent.Format(time.RFC3339), old.Format(time.RFC3339))
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, direction, snr, path_json, timestamp) VALUES
		(1, 1, 'tx',  8,    '["ba","bb"]', ?1),
		(1, 1, 'rx', -6,    '[]', ?1 + 60),
		(2, 1, 'tx', 14,    '["cc"]', ?2),
		(2, 2, 'rx', 18,    '["cd"]', ?2),
		(3, 1, NULL,  0,    '["dd"]', ?3),
		(3, 1, '',    NULL, '["dd","ee","40aa"]', ?3 + 60),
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
	// Directly heard (Heard By rule): the legacy flood path ends in the
	// relay's 2-byte hop, the mixed advert reached this observer with no hops.
	if nodes := nonzero(got.NodesTimeline); !slices.Equal(nodes, []int{1, 1}) {
		t.Errorf("nodesTimeline counts = %v, want [1 1] (the legacy last relay, then the zero-hop advert sender)", nodes)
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
		buildObsForTest(1, now, f(-0.5), "[]"), // bucket -2, not 0 (truncation)
		buildObsForTest(1, now, f(-2.5), "[]"), // bucket -4, not -2 (truncation)
		buildObsForTest(1, now, f(-4.0), "[]"), // bucket -4
		buildObsForTest(1, now, f(0), "[]"),    // bucket 0
		buildObsForTest(1, now, f(-2.0), "[]"), // bucket -2: the lower edge belongs to its bucket
		buildObsForTest(1, now, f(2.0), "[]"),  // bucket 2
		buildObsForTest(1, now, nil, "[]"),     // no SNR → skip
	}
	got := buildSnrDistribution(filtered)
	want := []SnrDistributionEntry{{Range: "-4 to -2", Count: 2}, {Range: "-2 to 0", Count: 3}, {Range: "0 to 2", Count: 1}, {Range: "2 to 4", Count: 1}, {Range: "12 to 14", Count: 2}}
	if len(got) != len(want) {
		t.Fatalf("snr entries = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("snr[%d] = %+v, want %+v", i, got[i], want[i])
		}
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

// TestBuildNodesTimelineDistinct asserts that the nodes timeline counts the
// nodes the observer heard directly, by the Heard By rule (directHeardNode):
// the last hop of a flood path when it is at least 2 bytes and names one
// node, and the sender of an advert with no hops. 1-byte hops, earlier hops,
// direct routes, 1-byte sender hashes and the observer itself do not count.
func TestBuildNodesTimelineDistinct(t *testing.T) {
	advert, txt := payloadTypeAdvert, 2
	flood, direct, transport := packetpath.RouteFlood, packetpath.RouteDirect, packetpath.RouteTransportFlood
	sender := "5c5c" + strings.Repeat("4", 60)
	txByID := map[int]*StoreTx{
		1: {ID: 1, PayloadType: &txt, RouteType: &flood, DecodedJSON: `{"srcHash":"5c","destHash":"40"}`},
		2: {ID: 2, PayloadType: &advert, RouteType: &flood, DecodedJSON: `{"pubKey":"` + sender + `"}`},
		3: {ID: 3, PayloadType: &advert, RouteType: &direct, DecodedJSON: `{"pubKey":"` + chA + `","signatureValid":false}`},
		4: {ID: 4, PayloadType: &txt, RouteType: &direct},
		5: {ID: 5, PayloadType: &advert, RouteType: &direct, DecodedJSON: `{"pubKey":"` + chB + `"}`},
		6: {ID: 6, PayloadType: &txt, RouteType: &transport},
	}
	base := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	obs := func(id, tx int, observer, path string) *StoreObs {
		o := buildObsForTest(tx, base.Add(time.Duration(id)*time.Minute), nil, path)
		o.ID, o.ObserverID = id, observer
		return o
	}
	filtered := []*StoreObs{
		obs(1, 1, "obs", `["40aa"]`),      // chC
		obs(2, 1, "obs", `["67"]`),        // 1-byte hop: not counted
		obs(3, 1, "obs", `["67f4"]`),      // chB
		obs(4, 1, "obs", `["40aa","67"]`), // last hop 1 byte; 40aa is not the direct one
		obs(5, 2, "obs", `[]`),            // advert with no hops: its sender
		obs(6, 1, "obs", `[]`),            // zero-hop text: sender is a 1-byte hash only
		obs(7, 4, "obs", `["40aa"]`),      // direct route: the path lists hops still to come
		obs(8, 3, "obs", `[]`),            // advert with a failed signature
		obs(9, 5, "obs", `[]`),            // chB again, as a zero-hop advert: same node
		obs(11, 6, "obs", `["40aa"]`),     // transport flood: chC again
		obs(10, 1, chC, `["40aa"]`),       // observer chC hearing its own retransmission
	}
	got := buildNodesTimeline(filtered, 1, txByID, chPM())
	if len(got) != 1 || got[0].Count != 3 {
		t.Fatalf("nodes timeline = %+v, want one bucket with 3 (chC, chB, advert sender)", got)
	}
	if got := buildNodesTimeline(filtered[10:], 1, txByID, chPM()); len(got) != 1 || got[0].Count != 0 {
		t.Errorf("observer hearing itself = %+v, want 0", got)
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
