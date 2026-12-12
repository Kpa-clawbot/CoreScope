package main

import (
	"testing"
	"time"
)

// Channel messages show the latest reception (#1366). REST has it from
// LatestSeen; a live message takes it from the broadcast's observed_at (this
// reception), and a browser-decrypted channel from the /api/packets row's
// latest. A late reception of an old packet must carry its own time there,
// not the packet's first_seen.
func TestChannelMessageTimeIsTheLatestReception(t *testing.T) {
	db := setupChannelScopeDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}

	var txID int
	var firstSeen string
	if err := db.conn.QueryRow(`SELECT id, first_seen FROM transmissions WHERE hash = ?`, chScopeHashUnknown).Scan(&txID, &firstSeen); err != nil {
		t.Fatalf("lookup tx: %v", err)
	}
	obsMax := db.GetMaxObservationID()
	late := time.Now().UTC().Truncate(time.Second)
	if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		VALUES (?, 1, 3.0, -110, '["aa"]', ?)`, txID, late.Unix()); err != nil {
		t.Fatalf("insert obs: %v", err)
	}
	maps := store.IngestNewObservations(obsMax, 100)

	var observedAt interface{}
	for _, bm := range maps {
		if bm["hash"] != chScopeHashUnknown {
			continue
		}
		pkt, _ := bm["packet"].(map[string]interface{})
		observedAt = pkt["observed_at"]
		if bm["observed_at"] != observedAt {
			t.Errorf("top-level observed_at %v != packet.observed_at %v", bm["observed_at"], observedAt)
		}
	}
	got, _ := observedAt.(string)
	ts, err := time.Parse(time.RFC3339, got)
	if err != nil || !ts.Equal(late) {
		t.Fatalf("broadcast observed_at = %#v, want the late reception %s (first_seen %s)", observedAt, late.Format(time.RFC3339), firstSeen)
	}

	store.mu.RLock()
	tx := store.byHash[chScopeHashUnknown]
	row := txToMap(tx)
	store.mu.RUnlock()
	if row["latest_seen"] != observedAt || row["first_seen"] == row["latest_seen"] {
		t.Errorf("/api/packets row: latest_seen %v, first_seen %v; want latest_seen = the late reception %v", row["latest_seen"], row["first_seen"], observedAt)
	}
	if _, ok := row["latest"]; ok {
		t.Errorf("/api/packets row carries latest: packets.js sorts by it as the grouped-row time")
	}
}

// The first reception of a new packet (IngestNewFromDB) carries its time too.
func TestChannelMessageFirstReceptionCarriesObservedAt(t *testing.T) {
	db := setupChannelScopeDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	txMax := store.MaxTransmissionID()
	heard := time.Now().UTC().Add(-90 * time.Second).Truncate(time.Second)
	first := heard.Add(-time.Minute)
	res, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('AABB', 'cccccccccccccc09', ?, 0, 5, '{"type":"CHAN","channel":"#scopetest","text":"Eve: hi"}', '#scopetest')`,
		first.Format(time.RFC3339))
	if err != nil {
		t.Fatalf("insert tx: %v", err)
	}
	txID, _ := res.LastInsertId()
	if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		VALUES (?, 1, 7.0, -95, '[]', ?)`, txID, heard.Unix()); err != nil {
		t.Fatalf("insert obs: %v", err)
	}
	maps, _ := store.IngestNewFromDB(txMax, 100)
	found := false
	for _, bm := range maps {
		if bm["hash"] != "cccccccccccccc09" {
			continue
		}
		found = true
		pkt, _ := bm["packet"].(map[string]interface{})
		got, _ := pkt["observed_at"].(string)
		ts, err := time.Parse(time.RFC3339, got)
		if err != nil || !ts.Equal(heard) || bm["observed_at"] != pkt["observed_at"] {
			t.Errorf("observed_at top %v / packet %v, want %s", bm["observed_at"], pkt["observed_at"], heard.Format(time.RFC3339))
		}
	}
	if !found {
		t.Fatal("no broadcast map for the new packet")
	}
}
