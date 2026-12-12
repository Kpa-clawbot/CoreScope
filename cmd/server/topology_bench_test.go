package main

import (
	"database/sql"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkComputeAnalyticsTopology: 300 repeaters, 20,000 flood
// transmissions with 3-8 hop paths, 30% of them 1-byte (shared) hops.
func BenchmarkComputeAnalyticsTopology(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	conn, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL")
	if err != nil {
		b.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE transmissions (id INTEGER PRIMARY KEY, raw_hex TEXT, hash TEXT, first_seen TEXT,
			route_type INTEGER, payload_type INTEGER, payload_version INTEGER, decoded_json TEXT)`,
		`CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, observer_id TEXT, observer_name TEXT,
			direction TEXT, snr REAL, rssi REAL, score INTEGER, path_json TEXT, timestamp TEXT, raw_hex TEXT)`,
		`CREATE TABLE observers (idx INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, name TEXT, iata TEXT, inactive INTEGER)`,
		`CREATE TABLE nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT, frequency REAL)`,
		`CREATE TABLE schema_version (version INTEGER)`,
		`INSERT INTO schema_version (version) VALUES (1)`,
		`CREATE INDEX idx_tx_first_seen ON transmissions(first_seen)`,
	} {
		if _, err := conn.Exec(q); err != nil {
			b.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(1))
	keys := make([]string, 300)
	txn, _ := conn.Begin()
	for i := range keys {
		keys[i] = fmt.Sprintf("%04x%028x", i*211%65536, rng.Int63())
		txn.Exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, ?, 'Repeater')`, keys[i], fmt.Sprintf("R%d", i))
	}
	base := time.Now().UTC().Add(-time.Hour)
	for id := 1; id <= 20000; id++ {
		size := 4
		if rng.Intn(10) < 3 {
			size = 2
		}
		n := 3 + rng.Intn(6)
		path := "["
		for h := 0; h < n; h++ {
			if h > 0 {
				path += ","
			}
			path += `"` + keys[rng.Intn(len(keys))][:size] + `"`
		}
		path += "]"
		ts := base.Add(time.Duration(id) * 100 * time.Millisecond).Format(time.RFC3339)
		txn.Exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json)
			VALUES (?, 'aabb', ?, ?, 1, 2, 1, '{}')`, id, fmt.Sprintf("h%06d", id), ts)
		txn.Exec(`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp)
			VALUES (?, ?, ?, 'Obs', 'RX', -10, -80, 5, ?, ?)`, id, id, fmt.Sprintf("obs%d", id%20), path, ts)
	}
	txn.Commit()
	conn.Close()
	db, err := OpenDB(dbPath)
	if err != nil {
		b.Fatal(err)
	}
	defer db.conn.Close()
	store := NewPacketStore(db, &PacketStoreConfig{MaxMemoryMB: 500})
	if err := store.Load(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store.computeAnalyticsTopology("", "", TimeWindow{})
	}
}
