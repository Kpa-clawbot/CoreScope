package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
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
		{"aaaaaaaaaaaaaa05", 0.0, nil},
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
		"aaaaaaaaaaaaaa05": {"0", "nil"},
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
	if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		SELECT id, 1, 0, 0, '["ac"]', ? FROM transmissions WHERE hash = 'aaaaaaaaaaaaaa01'`, now.Unix()+1); err != nil {
		t.Fatal(err)
	}
	store.IngestNewObservations(obsMax, 100)
	store.mu.RLock()
	late := store.byHash["aaaaaaaaaaaaaa01"].Observations
	if len(late) != 3 {
		t.Fatalf("late observations: %d, want 3", len(late))
	}
	if got := [2]string{str(late[1].SNR), str(late[1].RSSI)}; got != [2]string{"-15", "-134"} {
		t.Errorf("late wrapped observation snr/rssi %v, want [-15 -134]", got)
	}
	if got := [2]string{str(late[2].SNR), str(late[2].RSSI)}; got != [2]string{"nil", "nil"} {
		t.Errorf("late 0/0 observation snr/rssi %v, want [nil nil]", got)
	}
	store.mu.RUnlock()
	if _, err := db.conn.Exec(`DELETE FROM observations WHERE path_json IN ('["ab"]', '["ac"]')`); err != nil {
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

// SQL readers outside the store: reach link SNR, the observer comparison SNR
// delta and channel message SNR leave out the SNR of a 0/0 pair.
func TestObservationSignalSQLReadersSkipEmptyPair(t *testing.T) {
	t.Run("reach", func(t *testing.T) {
		db := newReachScanTestDB(t)
		defer db.conn.Close()
		if _, err := db.conn.Exec(`INSERT INTO observations (id, transmission_id, observer_idx, snr, rssi, path_json, timestamp)
			VALUES (4, 2, 1, 0, 0, '["01FA","DD"]', 1000), (5, 2, 1, 0, -101, '["01FA","EE"]', 1000)`); err != nil {
			t.Fatal(err)
		}
		rows, _, err := (&Server{db: db}).scanReachRows(context.Background(), map[string]bool{"01FA": true}, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, r := range rows {
			got[strings.Join(r.path, ",")] = r.snrValid
		}
		if valid, ok := got["01FA,DD"]; !ok || valid {
			t.Errorf("0/0 row: snrValid=%v (present %v), want false", valid, ok)
		}
		if valid, ok := got["01FA,EE"]; !ok || !valid {
			t.Errorf("SNR 0 with RSSI -101: snrValid=%v (present %v), want true", valid, ok)
		}
	})

	t.Run("comparison", func(t *testing.T) {
		db := setupTestDB(t)
		defer db.Close()
		mustExec(t, db, `INSERT INTO observers (id, name, iata, inactive) VALUES ('ref', 'Reference', 'AAA', 0), ('peer', 'Peer', 'AAA', 0)`)
		mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen) VALUES (1, '00', 'c1', datetime('now')), (2, '00', 'c2', datetime('now'))`)
		now := time.Now().Unix()
		add := func(tx int, id string, snr, rssi float64) {
			mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, direction, snr, rssi, timestamp, path_json)
				SELECT ?, idx, 'rx', ?, ?, ?, '[]' FROM observers WHERE id = ?`, tx, snr, rssi, now-60, id)
		}
		add(1, "ref", -4, -100)
		add(1, "peer", 0, 0)
		add(2, "ref", -4, -100)
		add(2, "peer", 2, -90)
		srv := NewServer(db, &Config{}, NewHub())
		router := mux.NewRouter()
		srv.RegisterRoutes(router)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/observer-comparison?ref=ref", nil))
		var resp struct {
			Peers []struct {
				ID       string   `json:"id"`
				SNRPairs int      `json:"snrPairs"`
				SNRDelta *float64 `json:"snrDelta"`
			} `json:"peers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != 200 {
			t.Fatalf("comparison: %d %s", w.Code, w.Body.String())
		}
		for _, p := range resp.Peers {
			if p.ID == "peer" {
				if p.SNRPairs != 1 || p.SNRDelta == nil || *p.SNRDelta != 6 {
					t.Errorf("peer: pairs %d delta %v, want 1 pair of +6 dB (the 0/0 reception is no SNR)", p.SNRPairs, p.SNRDelta)
				}
				return
			}
		}
		t.Fatalf("no peer in %s", w.Body.String())
	})

	t.Run("channel messages", func(t *testing.T) {
		db := setupTestDB(t)
		defer db.Close()
		mustExec(t, db, `INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Observer One', 'BRU')`)
		res, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
			VALUES ('AABB', 'bbbbbbbbbbbbbb01', ?, 1, 5, '{"type":"CHAN","channel":"#sig","text":"Al: hi"}', '#sig')`, time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		txID, _ := res.LastInsertId()
		mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp) VALUES (?, 1, 0, 0, '[]', ?)`, txID, time.Now().Unix())
		msgs, _, err := db.GetChannelMessages("#sig", 10, 0)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("channel messages: %d, %v", len(msgs), err)
		}
		if msgs[0]["snr"] != nil {
			t.Errorf("0/0 reception: message snr %v, want nil", msgs[0]["snr"])
		}
	})

	// The message shows the longest-path reception, which can be a later row
	// than the first: its SNR is read as measured too.
	t.Run("channel messages, later reception", func(t *testing.T) {
		db := setupTestDB(t)
		defer db.Close()
		mustExec(t, db, `INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Observer One', 'BRU')`)
		mustExec(t, db, `INSERT INTO observers (id, name, iata) VALUES ('obs2', 'Observer Two', 'BRU')`)
		res, err := db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
			VALUES ('AABB', 'bbbbbbbbbbbbbb02', ?, 1, 5, '{"type":"CHAN","channel":"#sig","text":"Al: hi"}', '#sig')`, time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		txID, _ := res.LastInsertId()
		now := time.Now().Unix()
		mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp) VALUES (?, 1, 5, -80, '[]', ?)`, txID, now)
		mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp) VALUES (?, 2, 0, 0, '["aa"]', ?)`, txID, now+1)
		msgs, _, err := db.GetChannelMessages("#sig", 10, 0)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("channel messages: %d, %v", len(msgs), err)
		}
		if msgs[0]["snr"] != nil {
			t.Errorf("0/0 reception: message snr %v, want nil", msgs[0]["snr"])
		}
	})
}
