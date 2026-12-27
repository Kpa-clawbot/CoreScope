package main

// #2501 on both backends: the memory-capped startup load keeps the newest
// transmissions (the start-id query) and sets loadCapEdge from the newest
// left-out row (MAX(first_seen) scanned as text and parsed by parseStoreTime),
// with the retention filter on last_seen in every query. Skips without
// $CORESCOPE_TEST_PG_DSN.

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestLoadChunked_MemoryCapNewestAndEdge_SameOnBothBackends(t *testing.T) {
	const numTx = 2500
	const retentionHours = 40 // 2400 minutes: ids 1..100 are past retention
	d := newDualTestDB(t)

	now := time.Now().UTC().Truncate(time.Second)
	age := func(id int) time.Time { return now.Add(-time.Duration(numTx-id) * time.Minute) }
	seed := func(name string, rw *sql.DB) {
		tx, err := rw.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO observers (idx, id, name, iata, last_seen, first_seen) VALUES (1, ?, 'Obs-1', 'SJC', ?, ?)`,
			fmt.Sprintf("%064X", 1), now.Format(time.RFC3339), age(0).Format(time.RFC3339)); err != nil {
			t.Fatalf("seed %s observer: %v", name, err)
		}
		for id := 1; id <= numTx; id++ {
			ts := age(id)
			if _, err := tx.Exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json, last_seen)
				VALUES (?, 'aabb', ?, ?, 1, 4, 1, ?, ?)`,
				id, fmt.Sprintf("h%04d", id), ts.Format("2006-01-02T15:04:05.000Z"), fmt.Sprintf(`{"pubKey":"pk%04d"}`, id), ts.Unix()); err != nil {
				t.Fatalf("seed %s tx %d: %v", name, id, err)
			}
			if _, err := tx.Exec(`INSERT INTO observations (id, transmission_id, observer_idx, direction, snr, rssi, score, path_json, timestamp)
				VALUES (?, ?, 1, 'rx', -10, -80, 5, '["aa","bb"]', ?)`, id, id, ts.Unix()); err != nil {
				t.Fatalf("seed %s obs %d: %v", name, id, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	seed("sqlite", d.sqliteRW)
	seed("postgres", d.pgRW)

	type capResult struct {
		N, MinID, MaxID int
		Edge            string
	}
	load := func(db *DB) (capResult, error) {
		if !db.hasLastSeen {
			return capResult{}, fmt.Errorf("hasLastSeen = false; the retention filter would not use last_seen")
		}
		store := NewPacketStore(db, &PacketStoreConfig{RetentionHours: retentionHours, MaxMemoryMB: 1})
		if err := store.LoadChunked(300); err != nil {
			return capResult{}, err
		}
		r := capResult{N: len(store.packets), MinID: int(^uint(0) >> 1), Edge: store.loadCapEdge}
		for _, tx := range store.packets {
			r.MinID = min(r.MinID, tx.ID)
			r.MaxID = max(r.MaxID, tx.ID)
		}
		return r, nil
	}
	r := requireSame(t, d, "capped LoadChunked", load)

	if r.N < 1000 || r.N >= numTx-100 {
		t.Fatalf("loaded %d transmissions, want the memory cap (1000..%d) to apply", r.N, numTx-101)
	}
	if r.MaxID != numTx || r.MinID != numTx-r.N+1 {
		t.Errorf("loaded ids %d..%d, want the newest %d: %d..%d", r.MinID, r.MaxID, r.N, numTx-r.N+1, numTx)
	}
	if want := age(numTx - r.N).Format(time.RFC3339); r.Edge != want {
		t.Errorf("loadCapEdge = %q, want %q (first_seen of the newest left-out row)", r.Edge, want)
	}
}
