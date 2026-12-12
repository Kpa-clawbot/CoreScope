package main

import (
	"strconv"
	"testing"
	"time"
)

// Rows written before the ingestor normalized the signal still hold a
// companion's wrapped RSSI byte (119 for -137 dBm) and 0/0 pairs. The store
// load and the DB read paths give the measured values.
func TestObservationSignalReadsAsMeasured(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	if _, err := db.conn.Exec(`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Observer One', 'BRU')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rows := []struct {
		hash      string
		snr, rssi interface{}
	}{
		{"aaaaaaaaaaaaaa01", -14.0, 119.0},
		{"aaaaaaaaaaaaaa02", 0.0, 0.0},
		{"aaaaaaaaaaaaaa03", 6.25, 0.0},
		{"aaaaaaaaaaaaaa04", -4.5, -112.0},
	}
	for i, r := range rows {
		ts := now.Add(time.Duration(i-5) * time.Minute)
		res, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
			VALUES ('AABB', ?, ?, 1, 4, '{}')`, r.hash, ts.Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		txID, _ := res.LastInsertId()
		if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
			VALUES (?, 1, ?, ?, '[]', ?)`, txID, r.snr, r.rssi, ts.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][2]string{
		"aaaaaaaaaaaaaa01": {"-14", "-137"},
		"aaaaaaaaaaaaaa02": {"nil", "nil"},
		"aaaaaaaaaaaaaa03": {"6.25", "nil"},
		"aaaaaaaaaaaaaa04": {"-4.5", "-112"},
	}
	str := func(v interface{}) string {
		switch x := v.(type) {
		case nil:
			return "nil"
		case *float64:
			if x == nil {
				return "nil"
			}
			return formatSignal(*x)
		case float64:
			return formatSignal(x)
		}
		return "?"
	}

	loads := []struct {
		name string
		run  func(s *PacketStore) error
	}{
		{"Load", func(s *PacketStore) error { return s.Load() }},
		{"loadChunk", func(s *PacketStore) error { return s.loadChunk(now.Add(-time.Hour), now.Add(time.Minute)) }},
		{"LoadChunked", func(s *PacketStore) error { return s.LoadChunked(1) }},
		{"IngestNewFromDB", func(s *PacketStore) error { s.IngestNewFromDB(0, 100); return nil }},
	}
	for _, l := range loads {
		store := NewPacketStore(db, nil)
		if err := l.run(store); err != nil {
			t.Fatalf("%s: %v", l.name, err)
		}
		store.mu.RLock()
		for hash, w := range want {
			tx := store.byHash[hash]
			if tx == nil || len(tx.Observations) != 1 {
				t.Fatalf("%s: %s not loaded with one observation", l.name, hash)
			}
			o := tx.Observations[0]
			if got := [2]string{str(o.SNR), str(o.RSSI)}; got != w {
				t.Errorf("%s %s: snr/rssi %v, want %v", l.name, hash, got, w)
			}
			if got := [2]string{str(tx.SNR), str(tx.RSSI)}; got != w {
				t.Errorf("%s tx %s: snr/rssi %v, want %v", l.name, hash, got, w)
			}
		}
		store.mu.RUnlock()
	}

	// A late observation (IngestNewObservations) of the first packet.
	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	obsMax := db.GetMaxObservationID()
	if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		SELECT id, 1, -15, 122, '["ab"]', ? FROM transmissions WHERE hash = 'aaaaaaaaaaaaaa01'`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	store.IngestNewObservations(obsMax, 100)
	store.mu.RLock()
	late := store.byHash["aaaaaaaaaaaaaa01"].Observations
	if len(late) != 2 || str(late[1].RSSI) != "-134" {
		t.Errorf("late observation rssi = %v, want -134", func() string {
			if len(late) < 2 {
				return "missing"
			}
			return str(late[1].RSSI)
		}())
	}
	store.mu.RUnlock()
	if _, err := db.conn.Exec(`DELETE FROM observations WHERE rssi = 122`); err != nil {
		t.Fatal(err)
	}

	grouped, err := db.QueryGroupedPackets(PacketQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range grouped.Packets {
		h, _ := p["hash"].(string)
		if w, ok := want[h]; ok {
			seen++
			if got := [2]string{str(p["snr"]), str(p["rssi"])}; got != w {
				t.Errorf("db grouped %s: snr/rssi %v, want %v", h, got, w)
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("db grouped: %d of %d packets", seen, len(want))
	}

	for hash, w := range want {
		obs := db.GetObservationsForHash(hash)
		if len(obs) != 1 {
			t.Fatalf("db: %d observations for %s", len(obs), hash)
		}
		if got := [2]string{str(obs[0]["snr"]), str(obs[0]["rssi"])}; got != w {
			t.Errorf("db observations %s: snr/rssi %v, want %v", hash, got, w)
		}
		traces, err := db.GetTraces(hash)
		if err != nil || len(traces) != 1 {
			t.Fatalf("db traces %s: %d, %v", hash, len(traces), err)
		}
		if got := [2]string{str(traces[0]["snr"]), str(traces[0]["rssi"])}; got != w {
			t.Errorf("db traces %s: snr/rssi %v, want %v", hash, got, w)
		}
		p, err := db.GetPacketByHash(hash)
		if err != nil || p == nil {
			t.Fatalf("db packet %s: %v", hash, err)
		}
		if got := [2]string{str(p["snr"]), str(p["rssi"])}; got != w {
			t.Errorf("db packet %s: snr/rssi %v, want %v", hash, got, w)
		}
	}
}

func formatSignal(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
