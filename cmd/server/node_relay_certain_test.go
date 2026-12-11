package main

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// Every way a transmission enters the store credits it to the relay its path
// certainly names, never to a name stored with the observation earlier: the
// ingestor used to store a guess, and those rows stay until retention.
func TestRelayCreditSameOnEveryLoadPath(t *testing.T) {
	guessed := "4f2b" + strings.Repeat("6", 60)
	for _, m := range []struct {
		name          string
		firstObsEmpty bool
		run           func(*testing.T, *PacketStore, *DB, *sql.DB, string)
	}{
		{"Load", false, func(t *testing.T, s *PacketStore, _ *DB, _ *sql.DB, _ string) {
			if err := s.Load(); err != nil {
				t.Fatal(err)
			}
		}},
		{"loadChunk", false, func(t *testing.T, s *PacketStore, _ *DB, _ *sql.DB, _ string) {
			if err := s.loadChunk(time.Now().Add(-time.Hour), time.Now()); err != nil {
				t.Fatal(err)
			}
		}},
		{"LoadChunked", false, func(t *testing.T, s *PacketStore, _ *DB, _ *sql.DB, _ string) {
			if err := s.LoadChunked(1); err != nil {
				t.Fatal(err)
			}
		}},
		{"IngestNewFromDB", false, func(_ *testing.T, s *PacketStore, _ *DB, _ *sql.DB, _ string) {
			s.IngestNewFromDB(0, 100)
		}},
		{"IngestNewObservations", true, func(t *testing.T, s *PacketStore, db *DB, w *sql.DB, at string) {
			if err := s.Load(); err != nil {
				t.Fatal(err)
			}
			maxObs := db.GetMaxObservationID()
			if _, err := w.Exec(`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp, raw_hex, resolved_path)
				VALUES (2, 1, 'obs2', 'Obs2', 'RX', -9, -79, 5, ?, ?, ?, ?)`,
				`["`+strings.ToUpper(lpRelay[:4])+`"]`, at, "1541"+lpRelay[:4]+"00", `["`+guessed+`"]`); err != nil {
				t.Fatal(err)
			}
			s.IngestNewObservations(maxObs, 100)
		}},
	} {
		for _, r := range []struct {
			name      string
			routeType int
			want      int
		}{{"flood", 1, 1}, {"direct lists the remaining route", 2, 0}} {
			t.Run(m.name+"/"+r.name, func(t *testing.T) {
				db, w, at := lpFixture(t, true, !m.firstObsEmpty)
				if _, err := w.Exec(`UPDATE transmissions SET route_type = ?`, r.routeType); err != nil {
					t.Fatal(err)
				}
				if !m.firstObsEmpty {
					if _, err := w.Exec(`UPDATE observations SET resolved_path = ?`, `["`+guessed+`"]`); err != nil {
						t.Fatal(err)
					}
				}
				s := NewPacketStore(db, &PacketStoreConfig{})
				m.run(t, s, db, w, at)
				if !s.WaitIndexesReady(5*time.Second) && m.name == "Load" {
					t.Fatal("indexes not ready")
				}
				if got := len(s.byNode[lpRelay]); got != r.want {
					t.Errorf("packets of the relay = %d, want %d", got, r.want)
				}
				if got := s.GetRepeaterRelayInfo(lpRelay, 24).RelayCount24h; got != r.want {
					t.Errorf("relays in 24 h = %d, want %d", got, r.want)
				}
				if got := s.computeRepeaterRelayInfoMap(24)[lpRelay].RelayCount24h; got != r.want {
					t.Errorf("relays in 24 h (list) = %d, want %d", got, r.want)
				}
				if got := s.computeRepeaterUsefulnessScoreMap()[lpRelay]; got != float64(r.want) {
					t.Errorf("traffic share = %v, want %d", got, r.want)
				}
				if n := len(s.byNode[guessed]) + len(s.byPathHop[guessed]); n != 0 {
					t.Errorf("the stored guess is credited %d times", n)
				}
			})
		}
	}
}

