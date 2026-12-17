package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestPgObserverComparisonMatchesSQLite: the observer comparison (#2492) gives
// the same peers, counts, SNR deltas and order on both backends. The seed
// covers every direction state (NULL, ”, 'rx', 'tx'), NULL SNRs, readings
// outside the 24-hour window, an inactive observer, and labels that differ
// only in ASCII case or start with a non-ASCII letter, tied on shared count,
// so the NOCASE order and its Postgres form must agree. SNRs are whole or
// half dB, so the averages are exact on both.
func TestPgObserverComparisonMatchesSQLite(t *testing.T) {
	d := newDualTestDB(t)
	for _, o := range [][]any{
		{1, "ref", "Reference", "AAA", 0},
		{2, "p-zed", "zed", "BBB", nil},
		{3, "p-alpha", "Alpha", "AAA", 0},
		{4, "p-beta", "beta", " bbb ", 0},
		{5, "p-umlaut", "Ärger", "BBB", 0},
		{6, "p-noname", "", "CCC", 0},
		{7, "p-inactive", "Inactive", "AAA", 1},
		{8, "p-Beta", "Beta", "BBB", 0},
	} {
		d.exec(t, `INSERT INTO observers (idx, id, name, iata, inactive) VALUES (?,?,?,?,?)`, o...)
	}
	for id := 1; id <= 8; id++ {
		d.exec(t, `INSERT INTO transmissions (id, raw_hex, hash, first_seen) VALUES (?, '00', ?, '2026-11-01T00:00:00Z')`,
			id, "cmp"+string(rune('0'+id)))
	}
	now := time.Now().Unix()
	obsID := 0
	add := func(tx, idx int, direction, snr any, at int64) {
		t.Helper()
		obsID++
		// A distinct path per row: the dedup index keys on it.
		d.exec(t, `INSERT INTO observations (id, transmission_id, observer_idx, direction, snr, timestamp, path_json) VALUES (?,?,?,?,?,?,?)`,
			obsID, tx, idx, direction, snr, at, fmt.Sprintf(`["%02x"]`, obsID))
	}
	add(1, 1, nil, -8.0, now-60)
	add(1, 1, "rx", -4.0, now-50)
	add(1, 2, "rx", 0.0, now-40)
	add(1, 2, "", 2.0, now-30)
	add(1, 2, "tx", 70.0, now-20)
	add(1, 3, "rx", -6.0, now-10)
	add(2, 1, "rx", 4.0, now-10)
	add(2, 2, nil, -1.0, now-10)
	add(2, 3, "rx", nil, now-10)
	add(3, 1, "rx", 5.5, now-10)
	add(3, 4, "rx", 1.5, now-10)
	add(3, 5, "rx", 2.0, now-10)
	add(3, 6, "rx", 3.0, now-10)
	add(3, 8, "rx", 0.5, now-10)
	add(3, 7, "rx", 9.0, now-10)
	add(4, 1, "tx", 7.0, now-10)
	add(4, 4, "rx", 2.0, now-10)
	add(5, 5, "rx", 4.0, now-10)
	add(6, 1, "rx", 1.0, now-25*3600)
	add(6, 2, "rx", 1.0, now-25*3600)
	add(7, 1, "rx", 1.0, now+3600)
	add(7, 3, "rx", 1.0, now+3600)

	ctx := context.Background()
	got := requireSame(t, d, "queryObserverComparison", func(db *DB) (*observerComparisonResponse, error) {
		return NewServer(db, &Config{}, NewHub()).queryObserverComparison(ctx, "ref")
	})
	if got.ReferenceTotal != 3 {
		t.Errorf("referenceTotal = %d, want 3", got.ReferenceTotal)
	}
	var order []string
	for _, p := range got.Peers {
		order = append(order, p.ID)
	}
	// Two shared first (zed: 2, Alpha: 2, by label), then the one-shared
	// peers in NOCASE label order with ties on id ("beta" = "Beta"), the
	// non-ASCII label last, and the unnamed observer labelled by its id.
	want := []string{"p-alpha", "p-zed", "p-Beta", "p-beta", "p-noname", "p-umlaut"}
	if len(order) != len(want) {
		t.Fatalf("peers = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("peers = %v, want %v", order, want)
		}
	}
}

// TestPgGetNodesRegionCountsReceivedAdverts: the region filter of GetNodes
// counts only adverts an observer in the region received (#2497); one it
// transmitted itself (direction 'tx') does not place the node there. A NULL
// direction is a legacy reception. Same nodes on both backends.
func TestPgGetNodesRegionCountsReceivedAdverts(t *testing.T) {
	d := newDualTestDB(t)
	const (
		pkRx     = "a100000000000000000000000000000000000000000000000000000000000001"
		pkTxOnly = "a200000000000000000000000000000000000000000000000000000000000002"
		pkLegacy = "a300000000000000000000000000000000000000000000000000000000000003"
	)
	for _, pk := range []string{pkRx, pkTxOnly, pkLegacy} {
		d.exec(t, `INSERT INTO nodes (public_key, name, role, last_seen, first_seen) VALUES (?, ?, 'repeater', '2026-11-01T00:00:00Z', '2026-10-01T00:00:00Z')`,
			pk, "n-"+pk[:4])
	}
	d.exec(t, `INSERT INTO observers (idx, id, name, iata) VALUES (1, 'sjc', 'SJC', 'SJC'), (2, 'sfo', 'SFO', 'SFO')`)
	for i, a := range [][]any{
		{pkRx, 1, "rx"},
		{pkTxOnly, 1, "tx"},
		{pkTxOnly, 2, "rx"}, // received, but outside the region asked for
		{pkLegacy, 1, nil},
	} {
		d.exec(t, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, payload_type, from_pubkey) VALUES (?, '1100', ?, '2026-11-01T00:00:00Z', 4, ?)`,
			i+1, "adv"+string(rune('a'+i)), a[0])
		d.exec(t, `INSERT INTO observations (id, transmission_id, observer_idx, direction, timestamp) VALUES (?, ?, ?, ?, 1761955200)`,
			i+1, i+1, a[1], a[2])
	}
	got := requireSame(t, d, "GetNodes region", func(db *DB) ([]string, error) {
		nodes, _, _, err := db.GetNodes(NodeQuery{Region: "sjc", Limit: 50})
		var keys []string
		for _, n := range nodes {
			keys = append(keys, n["public_key"].(string))
		}
		return keys, err
	})
	if len(got) != 2 || got[0] == pkTxOnly || got[1] == pkTxOnly {
		t.Fatalf("region SJC nodes = %v, want %s and %s (not the tx-only %s)", got, pkRx, pkLegacy, pkTxOnly)
	}
}
