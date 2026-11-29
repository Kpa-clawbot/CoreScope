package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"testing"
	"time"
)

type countedFrame struct{ marshals int }

func (f *countedFrame) MarshalJSON() ([]byte, error) {
	f.marshals++
	return []byte(`{"type":"packet"}`), nil
}

func TestBroadcastMarshalsOnceForItsAudience(t *testing.T) {
	hub := NewHub()
	var frame countedFrame
	hub.Broadcast(&frame)
	if frame.marshals != 0 {
		t.Errorf("marshaled a frame %d times with no clients, want 0", frame.marshals)
	}
	a := &Client{send: make(chan []byte, 1)}
	b := &Client{send: make(chan []byte, 1)}
	hub.Register(a)
	hub.Register(b)
	hub.Broadcast(&frame)
	if frame.marshals != 1 || len(a.send) != 1 || len(b.send) != 1 {
		t.Errorf("got %d marshals and queue lengths %d/%d, want 1 marshal shared by both clients", frame.marshals, len(a.send), len(b.send))
	}
	hub.Unregister(a)
	hub.Unregister(b)
	hub.Broadcast(&frame)
	if frame.marshals != 1 {
		t.Errorf("got %d marshals after last disconnect, want 1", frame.marshals)
	}
}

// Each new transmission has one observation. A distinct later path on the
// first transmission also exercises the observation-only poll in the same tick.
func insertLiveBatch(t testing.TB, db *DB, first, count int) {
	t.Helper()
	now := time.Now().UTC()
	for id := first; id < first+count; id++ {
		if _, err := db.conn.Exec(`INSERT INTO transmissions
			(id, raw_hex, hash, first_seen, payload_type, route_type, decoded_json)
			VALUES (?, '1600', ?, ?, 5, 1, '{"type":"GRP_TXT","text":"fixture"}')`,
			id, gapHash(id), now.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf(`["%02x"]`, id)
		if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, direction, path_json, timestamp)
			VALUES (?, 'rx', ?, ?)`, id, path, now.Unix()); err != nil {
			t.Fatal(err)
		}
		if id > 1 {
			if _, err := db.conn.Exec(`INSERT INTO observations (transmission_id, direction, path_json, timestamp)
				VALUES (1, 'rx', ?, ?)`, path, now.Unix()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func newLiveBatchStore(t testing.TB, db *DB) *PacketStore {
	t.Helper()
	insertLiveBatch(t, db, 1, 1)
	store := NewPacketStore(db, nil)
	if frames, last := store.IngestNewFromDB(0, 1); last != 1 || len(frames) != 1 {
		t.Fatalf("initial ingest: last=%d frames=%d, want 1/1", last, len(frames))
	}
	return store
}

// Stop after the first batch has merged. This hook fires before the poller
// sends either batch, so a client can join at that boundary without sleeps.
func runLiveBatch(db *DB, store *PacketStore, hub *Hub, onStage func(obsPollStage)) {
	p := NewPoller(db, hub, time.Microsecond)
	p.store = store
	store.obsPollHook = func(stage obsPollStage) {
		if stage == obsPollDone {
			store.obsPollHook = nil
			p.Stop()
		}
		if onStage != nil {
			onStage(stage)
		}
	}
	p.Start()
}

func TestPollerSkipsIdleFramesAndResumesAfterReconnect(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := newLiveBatchStore(t, db)
	store.invCooldown = 0
	hub := NewHub()

	for _, first := range []int{2, 4} {
		insertLiveBatch(t, db, first, 1)
		store.hashCache["warm"] = &cachedResult{}
		store.chanCache["warm"] = &cachedResult{}
		client := &Client{send: make(chan []byte, 8)}
		runLiveBatch(db, store, hub, func(stage obsPollStage) {
			if stage == obsPollDone {
				hub.Register(client)
			}
		})
		if len(client.send) != 0 {
			t.Fatalf("got %d frames from a batch ingested with no clients, want 0", len(client.send))
		}
		assertStoreMatchesDB(t, store, db.conn)
		if store.hashCache["warm"] != nil || store.chanCache["warm"] != nil {
			t.Fatal("idle transmission left hash or channel analytics stale")
		}

		insertLiveBatch(t, db, first+1, 1)
		runLiveBatch(db, store, hub, nil)
		if len(client.send) != 2 {
			t.Fatalf("got %d live frames after connecting, want a new transmission and a late observation", len(client.send))
		}
		for _, id := range []int{first + 1, 1} {
			var frame struct {
				Type string
				Data struct {
					Hash     string
					Packet   struct{ Hash string }
					Decoded  struct{ Payload struct{ Text string } }
					PathJSON string `json:"path_json"`
				}
			}
			if err := json.Unmarshal(<-client.send, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Type != "packet" || frame.Data.Hash != gapHash(id) || frame.Data.Packet.Hash != gapHash(id) ||
				frame.Data.Decoded.Payload.Text != "fixture" || frame.Data.PathJSON != fmt.Sprintf(`["%02x"]`, first+1) {
				t.Fatalf("unexpected live frame for transmission %d: %+v", id, frame)
			}
		}
		hub.Unregister(client)
	}
}

func TestPollerConnectsBetweenTransmissionAndObservationBatches(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := newLiveBatchStore(t, db)
	hub := NewHub()
	client := &Client{send: make(chan []byte, 2)}
	insertLiveBatch(t, db, 2, 1)
	runLiveBatch(db, store, hub, func(stage obsPollStage) {
		if stage == obsPollAfterFeeds {
			hub.Register(client)
		}
	})
	if len(client.send) != 1 {
		t.Fatalf("got %d frames after joining between batches, want just the late observation", len(client.send))
	}
	var frame struct{ Data struct{ Hash string } }
	if err := json.Unmarshal(<-client.send, &frame); err != nil || frame.Data.Hash != gapHash(1) {
		t.Fatalf("expected the late observation, got %q (error %v)", frame.Data.Hash, err)
	}
}

func BenchmarkPollerLiveFrames(b *testing.B) {
	prev := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(prev)
	for _, clients := range []int{0, 1} {
		b.Run(fmt.Sprintf("clients=%d", clients), func(b *testing.B) {
			const count = 32
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				db := setupTestDB(b)
				store := newLiveBatchStore(b, db)
				hub := NewHub()
				client := &Client{send: make(chan []byte, 2*count)}
				if clients > 0 {
					hub.Register(client)
				}
				insertLiveBatch(b, db, 2, count)
				b.StartTimer()
				runLiveBatch(db, store, hub, nil)
				b.StopTimer()
				if got := len(client.send); got != clients*2*count {
					b.Fatalf("got %d frames, want %d", got, clients*2*count)
				}
				db.Close()
			}
		})
	}
}
