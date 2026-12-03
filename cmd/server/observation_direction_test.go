package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// A v3 NULL observer_idx never conflicts with the ingestor's unique index.
// Older v2 databases can also retain named reports with identical paths.
func TestStoredObservationDirections(t *testing.T) {
	for _, schema := range []string{"v2", "v3"} {
		for _, mode := range []string{"load", "background", "chunked", "new", "late", "late-indexed"} {
			for _, first := range []string{"tx", "rx"} {
				t.Run(schema+"/"+mode+"/"+first+"-first", func(t *testing.T) {
					var db *DB
					var observer any
					column := "observer_idx"
					if schema == "v3" {
						db = setupTestDB(t)
						mustExec(t, db, `CREATE UNIQUE INDEX idx_observations_dedup ON observations(transmission_id, observer_idx, COALESCE(path_json, ''))`)
					} else {
						db = setupTestDBV2(t)
						column, observer = "observer_id", "fixture"
						mustExec(t, db, `INSERT INTO observers (id) VALUES ('fixture')`)
					}
					defer db.Close()
					db.hasObsRawHex = true
					at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
					const hash = "aabbccdd00112233"
					const txRaw, rxRaw = "1600aabb", "1500aabb"
					mustExec(t, db, `INSERT INTO transmissions (id, hash, raw_hex, first_seen, payload_type)
						VALUES (1, ?, ?, ?, 5)`, hash, txRaw, at.Format(time.RFC3339))

					const rxSNR = -8.0
					replay := func(direction string) {
						t.Helper()
						raw, snr, when := txRaw, any(nil), at
						if direction == "rx" {
							raw, snr, when = rxRaw, rxSNR, at.Add(time.Second)
						}
						var timestamp any = when.Unix()
						if schema == "v2" {
							timestamp = when.Format(time.RFC3339)
						}
						mustExec(t, db, `INSERT INTO observations (transmission_id, `+column+`, direction, raw_hex, snr, path_json, timestamp)
							VALUES (1, ?, ?, ?, ?, '[]', ?)`, observer, direction, raw, snr, timestamp)
					}
					second := "tx"
					if first == "tx" {
						second = "rx"
					}
					replay(first)
					s := NewPacketStore(db, nil)
					extra := 0
					if mode == "late-indexed" {
						// Promote the existing observation to the lookup map before the
						// other direction arrives. Legacy unspecified directions and RX
						// share the existing receive-eligible class on another path.
						mustExec(t, db, `WITH RECURSIVE copies(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM copies WHERE n<?)
							INSERT INTO observations (transmission_id, `+column+`, direction, path_json, timestamp)
							SELECT 1, ?, 'rx', json_array(printf('%04x', n)), ? FROM copies`, obsIndexThreshold, observer, at.Unix())
						mustExec(t, db, `INSERT INTO observations (transmission_id, `+column+`, direction, path_json, timestamp)
							VALUES (1, ?1, NULL, '["aa"]', ?2), (1, ?1, '', '["aa"]', ?2), (1, ?1, 'rx', '["aa"]', ?2)`, observer, at.Unix())
						extra = obsIndexThreshold + 1
					}
					if mode == "late" || mode == "late-indexed" {
						s.IngestNewFromDB(0, 10)
					}
					cursor := db.GetMaxObservationID()
					replay(second)
					replay(second)
					var err error
					switch mode {
					case "load":
						err = s.Load()
					case "background":
						err = s.loadChunk(at.Add(-time.Hour), at.Add(time.Hour))
					case "chunked":
						err = s.LoadChunked(1)
					case "new":
						s.IngestNewFromDB(0, 10)
					case "late", "late-indexed":
						s.IngestNewObservations(cursor, 10)
						s.IngestNewObservations(cursor, 10) // retry the same poll
					}
					if err != nil {
						t.Fatal(err)
					}
					server := NewServer(db, &Config{}, NewHub())
					server.store = s
					router := mux.NewRouter()
					server.RegisterRoutes(router)
					var detail PacketDetailResponse
					getJSON(t, router, "/api/packets/"+hash, &detail)
					if detail.ObservationCount != extra+2 || len(detail.Observations) != extra+2 {
						t.Fatalf("stored TX and RX should survive same-direction replay; got %d observations, want %d", detail.ObservationCount, extra+2)
					}
					seen := make(map[any]bool)
					for _, obs := range detail.Observations {
						if obs.PathJSON != "[]" {
							continue
						}
						raw, snr, when := txRaw, any(nil), at
						if obs.Direction == "rx" {
							raw, snr, when = rxRaw, rxSNR, at.Add(time.Second)
						}
						stamp, err := time.Parse(time.RFC3339Nano, fmt.Sprint(obs.Timestamp))
						if err != nil || !stamp.Equal(when) || obs.RawHex != raw || obs.SNR != snr || obs.ObserverID != observer ||
							(obs.ID == 1) != (obs.Direction == first) {
							t.Errorf("wrong observation identity, frame, timestamp or signal: %#v", obs)
						}
						seen[obs.Direction] = true
					}
					if !seen["rx"] || !seen["tx"] {
						t.Errorf("reported directions %v", seen)
					}
				})
			}
		}
	}
}

func BenchmarkObsDedupIndexBuild(b *testing.B) {
	for _, count := range []int{obsIndexThreshold, 500} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			observations := make([]StoreObs, count)
			for i := range observations {
				observations[i] = StoreObs{ObserverID: fmt.Sprintf("%064x", i), PathJSON: "[]", Direction: "rx"}
			}
			b.ReportAllocs()
			for b.Loop() {
				var tx StoreTx
				for i := range observations {
					tx.addObservation(&observations[i])
				}
			}
		})
	}
}
