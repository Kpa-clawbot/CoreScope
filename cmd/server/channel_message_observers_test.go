package main

import (
	"sort"
	"strings"
	"testing"
)

// One channel message heard by three observers, one of them outside the
// region: observers lists every observer that heard it, once each (within
// the region when one is set), and observer names the reception that hops and snr are
// from (the store's longest path).
func TestChannelMessageObservers(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mustExecDB(t, db, `INSERT INTO observers (id, name, iata) VALUES ('oa', 'Obs A', 'BRU'), ('ob', 'Obs B', 'BRU'), ('oc', 'Obs C', 'ANR')`)
	mustExecDB(t, db, `INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('1500', 'hm1', '2026-01-15T10:00:00Z', 1, 5, '{"type":"CHAN","channel":"#obs","text":"Al: hi","sender":"Al"}', '#obs')`)
	mustExecDB(t, db, `INSERT INTO observations (transmission_id, observer_idx, snr, path_json, timestamp) VALUES
		(1, 1, 9.5, '["aa"]', 1736935200), (1, 2, -4.0, '["aa","bb","cc"]', 1736935201), (1, 3, 1.0, '["dd"]', 1736935202)`)

	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	msgs, _ := store.GetChannelMessages("#obs", 100, 0)
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	m := msgs[0]
	if got := sortedNames(m["observers"]); got != "Obs A,Obs B,Obs C" {
		t.Errorf("observers = %v, want [Obs A Obs B Obs C]", m["observers"])
	}
	if m["observer"] != "Obs B" || m["hops"] != 3 || m["snr"] != -4.0 {
		t.Errorf("observer/hops/snr = %v/%v/%v, want Obs B/3/-4 (the longest path)", m["observer"], m["hops"], m["snr"])
	}

	bru, _ := store.GetChannelMessages("#obs", 100, 0, "BRU")
	if len(bru) != 1 {
		t.Fatalf("BRU: got %d messages, want 1", len(bru))
	}
	if got := sortedNames(bru[0]["observers"]); got != "Obs A,Obs B" {
		t.Errorf("BRU observers = %v, want [Obs A Obs B]", bru[0]["observers"])
	}

	dbMsgs, _, err := db.GetChannelMessages("#obs", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(dbMsgs) != 1 {
		t.Fatalf("db: got %d messages, want 1", len(dbMsgs))
	}
	obs, _ := dbMsgs[0]["observers"].([]string)
	if len(obs) == 0 || dbMsgs[0]["observer"] != obs[0] {
		t.Errorf("db: observer = %v, want the first observer of %v (its hops and snr)", dbMsgs[0]["observer"], obs)
	}
}

func sortedNames(v interface{}) string {
	names, _ := v.([]string)
	c := append([]string(nil), names...)
	sort.Strings(c)
	return strings.Join(c, ",")
}
