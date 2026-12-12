package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mattn/go-sqlite3"
)

// Real SQL work, independent of the query planner's EXPLAIN wording or host speed.
func TestGroupedHistoryBoundsBestPathWork(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	const groups, fanout, limit = 100, 8, 2
	seedGroupedHistory(t, db, groups, fanout)

	var pathChecks int
	c, err := db.conn.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = c.Raw(func(driver any) error {
		return driver.(*sqlite3.SQLiteConn).RegisterFunc("length", func(path string) int {
			pathChecks++
			return len(path) // all fixture paths are ASCII
		}, false)
	})
	c.Close()
	if err != nil {
		t.Fatal(err)
	}

	page, err := db.QueryGroupedPackets(PacketQuery{Limit: limit, Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != groups || len(page.Packets) != limit || page.Packets[0]["path_json"] != `["aa","bb"]` {
		t.Fatalf("unexpected history page: %#v", page)
	}
	if pathChecks > limit*fanout {
		t.Fatalf("best-path checks = %d for %d returned groups, want at most %d", pathChecks, limit, limit*fanout)
	}
}

func TestGroupedHistoryPageDetails(t *testing.T) {
	for _, v3 := range []bool{false, true} {
		t.Run(fmt.Sprintf("v3=%t", v3), func(t *testing.T) {
			var db *DB
			if v3 {
				db = setupTestDB(t)
			} else {
				db = setupTestDBV2(t)
			}
			defer db.Close()
			mustExec(t, db, `ALTER TABLE transmissions ADD COLUMN scope_name TEXT`)
			db.hasScopeName = true
			mustExec(t, db, `INSERT INTO observers(idx,id,name,iata) VALUES(1,'a','Alpha','AAA'),(2,'b','Bravo','BBB');
				INSERT INTO transmissions(id,hash,raw_hex,first_seen,scope_name) VALUES
				(1,'mixed','aa','2026-01-01T00:00:00Z','#scope'),
				(2,'tie','bb','2026-01-01T00:00:00Z',NULL),
				(3,'unheard','cc','2026-01-04T00:00:00Z',NULL)`)
			const newest = "2026-01-03T00:00:00.000Z"
			if v3 {
				mustExec(t, db, `INSERT INTO observations(transmission_id,observer_idx,direction,path_json,timestamp,snr) VALUES
					(1,1,'rx','[]',unixepoch('2026-01-01'),1),
					(1,2,'rx','["aa","bb"]',unixepoch('2026-01-03'),7),
					(2,1,'rx','[]',unixepoch('2026-01-03'),2)`)
			} else {
				mustExec(t, db, `INSERT INTO observations(transmission_id,observer_id,observer_name,direction,path_json,timestamp,snr) VALUES
					(1,'a','Alpha','rx','[]','2026-01-01T00:00:00.000Z',1),
					(1,'b','Bravo','rx','["aa","bb"]',?,7),(2,'a','Alpha','rx','[]',?,2)`, newest, newest)
			}
			q := PacketQuery{Observer: "a", Region: "AAA", ExcludeTx: true, Limit: 1}
			if v3 {
				q.Since, q.Until = "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z"
			}
			page, err := db.QueryGroupedPackets(q)
			if err != nil || page.Total != 2 || len(page.Packets) != 1 {
				t.Fatalf("filtered page = %#v, error = %v", page, err)
			}
			row := page.Packets[0]
			if row["hash"] != "mixed" || row["latest"] != newest || row["count"] != 2 || row["observer_count"] != 2 ||
				row["observer_id"] != "b" || row["path_json"] != `["aa","bb"]` || row["scope_name"] != "#scope" ||
				row["snr"] != float64(7) || !slices.Equal(row["distinct_iatas"].([]string), []string{"AAA", "BBB"}) {
				t.Fatalf("wrong tied page or observation details: %#v", row)
			}
			all, err := db.QueryGroupedPackets(PacketQuery{Limit: 1})
			if err != nil || all.Total != 3 || len(all.Packets) != 1 || all.Packets[0]["hash"] != "unheard" || all.Packets[0]["latest"] != "2026-01-04T00:00:00Z" {
				t.Fatalf("no-observation fallback: %#v / %v", all, err)
			}
			q.Offset = 1
			next, err := db.QueryGroupedPackets(q)
			if err != nil || len(next.Packets) != 1 || next.Packets[0]["hash"] != "tie" {
				t.Fatalf("second tied page: %#v / %v", next, err)
			}
			q.Offset = 2
			empty, err := db.QueryGroupedPackets(q)
			if err != nil || empty.Total != 2 || len(empty.Packets) != 0 {
				t.Fatalf("past-end page = %#v, error = %v", empty, err)
			}
		})
	}
}

func TestGroupedHistoryMixedTimestampValidity(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mustExec(t, db, `INSERT INTO transmissions(id,hash,raw_hex,first_seen) VALUES
		(1,'mixed-time','aa','2026-01-01T00:00:00Z'),(2,'invalid-time','bb','2026-01-01T00:00:00Z');
		INSERT INTO observations(transmission_id,timestamp) VALUES (1,unixepoch('2026-01-03')),(1,999999999999),(2,999999999999)`)
	page, err := db.QueryGroupedPackets(PacketQuery{Limit: 2})
	if err != nil || page.Total != 2 || len(page.Packets) != 2 {
		t.Fatalf("invalid timestamp history: %#v / %v", page, err)
	}
	if page.Packets[0]["hash"] != "mixed-time" || page.Packets[0]["latest"] != "2026-01-03T00:00:00.000Z" || page.Packets[1]["latest"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("valid timestamp or fallback lost: %#v", page.Packets)
	}
}

// SQLite can format a numeric epoch stored as a BLOB, but MAX sorts it
// after every numeric value, even when that reception was much older.
func TestGroupedHistoryImportedTimestampStorageClasses(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mustExec(t, db, `INSERT INTO transmissions(id,hash,raw_hex,first_seen) VALUES
		(1,'mixed','aa','2000-01-01T00:00:00Z'),(2,'numeric','bb','2000-01-01T00:00:00Z');
		INSERT INTO observations(transmission_id,timestamp) VALUES
		(1,1700000000),(1,CAST('1000000000' AS BLOB)),(2,1200000000)`)
	page, err := db.QueryGroupedPackets(PacketQuery{Limit: 2})
	if err != nil || page.Total != 2 || len(page.Packets) != 2 {
		t.Fatalf("imported timestamp history: %#v / %v", page, err)
	}
	if page.Packets[0]["hash"] != "mixed" || page.Packets[0]["latest"] != "2023-11-14T22:13:20.000Z" {
		t.Fatalf("expected the 2023 reception first, got %#v", page.Packets)
	}
}

func seedGroupedHistory(t testing.TB, db *DB, groups, fanout int) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.conn.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<16)
		INSERT INTO observers(idx,id,name,iata)
		SELECT i,printf('obs-%02d',i),printf('Receiver %d',i),printf('R%02d',i) FROM n`)
	exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO transmissions(id,hash,raw_hex,first_seen)
		SELECT i,printf('%016x',i),'aa','2023-11-14T00:00:00Z' FROM n`, groups)
	exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO observations(transmission_id,observer_idx,direction,path_json,timestamp,snr)
		SELECT t.id,1+n.i%16,'rx',CASE WHEN n.i=1 THEN '["aa","bb"]' ELSE '[]' END,1700000000+t.id+n.i,n.i%12
		FROM transmissions t CROSS JOIN n`, fanout)
}

func BenchmarkGroupedPacketHistory(b *testing.B) {
	db := setupTestDB(b)
	defer db.Close()
	const groups = 6000
	seedGroupedHistory(b, db, groups, 65)
	for _, limit := range []int{1, 50, 5000} {
		b.Run(fmt.Sprintf("page-%d", limit), func(b *testing.B) {
			q := PacketQuery{Since: "2023-11-13T00:00:00Z", Limit: limit}
			b.ReportAllocs()
			for b.Loop() {
				page, err := db.QueryGroupedPackets(q)
				if err != nil || page.Total != groups || len(page.Packets) != limit {
					b.Fatalf("history page = %#v, error = %v", page, err)
				}
			}
		})
	}
}
