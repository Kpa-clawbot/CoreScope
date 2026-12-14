package main

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// The observer page shows the newest 20 reports. Several can have the
// same transmission but a different path, and SQL need not return them
// in the display order.
func recentPathFixture(t testing.TB) (*PacketStore, []*StoreObs) {
	t.Helper()
	db := setupTestDB(t)
	t.Cleanup(func() { db.conn.Close() })
	s := newStoreForAnalyticsTest()
	s.db = db
	s.apiResolvedPathLRU = make(map[int][]*string)
	s.byTxID[1] = &StoreTx{ID: 1, Hash: "one"}
	if _, err := db.conn.Exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen) VALUES (1, '00', 'one', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	var reports []*StoreObs
	for id := 21; id > 0; id-- {
		o := buildObsForTest(1, time.Unix(int64(id), 0), nil, "[]")
		o.ID = id
		reports = append(reports, o)
		if _, err := db.conn.Exec(`INSERT INTO observations (id, transmission_id, timestamp, resolved_path) VALUES (?1, 1, ?1, ?2)`,
			id, fmt.Sprintf(`["%02x",null]`, id)); err != nil {
			t.Fatal(err)
		}
	}
	return s, reports
}

func TestRecentPacketPathQueries(t *testing.T) {
	s, reports := recentPathFixture(t)
	reads := 0
	s.cacheLoadHook = func(string) { reads++ }
	check := func(label string, limit, want int) {
		t.Helper()
		reads = 0
		got := buildRecentPackets(s, reports, limit, s.byTxID)
		if len(got) != limit {
			t.Fatalf("%s: got %d reports, want %d", label, len(got), limit)
		}
		for i, row := range got {
			id := reports[i].ID
			path, ok := row["resolved_path"].([]*string)
			if row["id"] != id || !ok || len(path) != 2 || path[0] == nil || *path[0] != fmt.Sprintf("%02x", id) || path[1] != nil {
				t.Fatalf("%s: wrong path for observation %d: %v", label, id, row)
			}
		}
		if reads != want {
			t.Errorf("%s: got %d resolved path queries for %d reports, want %d", label, reads, limit, want)
		}
	}
	check("empty", 0, 0)
	check("cold", 20, 1)
	if _, ok := s.apiResolvedPathLRU[1]; ok {
		t.Error("cached a path past the display limit")
	}
	// Changing a cached row must not alter the response on a partial miss.
	mustExec(t, s.db, `UPDATE observations SET resolved_path = NULL WHERE id = 21`)
	s.lruDelete(3)
	s.lruDelete(5)
	check("mixed", 20, 1)
	check("warm", 20, 0)
}

func TestRecentPacketMissingPaths(t *testing.T) {
	s, reports := recentPathFixture(t)
	mustExec(t, s.db, `DELETE FROM observations WHERE id = 21`)
	mustExec(t, s.db, `UPDATE observations SET resolved_path = NULL WHERE id = 20`)
	mustExec(t, s.db, `UPDATE observations SET resolved_path = 'bad' WHERE id = 19`)
	reports[3].Timestamp = "invalid"
	reports[3].tsUnixNano.Store(0)
	got := buildRecentPackets(s, reports, 4, s.byTxID)
	if len(got) != 3 {
		t.Fatalf("got %d reports, want 3", len(got))
	}
	for _, row := range got {
		if _, ok := row["resolved_path"]; ok {
			t.Errorf("unexpected sibling path for observation %v", row["id"])
		}
	}
	if len(s.lruOrder) != 1 || s.lruOrder[0] != 19 {
		t.Errorf("only the non-NULL malformed path should be cached, got %v", s.lruOrder)
	}
	mustExec(t, s.db, `UPDATE observations SET resolved_path = '["new"]' WHERE id = 20`)
	got = buildRecentPackets(s, reports, 4, s.byTxID)
	if path, ok := got[1]["resolved_path"].([]*string); !ok || !slices.Equal(derefAll(path), []string{"new"}) {
		t.Error("a newly populated path was not returned")
	}
}

func BenchmarkRecentPacketPaths(b *testing.B) {
	for _, cold := range []int{20, 10, 0} {
		b.Run(fmt.Sprintf("misses-%d", cold), func(b *testing.B) {
			s, reports := recentPathFixture(b)
			buildRecentPackets(s, reports, 20, s.byTxID)
			reads := 0
			s.cacheLoadHook = func(string) { reads++ }
			b.ReportAllocs()
			for b.Loop() {
				for _, o := range reports[:cold] {
					s.lruDelete(o.ID)
				}
				buildRecentPackets(s, reports, 20, s.byTxID)
			}
			b.ReportMetric(float64(reads)/float64(b.N), "queries/op")
		})
	}
}
