package main

import (
	"sort"
	"strings"
	"testing"
)

// One channel message heard by three observers. observers lists every
// observer that heard it, once each; observer, hops and snr are of the
// reception with the longest path. With a region both are limited to it, so
// the longest path (at the ANR observer) is not the one named for BRU. The
// in-memory store and the database (which serves the endpoint), on both
// schemas, agree.
func TestChannelMessageObservers(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mustExecDB(t, db, `INSERT INTO observers (id, name, iata) VALUES ('oa', 'Obs A', 'BRU'), ('ob', 'Obs B', 'BRU'), ('oc', 'Obs C', 'ANR')`)
	mustExecDB(t, db, `INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('1500', 'hm1', '2026-01-15T10:00:00Z', 1, 5, '{"type":"CHAN","channel":"#obs","text":"Al: hi","sender":"Al"}', '#obs')`)
	// The longest path is neither the first nor the last observation, in the
	// region or overall, so taking either end instead of the longest fails.
	mustExecDB(t, db, `INSERT INTO observations (transmission_id, observer_idx, snr, path_json, timestamp) VALUES
		(1, 1, 9.5, '["aa","bb","cc"]', 1736935200), (1, 3, 1.0, '["dd","ee","ff","11"]', 1736935201), (1, 2, -4.0, '["aa"]', 1736935202)`)

	store := NewPacketStore(db, nil)
	if err := store.Load(); err != nil {
		t.Fatal(err)
	}
	get := map[string]func(region ...string) []map[string]interface{}{
		"store": func(region ...string) []map[string]interface{} {
			m, _ := store.GetChannelMessages("#obs", 100, 0, region...)
			return m
		},
		"db": func(region ...string) []map[string]interface{} {
			m, _, err := db.GetChannelMessages("#obs", 100, 0, region...)
			if err != nil {
				t.Fatal(err)
			}
			return m
		},
	}
	legacy := setupTestDBV2(t)
	defer legacy.Close()
	mustExecDB(t, legacy, `INSERT INTO observers (id, name, iata) VALUES ('oa', 'Obs A', 'BRU'), ('ob', 'Obs B', 'BRU'), ('oc', 'Obs C', 'ANR')`)
	mustExecDB(t, legacy, `INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json, channel_hash)
		VALUES ('1500', 'hm1', '2026-01-15T10:00:00Z', 1, 5, '{"type":"CHAN","channel":"#obs","text":"Al: hi","sender":"Al"}', '#obs')`)
	mustExecDB(t, legacy, `INSERT INTO observations (transmission_id, observer_id, observer_name, snr, path_json, timestamp) VALUES
		(1, 'oa', 'Obs A', 9.5, '["aa","bb","cc"]', 1736935200), (1, 'oc', 'Obs C', 1.0, '["dd","ee","ff","11"]', 1736935201), (1, 'ob', 'Obs B', -4.0, '["aa"]', 1736935202)`)
	get["db-legacy"] = func(region ...string) []map[string]interface{} {
		m, _, err := legacy.GetChannelMessages("#obs", 100, 0, region...)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for name, fn := range get {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				region, observers, observer string
				hops                        int
				snr                         float64
			}{
				{"", "Obs A,Obs B,Obs C", "Obs C", 4, 1.0},
				{"BRU", "Obs A,Obs B", "Obs A", 3, 9.5},
			} {
				var msgs []map[string]interface{}
				if tc.region == "" {
					msgs = fn()
				} else {
					msgs = fn(tc.region)
				}
				if len(msgs) != 1 {
					t.Fatalf("region %q: got %d messages, want 1", tc.region, len(msgs))
				}
				m := msgs[0]
				if got := sortedNames(m["observers"]); got != tc.observers {
					t.Errorf("region %q: observers = %s, want %s", tc.region, got, tc.observers)
				}
				if m["observer"] != tc.observer || m["hops"] != tc.hops || m["snr"] != tc.snr {
					t.Errorf("region %q: observer/hops/snr = %v/%v/%v, want %s/%d/%v",
						tc.region, m["observer"], m["hops"], m["snr"], tc.observer, tc.hops, tc.snr)
				}
			}
		})
	}
}

func sortedNames(v interface{}) string {
	names, _ := v.([]string)
	c := append([]string(nil), names...)
	sort.Strings(c)
	return strings.Join(c, ",")
}
