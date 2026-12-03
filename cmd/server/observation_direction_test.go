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
					replay := func(direction string, additional bool) {
						t.Helper()
						raw, snr, when := txRaw, any(nil), at
						if direction == "rx" {
							raw, snr, when = rxRaw, rxSNR, at.Add(time.Second)
						}
						if additional {
							when = when.Add(2 * time.Second)
							if direction == "rx" {
								snr = -10.0
							}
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
					replay(first, false)
					s := NewPacketStore(db, nil)
					extra := 0
					if mode == "late-indexed" {
						// Promote the existing observation to the lookup map before the
						// other direction arrives. A named observer's unspecified
						// directions and RX share its receive-eligible class.
						mustExec(t, db, `WITH RECURSIVE copies(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM copies WHERE n<?)
							INSERT INTO observations (transmission_id, `+column+`, direction, path_json, timestamp)
							SELECT 1, ?, 'rx', json_array(printf('%04x', n)), ? FROM copies`, obsIndexThreshold, observer, at.Unix())
						mustExec(t, db, `INSERT INTO observations (transmission_id, `+column+`, direction, path_json, timestamp)
							VALUES (1, ?1, NULL, '["aa"]', ?2), (1, ?1, '', '["aa"]', ?2), (1, ?1, 'rx', '["aa"]', ?2)`, observer, at.Unix())
						extra = obsIndexThreshold + 1
						if schema == "v3" {
							extra += 2 // all three anonymous IDs remain independent
						}
					}
					if mode == "late" || mode == "late-indexed" {
						s.IngestNewFromDB(0, 10)
					}
					cursor := db.GetMaxObservationID()
					replay(second, false)
					replay(second, true)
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
					wantReports, wantObservers := 2, 1
					if schema == "v3" {
						wantReports, wantObservers = 3, 0
					}
					if detail.ObservationCount != extra+wantReports || len(detail.Observations) != extra+wantReports {
						t.Fatalf("got %d observations, want %d", detail.ObservationCount, extra+wantReports)
					}
					if got := s.byHash[hash].UniqueObserverCount; got != wantObservers {
						t.Errorf("distinct observers = %d, want %d", got, wantObservers)
					}
					seen := make(map[any]bool)
					ids := make(map[int]bool)
					for _, obs := range detail.Observations {
						if obs.PathJSON != "[]" {
							continue
						}
						raw, snr, when := txRaw, any(nil), at
						if obs.Direction == "rx" {
							raw, snr, when = rxRaw, rxSNR, at.Add(time.Second)
						}
						if obs.ID == cursor+2 {
							when = when.Add(2 * time.Second)
							if obs.Direction == "rx" {
								snr = -10.0
							}
						}
						stamp, err := time.Parse(time.RFC3339Nano, fmt.Sprint(obs.Timestamp))
						if err != nil || !stamp.Equal(when) || obs.RawHex != raw || obs.SNR != snr || obs.ObserverID != observer ||
							(obs.ID == 1) != (obs.Direction == first) {
							t.Errorf("wrong observation identity, frame, timestamp or signal: %#v", obs)
						}
						seen[obs.Direction] = true
						ids[obs.ID] = true
					}
					if !seen["rx"] || !seen["tx"] {
						t.Errorf("reported directions %v", seen)
					}
					if len(ids) != wantReports || !ids[1] || schema == "v3" && !(ids[cursor+1] && ids[cursor+2]) {
						t.Errorf("observation IDs %v", ids)
					}
				})
			}
		}
	}
}

func BenchmarkObsDedupIndexBuild(b *testing.B) {
	for _, count := range []int{obsIndexThreshold, 500} {
		for _, traffic := range []string{"rx", "tx", "anonymous", "late-tx"} {
			b.Run(fmt.Sprintf("%d/%s", count, traffic), func(b *testing.B) {
				observations := make([]StoreObs, count, count+1)
				for i := range observations {
					obs := &observations[i]
					obs.ID, obs.PathJSON, obs.Direction = i+1, "[]", "rx"
					if traffic != "anonymous" {
						obs.ObserverID = fmt.Sprintf("%064x", i)
					}
					if traffic == "tx" {
						obs.Direction = "tx"
					}
				}
				if traffic == "late-tx" {
					observations = append(observations, StoreObs{
						ID: count + 1, Direction: "tx",
						ObserverID: observations[0].ObserverID, PathJSON: observations[0].PathJSON,
					})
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
}
