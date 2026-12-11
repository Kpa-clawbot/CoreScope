package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// topologyStoreWith loads a store from rows of (route_type, payload_type,
// path_json) over two repeaters AQUA (0735bc...) and BETA (99aabb...).
// extraSQL runs after the base schema and nodes.
func topologyStoreWith(t *testing.T, rows [][3]interface{}, extraSQL ...string) *PacketStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	conn, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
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
		`INSERT INTO nodes (public_key, name, role) VALUES ('0735bc6dda4d1122aabbccdd', 'AQUA', 'Repeater')`,
		`INSERT INTO nodes (public_key, name, role) VALUES ('99aabb001122334455667788', 'BETA', 'Repeater')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	for _, q := range extraSQL {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, r := range rows {
		id := i + 1
		ts := base.Add(time.Duration(id) * time.Minute).Format(time.RFC3339)
		if _, err := conn.Exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json)
			VALUES (?, 'aabb', ?, ?, ?, ?, 1, '{}')`, id, fmt.Sprintf("h%04d", id), ts, r[0], r[1]); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp)
			VALUES (?, ?, 'obs1', 'Obs1', 'RX', -10, -80, 5, ?, ?)`, id, id, r[2], ts); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.conn.Close() })
	store := NewPacketStore(db, &PacketStoreConfig{MaxMemoryMB: 100})
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	return store
}

// Only flood paths list relays that transmitted: a direct-route path is the
// remaining route and TRACE path bytes are SNR values (firmware
// Mesh::removeSelfFromPath, docs/payloads.md). Neither counts in topology.
func TestTopologyCountsFloodPathsOnly(t *testing.T) {
	store := topologyStoreWith(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`}, // FLOOD, TXT_MSG: counts
		{2, 2, `["0735","99aa"]`}, // DIRECT: remaining route
		{3, 2, `["0735","99aa"]`}, // TRANSPORT_DIRECT
		{2, 9, `["0735","99aa"]`}, // TRACE: SNR bytes
	})
	result := store.computeAnalyticsTopology("", "", TimeWindow{})

	reps := result["topRepeaters"].([]map[string]interface{})
	if len(reps) != 2 {
		t.Fatalf("topRepeaters has %d entries, want AQUA and BETA", len(reps))
	}
	for _, e := range reps {
		if c := e["count"].(int); c != 1 {
			t.Errorf("%v counted %d times, want 1 (flood path only)", e["name"], c)
		}
	}
	total := 0
	for _, d := range result["hopDistribution"].([]map[string]interface{}) {
		total += d["count"].(int)
	}
	if total != 1 {
		t.Errorf("hopDistribution holds %d paths, want 1", total)
	}
}

func repeaterCounts(result map[string]interface{}) map[string]int {
	out := map[string]int{}
	for _, e := range result["topRepeaters"].([]map[string]interface{}) {
		name, _ := e["name"].(string)
		out[name] += e["count"].(int)
	}
	return out
}

