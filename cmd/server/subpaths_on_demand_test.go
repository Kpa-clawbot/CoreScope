package main

import (
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// Subpaths are counted per request from the stored paths rather than kept in
// a key -> transmissions index. These tests pin the counts the index gave:
// every contiguous run of 2-8 hops, whatever the case of its hops.

// seedRepeaters adds a repeater for each hop prefix, named after it, so a path
// of these prefixes is certain and reads as it was sent.
func seedRepeaters(t *testing.T, db *DB, prefixes ...string) {
	t.Helper()
	for _, p := range prefixes {
		key := p + strings.Repeat("f", 64-len(p))
		if _, err := db.conn.Exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, ?, 'repeater')`, key, p); err != nil {
			t.Fatal(err)
		}
	}
}

func setupSubpathCountDB(t *testing.T) *DB {
	t.Helper()
	db := setupTestDB(t)
	now := time.Now().UTC()
	seen := now.Add(-time.Hour).Format(time.RFC3339)
	epoch := now.Add(-time.Hour).Unix()
	db.conn.Exec(`INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count)
		VALUES ('obs1', 'Observer One', 'SJC', ?, '2025-01-01T00:00:00Z', 100)`, seen)
	seedRepeaters(t, db, "aa", "bb", "cc", "dd", "01", "02", "03", "04", "05", "06", "07", "08", "09")
	paths := []string{
		`["AA","bb","dd"]`, // mixed case
		`["aa","bb"]`,
		`["01","02","03","04","05","06","07","08","09"]`, // longer than 8
		`["cc"]`, // one hop: no subpaths, not a path for the totals
	}
	for i, pj := range paths {
		db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
			VALUES ('01', ?, ?, 1, 4, '{}')`, "subpath_count_"+string(rune('a'+i)), seen)
		db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
			VALUES (?, 1, 10.0, -90, ?, ?)`, i+1, pj, epoch)
	}
	return db
}

func subpathCounts(t *testing.T, r map[string]interface{}) (map[string]int, int) {
	t.Helper()
	out := map[string]int{}
	for _, sp := range r["subpaths"].([]map[string]interface{}) {
		out[sp["path"].(string)] = sp["count"].(int)
	}
	return out, r["totalPaths"].(int)
}

func loadedSubpathStore(t *testing.T) *PacketStore {
	t.Helper()
	db := setupSubpathCountDB(t)
	t.Cleanup(func() { db.Close() })
	store := NewPacketStore(db, nil)
	trustOneByteHops(store) // 1-byte hops; the default (2) would ignore them
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	if !store.WaitIndexesReady(5 * time.Second) {
		t.Fatal("indexes never became ready")
	}
	return store
}

func TestSubpathCountsCaseFolded(t *testing.T) {
	store := loadedSubpathStore(t)
	counts, total := subpathCounts(t, store.GetAnalyticsSubpathsWithWindow("", 2, 2, 100, TimeWindow{}))
	if total != 3 {
		t.Errorf("totalPaths = %d, want 3 (the one-hop path is not counted)", total)
	}
	if counts["aa → bb"] != 2 {
		t.Errorf(`"aa → bb" = %d, want 2 (once in each of two paths): %v`, counts["aa → bb"], counts)
	}
	if counts["bb → dd"] != 1 {
		t.Errorf(`"bb → dd" = %d, want 1`, counts["bb → dd"])
	}
}

func TestSubpathCountsStopAtEightHops(t *testing.T) {
	store := loadedSubpathStore(t)
	counts, _ := subpathCounts(t, store.GetAnalyticsSubpathsWithWindow("", 8, 20, 100, TimeWindow{}))
	if len(counts) != 2 {
		t.Errorf("runs of 8+ hops: %v, want the two 8-hop runs of the 9-hop path only", counts)
	}
}

func TestSubpathBulkMatchesSingle(t *testing.T) {
	store := loadedSubpathStore(t)
	groups := []subpathGroup{{2, 2, 50}, {3, 3, 50}, {4, 8, 50}}
	bulk := store.GetAnalyticsSubpathsBulkWithWindow("", groups, TimeWindow{})
	store.cacheMu.Lock()
	store.subpathCache = map[string]*cachedResult{}
	store.cacheMu.Unlock()
	for i, g := range groups {
		b, bt := subpathCounts(t, bulk[i])
		s, st := subpathCounts(t, store.GetAnalyticsSubpathsWithWindow("", g.MinLen, g.MaxLen, g.Limit, TimeWindow{}))
		if bt != st || len(b) != len(s) {
			t.Fatalf("group %v: bulk %d paths %v, single %d paths %v", g, bt, b, st, s)
		}
		for k, v := range s {
			if b[k] != v {
				t.Errorf("group %v: %q bulk %d single %d", g, k, b[k], v)
			}
		}
	}
}

func TestSubpathDetailCountsPaths(t *testing.T) {
	store := loadedSubpathStore(t)
	for _, hops := range [][]string{{"aa", "bb"}, {"AA", "BB"}} {
		d := store.GetSubpathDetail(hops, "", TimeWindow{})
		if got := d["totalMatches"].(int); got != 2 {
			t.Errorf("detail %v: totalMatches = %d, want 2", hops, got)
		}
	}
	if got := store.GetSubpathDetail([]string{"01", "02", "03", "04", "05", "06", "07", "08", "09"}, "", TimeWindow{})["totalMatches"].(int); got != 0 {
		t.Errorf("a 9-hop run is not a subpath; totalMatches = %d, want 0", got)
	}
	if got := store.GetSubpathDetail([]string{"zz", "yy"}, "", TimeWindow{})["totalMatches"].(int); got != 0 {
		t.Errorf("unknown subpath: totalMatches = %d, want 0", got)
	}
}

// The totals the percentages divide by are counted with the subpaths, so
// evicted transmissions drop out of them.
func TestEvictStaleDropsEvictedPathsFromTotals(t *testing.T) {
	now := time.Now().UTC()
	store := makeTestStore(10, now.Add(-48*time.Hour), 0)
	flood := packetpath.RouteFlood
	for _, tx := range store.packets {
		tx.RouteType = &flood
	}
	countPaths := func() int {
		pm := buildPrefixMap([]nodeInfo{
			{PublicKey: "aa11223344556677", Role: "repeater"},
			{PublicKey: "bb11223344556677", Role: "repeater"},
			{PublicKey: "cc11223344556677", Role: "repeater"},
		})
		pm.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 1} // makeTestStore paths are 1-byte hops
		_, counted, _ := store.tallyRoutes(pathScope{}, []subpathGroup{{MinLen: 2, MaxLen: 8, Limit: 10}}, newRouteNodes(pm))
		return counted
	}
	if total := countPaths(); total != 10 {
		t.Fatalf("fixture: totalPaths = %d, want 10", total)
	}
	for i := 5; i < 10; i++ {
		store.packets[i].FirstSeen = now.Add(-time.Hour).Format(time.RFC3339)
	}
	store.retentionHours = 24
	if n := store.EvictStale(); n != 5 {
		t.Fatalf("evicted %d, want 5", n)
	}
	if total := countPaths(); total != 5 {
		t.Errorf("totalPaths = %d after evicting 5 of 10, want 5", total)
	}
}
