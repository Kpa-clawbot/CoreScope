package main

// The paged grouped history (#2563) and the memory-capped cold-load window
// (#2547) on both backends. Skips without $CORESCOPE_TEST_PG_DSN.

import (
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestGroupedHistoryPage_SameOnBothBackends(t *testing.T) {
	d := newDualTestDB(t)
	const day = 86400
	const base = 1767225600 // 2026-01-01T00:00:00Z
	const outOfRange = 999999999999
	d.exec(t, `INSERT INTO observers (idx, id, name, iata) VALUES
		(1, 'a', 'Alpha', 'AAA'), (2, 'b', 'Bravo', 'BBB'), (3, 'c', 'Charlie', 'AAA')`)
	d.exec(t, `INSERT INTO transmissions (id, hash, raw_hex, first_seen, scope_name) VALUES
		(1, 'mixed', 'aa', '2026-01-01T00:00:00Z', '#scope'),
		(2, 'tie', 'bb', '2026-01-01T00:00:00Z', NULL),
		(3, 'unheard', 'cc', '2026-01-04T00:00:00Z', NULL),
		(4, 'pathtie', 'dd', '2026-01-01T00:00:00Z', NULL),
		(5, 'invalid', 'ee', '2026-01-01T00:00:00Z', NULL),
		(6, 'mixedvalid', 'ff', '2026-01-01T00:00:00Z', NULL)`)
	// tx1 and tx2 tie on latest; tx4's two receptions tie on path length;
	// tx5 has only an epoch past 9999-12-31, which SQLite cannot format, so
	// it falls back to first_seen; tx6 mixes that epoch with a valid one.
	d.exec(t, `INSERT INTO observations (id, transmission_id, observer_idx, direction, path_json, timestamp, snr) VALUES
		(1, 1, 1, 'rx', '[]', ?, 1),
		(2, 1, 2, 'rx', '["aa","bb"]', ?, 7),
		(3, 2, 1, 'rx', '[]', ?, 2),
		(4, 4, 2, 'rx', '["cc"]', ?, 3),
		(5, 4, 3, 'rx', '["dd"]', ?, 4),
		(6, 4, 1, 'tx', '[]', ?, NULL),
		(7, 5, 1, 'rx', '[]', ?, 5),
		(8, 6, 3, 'rx', '[]', ?, 6),
		(9, 6, 1, 'rx', '["aa"]', ?, 8)`,
		base, base+2*day, base+2*day, base+day, base+day, base+day, outOfRange, base+day+3600, outOfRange)

	page := func(q PacketQuery) *PacketResult {
		t.Helper()
		return same(t, d, fmt.Sprintf("QueryGroupedPackets(%+v)", q), true, func(db *DB) (*PacketResult, error) {
			return db.QueryGroupedPackets(q)
		})
	}
	hashes := func(r *PacketResult) []string {
		out := make([]string, 0, len(r.Packets))
		for _, p := range r.Packets {
			out = append(out, p["hash"].(string))
		}
		return out
	}

	all := page(PacketQuery{Limit: 10})
	if want := []string{"unheard", "mixed", "tie", "mixedvalid", "pathtie", "invalid"}; all.Total != 6 || !slices.Equal(hashes(all), want) {
		t.Fatalf("order = %v (total %d), want %v", hashes(all), all.Total, want)
	}
	byHash := map[string]map[string]interface{}{}
	for _, p := range all.Packets {
		byHash[p["hash"].(string)] = p
	}
	for hash, want := range map[string]string{
		"unheard":    "2026-01-04T00:00:00Z",
		"mixed":      "2026-01-03T00:00:00.000Z",
		"tie":        "2026-01-03T00:00:00.000Z",
		"mixedvalid": "2026-01-02T01:00:00.000Z",
		"pathtie":    "2026-01-02T00:00:00.000Z",
		"invalid":    "2026-01-01T00:00:00Z",
	} {
		if got := byHash[hash]["latest"]; got != want {
			t.Errorf("%s latest = %v, want %s", hash, got, want)
		}
	}
	mixed := byHash["mixed"]
	if mixed["observer_id"] != "b" || mixed["path_json"] != `["aa","bb"]` || mixed["scope_name"] != "#scope" ||
		mixed["count"] != 2 || mixed["observer_count"] != 2 ||
		!reflect.DeepEqual(mixed["distinct_iatas"], []string{"AAA", "BBB"}) {
		t.Errorf("mixed group details: %#v", mixed)
	}
	// Equal path lengths: the lower observation id represents the group.
	pathtie := byHash["pathtie"]
	if pathtie["observer_id"] != "b" || pathtie["path_json"] != `["cc"]` || pathtie["count"] != 3 ||
		!reflect.DeepEqual(pathtie["distinct_iatas"], []string{"AAA", "BBB"}) {
		t.Errorf("pathtie group details: %#v", pathtie)
	}
	if got := byHash["unheard"]["distinct_iatas"]; !reflect.DeepEqual(got, []string{}) {
		t.Errorf("unheard distinct_iatas = %#v, want []", got)
	}

	// One-row pages walk the same order as one large page, on both
	// backends, through the tie and past the end.
	for _, q := range []PacketQuery{
		{},
		{Observer: "a", ExcludeTx: true},
		{Observer: "a", Region: "AAA", Since: "2026-01-02T00:00:00Z", Until: "2026-01-03T00:00:00Z"},
	} {
		q.Limit = 10
		want := page(q)
		if len(want.Packets) < 2 {
			t.Fatalf("%+v: too few groups to page (%d)", q, len(want.Packets))
		}
		var walked []string
		for off := 0; off <= len(want.Packets); off++ {
			q.Limit, q.Offset = 1, off
			r := page(q)
			if r.Total != want.Total {
				t.Fatalf("%+v: total %d, want %d", q, r.Total, want.Total)
			}
			walked = append(walked, hashes(r)...)
		}
		if !slices.Equal(walked, hashes(want)) {
			t.Fatalf("paged walk %v, want %v", walked, hashes(want))
		}
	}
}

func TestMemoryCapWindow_SameOnBothBackends(t *testing.T) {
	const numTx = 1500
	d := newDualTestDB(t)
	seed := func(name string, rw *sql.DB) {
		tx, err := rw.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for id := 1; id <= numTx; id++ {
			if _, err := tx.Exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version)
				VALUES (?, 'aabb', ?, '2026-01-01T00:00:00.000Z', 1, ?, 1)`, id, fmt.Sprintf("h%04d", id), 4+id%2); err != nil {
				t.Fatalf("seed %s tx %d: %v", name, id, err)
			}
			// Fan-out rises with age: the newest rows are cheap.
			for k := 0; k < (numTx-id)/300; k++ {
				if _, err := tx.Exec(`INSERT INTO observations (transmission_id, observer_idx, direction, path_json, timestamp)
					VALUES (?, ?, 'rx', '[]', 1767225600)`, id, k+1); err != nil {
					t.Fatalf("seed %s obs %d/%d: %v", name, id, k, err)
				}
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	seed("sqlite", d.sqliteRW)
	seed("postgres", d.pgRW)

	txBytes := estimateStoreTxBytesTypical(0)
	window := func(conds []string, maxPackets, budget int64) capWindow {
		t.Helper()
		return requireSame(t, d, fmt.Sprintf("memoryCapWindow(%v, %d, %d)", conds, maxPackets, budget), func(db *DB) (capWindow, error) {
			return (&PacketStore{db: db}).memoryCapWindow(conds, maxPackets, budget)
		})
	}

	// The budget, not maxPackets, ends the window, above the floor.
	w := window(nil, numTx, txBytes*1300)
	if !w.bound || w.txs <= minCapPackets || w.txs >= 1300 || w.startID != numTx-w.txs+1 || w.obs == 0 {
		t.Fatalf("budget-bound window = %+v", w)
	}
	// maxPackets ends it.
	if w := window(nil, 1200, 1<<40); !w.bound || w.txs != 1200 || w.startID != numTx-1199 {
		t.Fatalf("maxPackets-bound window = %+v", w)
	}
	// Every matching row fits: no bound.
	if w := window([]string{"t2.payload_type = 4"}, numTx, 1<<40); w.bound || w.txs != numTx/2 || w.startID != 2 {
		t.Fatalf("unbounded filtered window = %+v", w)
	}
	// A tiny budget still admits the floor.
	if w := window(nil, numTx, 1); !w.bound || w.txs != minCapPackets {
		t.Fatalf("floor window = %+v", w)
	}
}