// One uncertain hop drops the whole path from the identity statistics:
// AQUA's certain hop in a path with a shared prefix is not credited, while
// the path still counts in the hop-length statistics.
func TestTopologyDropsPathWithUncertainHop(t *testing.T) {
	store := topologyStoreWith(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`}, // both certain
		{1, 2, `["0735","ab11"]`}, // ab11 shared by two repeaters
	},
		`INSERT INTO nodes (public_key, name, role) VALUES ('ab11223344556677aabbccdd', 'NODE_A', 'Repeater')`,
		`INSERT INTO nodes (public_key, name, role) VALUES ('ab11887766554433aabbccdd', 'NODE_B', 'Repeater')`,
	)
	result := store.computeAnalyticsTopology("", "", TimeWindow{})

	if c := repeaterCounts(result)["AQUA"]; c != 1 {
		t.Errorf("AQUA counted %d times, want 1: the path with ab11 names nobody", c)
	}
	if n := len(result["topPairs"].([]map[string]interface{})); n != 1 {
		t.Errorf("topPairs has %d entries, want only AQUA|BETA", n)
	}
	for _, o := range result["perObserverReach"].(map[string]interface{}) {
		for _, ring := range o.(map[string]interface{})["rings"].([]map[string]interface{}) {
			for _, n := range ring["nodes"].([]map[string]interface{}) {
				if n["name"] == "AQUA" && n["count"].(int) != 1 {
					t.Errorf("reach counts AQUA %d times, want 1", n["count"])
				}
			}
		}
	}
	if got := result["avgHops"].(float64); got != 2 {
		t.Errorf("avgHops = %v, want 2: both paths count in hop statistics", got)
	}
}

// A prefix shared with a retired repeater (inactive_nodes, not in nodes) is
// not certain, as in certain liveness: AQUA's 2-byte paths name nobody while
// its 3-byte paths still count. One silent for longer than
// packetpath.RetiredRelayWindow does not matter.
func TestTopologyRetiredNamesakeIsNotCertain(t *testing.T) {
	for days, want := range map[int]int{13: 1, 15: 2} {
		store := topologyStoreWith(t, [][3]interface{}{
			{1, 2, `["0735","99aa"]`},
			{1, 2, `["0735bc","99aabb"]`},
		},
			`CREATE TABLE inactive_nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT)`,
			fmt.Sprintf(`INSERT INTO inactive_nodes (public_key, name, role, last_seen)
				VALUES ('0735ee0000000000aabbccdd', 'OLD', 'Repeater', strftime('%%Y-%%m-%%dT%%H:%%M:%%SZ', 'now', '-%d days'))`, days),
		)
		result := store.computeAnalyticsTopology("", "", TimeWindow{})
		if c := repeaterCounts(result)["AQUA"]; c != want {
			t.Errorf("namesake retired %d days ago: AQUA counted %d times, want %d", days, c, want)
		}
	}
}

// An advert's sender is no relay of it and a packet visits a node once, so a
// hop with such a prefix is another node: uncertain, as in live ingest.
func TestTopologyFollowsOneVisitRule(t *testing.T) {
	store := topologyStoreWith(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`},
		{1, 2, `["0735","99aa","0735"]`}, // AQUA twice
	})
	flood, advert := 1, 4
	store.mu.Lock() // Load still builds its indexes in the background
	store.packets = append(store.packets, &StoreTx{ID: 3, Hash: "own", RouteType: &flood, PayloadType: &advert,
		FirstSeen: store.packets[0].FirstSeen, PathJSON: `["99aa","0735"]`,
		DecodedJSON: `{"type":"ADVERT","pubKey":"0735BC6DDA4D1122AABBCCDD"}`}) // AQUA's own advert
	store.mu.Unlock()
	result := store.computeAnalyticsTopology("", "", TimeWindow{})
	if c := repeaterCounts(result); c["AQUA"] != 1 || c["BETA"] != 1 {
		t.Errorf("counts = %v, want AQUA 1 and BETA 1: only the first path is certain", c)
	}
}

// A region's Topology rests on the paths its own observers received, and its
// reach lists only them.
func TestTopologyRegionUsesItsOwnObservations(t *testing.T) {
	store := topologyStoreWith(t, [][3]interface{}{{1, 2, `["0735","99aa"]`}}, insGamma,
		`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Obs1', 'BRU'), ('obs2', 'Obs2', 'AMS')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp)
			VALUES (100, 1, 'obs2', 'Obs2', 'RX', 7, -60, 5, '["0735","cc33","99aa"]', '2026-01-01T00:01:00Z')`)
	result := store.computeAnalyticsTopology("BRU", "", TimeWindow{})
	if got := repeaterCounts(result); len(got) != 2 || got["AQUA"] != 1 || got["BETA"] != 1 {
		t.Errorf("BRU repeaters = %v, want AQUA and BETA once: GAMMA is only in the path AMS received", got)
	}
	b, err := json.Marshal(result["observers"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Obs1") || strings.Contains(string(b), "Obs2") {
		t.Errorf("BRU observers = %s, want Obs1 alone", b)
	}
	if got := repeaterCounts(store.computeAnalyticsTopology("ZZZ", "", TimeWindow{})); len(got) != 0 {
		t.Errorf("a region without observers lists %v", got)
	}
}
