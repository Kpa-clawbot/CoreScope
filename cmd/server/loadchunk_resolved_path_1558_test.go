package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// createTestDBWithRelays creates a fixture DB containing numTx old
// transmissions (48h ago, outside any default hot window), each observed over
// the given repeaters.
func createTestDBWithRelays(t *testing.T, numTx int, relayPubkeys []string) string {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")

	conn, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	exec := func(s string, args ...interface{}) {
		if _, err := conn.Exec(s, args...); err != nil {
			t.Fatalf("setup exec failed: %v\nSQL: %s", err, s)
		}
	}

	exec(`CREATE TABLE transmissions (
		id INTEGER PRIMARY KEY,
		raw_hex TEXT, hash TEXT, first_seen TEXT,
		route_type INTEGER, payload_type INTEGER, payload_version INTEGER,
		decoded_json TEXT
	)`)
	exec(`CREATE TABLE observations (
		id INTEGER PRIMARY KEY,
		transmission_id INTEGER,
		observer_id TEXT, observer_name TEXT,
		direction TEXT, snr REAL, rssi REAL, score INTEGER,
		path_json TEXT, timestamp TEXT,
		raw_hex TEXT,
		resolved_path TEXT
	)`)
	exec(`CREATE TABLE observers (idx INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, name TEXT, iata TEXT, inactive INTEGER)`)
	exec(`CREATE TABLE nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT, first_seen TEXT, frequency REAL)`)
	exec(`CREATE TABLE schema_version (version INTEGER)`)
	exec(`INSERT INTO schema_version (version) VALUES (1)`)
	exec(`CREATE INDEX idx_tx_first_seen ON transmissions(first_seen)`)

	hops := make([]string, len(relayPubkeys))
	for i, pk := range relayPubkeys {
		exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, ?, 'repeater')`, pk, fmt.Sprintf("Relay %d", i))
		hops[i] = strings.ToUpper(pk[:4])
	}
	pathJSON, err := json.Marshal(hops)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	for i := 0; i < numTx; i++ {
		ts := now.Add(-48 * time.Hour).Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		hash := fmt.Sprintf("hash1558_%d", i)
		exec("INSERT INTO transmissions VALUES (?,?,?,?,0,4,1,?)",
			i+1, "aa", hash, ts, `{}`)
		exec("INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp, raw_hex) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
			i+1, i+1, "obs1", "Obs1", "RX", -10.0, -80.0, 5, string(pathJSON), ts, "")
	}
	return dbPath
}

// Issue #1558: loadChunk must index the relay hops of the transmissions it
// backfills as Load does. Without it the per-node stats collapse after a
// restart for any node that appears as a relay rather than as an endpoint.
func TestLoadChunk_IndexesRelayHops_Issue1558(t *testing.T) {
	// Neither relay is an endpoint pubkey in decoded_json.
	relayPK1 := "1111111111111111111111111111111111111111111111111111111111111111"
	relayPK2 := "2222222222222222222222222222222222222222222222222222222222222222"

	dbPath := createTestDBWithRelays(t, 3, []string{relayPK1, relayPK2})

	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.conn.Close()

	store := NewPacketStore(db, &PacketStoreConfig{
		RetentionHours:  72,
		HotStartupHours: 1, // initial Load should NOT pick up 48h-old fixture rows
	})
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	// Confirm the fixture rows are outside the hot window — Load() must
	// not have already populated byNode for the relay pubkeys; otherwise
	// the test would not actually be exercising loadChunk.
	if len(store.byNode[relayPK1]) != 0 {
		t.Fatalf("setup: Load() unexpectedly picked up 48h-old rows; "+
			"byNode[relayPK1]=%d entries (expected 0)", len(store.byNode[relayPK1]))
	}

	// Trigger background backfill of the 48h-old window via loadChunk —
	// this is the code path under test.
	chunkStart := time.Now().UTC().Add(-72 * time.Hour)
	chunkEnd := time.Now().UTC().Add(-1 * time.Hour)
	if err := store.loadChunk(chunkStart, chunkEnd); err != nil {
		t.Fatalf("loadChunk failed: %v", err)
	}

	// Sanity: loadChunk did merge the transmissions into the slice.
	if len(store.packets) != 3 {
		t.Fatalf("loadChunk should have merged 3 transmissions; got %d", len(store.packets))
	}

	for _, relayPK := range []string{relayPK1, relayPK2} {
		got := len(store.byNode[relayPK])
		if got != 3 {
			t.Errorf("byNode[%s]: got %d transmissions, want 3 — "+
				"loadChunk dropped the relay hops "+
				"(issue #1558)",
				relayPK, got)
		}
	}
}
