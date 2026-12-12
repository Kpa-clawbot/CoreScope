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
	if row["latest"] != observedAt || row["first_seen"] == row["latest"] {
		t.Errorf("/api/packets row: latest %v, first_seen %v; want latest = the late reception %v", row["latest"], row["first_seen"], observedAt)
	}
}