// A hop that fits two repeaters relays for neither of them.
func TestSharedPrefixCreditsNoRelay(t *testing.T) {
	db, w, _ := lpFixture(t, true, true)
	namesake := lpRelay[:4] + strings.Repeat("7", 60)
	if _, err := w.Exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, 'Namesake', 'repeater')`, namesake); err != nil {
		t.Fatal(err)
	}
	s := NewPacketStore(db, &PacketStoreConfig{})
	if err := s.LoadChunked(0); err != nil {
		t.Fatal(err)
	}
	for _, pk := range []string{lpRelay, namesake} {
		if info := s.GetRepeaterRelayInfo(pk, 24); info.RelayCount24h != 0 || info.LastRelayed != "" || info.RelayActive {
			t.Errorf("%s: relay info = %+v, want none", pk[:8], info)
		}
		if n := len(s.byNode[pk]); n != 0 {
			t.Errorf("%s: %d packets, want 0", pk[:8], n)
		}
	}
}

// What credits a relay, and what does not although its prefix is in the path.
func TestRelayLoaderCreditsCertainRelaysOnly(t *testing.T) {
	pk := "a1b2c3" + strings.Repeat("0", 58)
	pm := buildPrefixMap([]nodeInfo{{PublicKey: pk, Role: "repeater"}})
	pm.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 2}
	pm.retired = map[string]struct{}{"a1b2": {}}
	const ok = `{"type":"GRP_TXT"}`
	for _, tc := range []struct {
		name, hop      string
		route, payload int
		decoded        string
		want           int
	}{
		{"certain", "A1B2C3", RouteFlood, 5, ok, 1},
		{"scoped flood", "A1B2C3", RouteTransportFlood, 5, ok, 1},
		{"too short for pathTrust", "A1", RouteFlood, 5, ok, 0},
		{"retired namesake", "A1B2", RouteFlood, 5, ok, 0},
		{"direct route", "A1B2C3", RouteDirect, 5, ok, 0},
		{"TRACE", "A1B2C3", RouteFlood, PayloadTRACE, ok, 0},
		{"decode failure", "A1B2C3", RouteFlood, 5, `{"type":"UNKNOWN","error":"too short"}`, 0},
		{"bad signature", "A1B2C3", RouteFlood, PayloadADVERT, `{"type":"ADVERT","signatureValid":false}`, 0},
		{"own advert", "A1B2C3", RouteFlood, PayloadADVERT, `{"type":"ADVERT","pubKey":"` + pk + `"}`, 0},
	} {
		tx := &StoreTx{RouteType: &tc.route, PayloadType: &tc.payload, DecodedJSON: tc.decoded}
		if got := newRelayLoader(pm).relays(`["`+tc.hop+`"]`, tx); len(got) != tc.want {
			t.Errorf("%s: credited %v, want %d", tc.name, got, tc.want)
		}
		if got := transmittingRelays(tx, resolvePathForObs(`["`+tc.hop+`"]`, tx, pm)); len(got) != tc.want {
			t.Errorf("%s, live: credited %v, want %d", tc.name, got, tc.want)
		}
	}
}

// Resolving a path while loading: 8 hops out of 2,000 repeaters, 2 of them
// shared, as on a busy instance. The loaders do this per observation.
func BenchmarkRelayLoader(b *testing.B) {
	nodes := make([]nodeInfo, 2000)
	for i := range nodes {
		nodes[i] = nodeInfo{PublicKey: fmt.Sprintf("%04x%060x", i*31%60000, i), Role: "repeater"}
	}
	pm := buildPrefixMap(nodes)
	paths := make([]string, 256)
	for i := range paths {
		hops := make([]string, 8)
		for h := range hops {
			hops[h] = strings.ToUpper(nodes[(i*7+h*131)%len(nodes)].PublicKey[:4])
			if h > 5 {
				hops[h] = hops[h][:2]
			}
		}
		paths[i] = `["` + strings.Join(hops, `","`) + `"]`
	}
	flood, pt := routeTypeFlood, 5
	tx := &StoreTx{RouteType: &flood, PayloadType: &pt}
	relays := newRelayLoader(pm)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if len(relays.relays(paths[i%len(paths)], tx)) != 6 {
			b.Fatal("want the 6 certain hops")
		}
	}
}
