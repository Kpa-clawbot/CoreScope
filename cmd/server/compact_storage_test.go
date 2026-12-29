package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/meshcore-analyzer/packetpath"
)

// compactPair returns one database as the ingestor writes it by default and
// the same one written with db.compactStorage.
func compactPair(t *testing.T) (full, compact *DB) {
	t.Helper()
	full = meshDB(t, 200, 4, time.Hour)
	// Copy full's SQLite file so both DBs share identical timestamps instead of
	// calling meshDB twice across a wall-clock second boundary.
	rawBytes, err := os.ReadFile(full.path)
	if err != nil {
		t.Fatal(err)
	}
	compactPath := filepath.Join(t.TempDir(), "compact.db")
	if err := os.WriteFile(compactPath, rawBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	compact, err = OpenDB(compactPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { compact.Close() })
	_, pm := NewPacketStore(full, &PacketStoreConfig{}).getCachedNodesAndPM()
	for _, db := range []*DB{full, compact} {
		rw, err := sql.Open("sqlite3", db.path)
		if err != nil {
			t.Fatal(err)
		}
		rw.SetMaxOpenConns(1)
		if _, err := rw.Exec(`ALTER TABLE nodes ADD COLUMN battery_mv INTEGER; ALTER TABLE nodes ADD COLUMN temperature_c REAL; ALTER TABLE nodes ADD COLUMN foreign_advert INTEGER`); err != nil {
			t.Fatal(err)
		}
		tx, err := rw.Begin()
		if err != nil {
			t.Fatal(err)
		}
		// Every fourth packet is an advert; heard without hops it is evidence
		// for the observer's region, which is read from the whole frame.
		if _, err := tx.Exec(`UPDATE transmissions SET raw_hex = printf('%02X00DEADBEEF', payload_type * 4 + 1)`); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(`SELECT o.id, o.raw_hex, o.path_json, t.raw_hex, t.payload_type, t.decoded_json FROM observations o JOIN transmissions t ON t.id = o.transmission_id`)
		if err != nil {
			t.Fatal(err)
		}
		type row struct {
			id                    int
			raw, path, packet, dj string
			payloadType           int
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.raw, &r.path, &r.packet, &r.payloadType, &r.dj); err != nil {
				t.Fatal(err)
			}
			all = append(all, r)
		}
		rows.Close()
		for _, r := range all {
			var raw, resolved interface{} = r.raw, nil
			if db == compact {
				raw = packetpath.CompactFrameHex(r.raw, r.packet)
				if packetpath.ReconstructRawHex(raw.(string), r.packet) != r.raw {
					t.Fatalf("observation %d is not restored from %v and %s", r.id, raw, r.packet)
				}
			} else if rp := resolvePathForObs(r.path, &StoreTx{PayloadType: &r.payloadType, DecodedJSON: r.dj}, pm); strings.Contains(marshalResolvedPath(rp), `"`) {
				resolved = marshalResolvedPath(rp)
			}
			if _, err := tx.Exec(`UPDATE observations SET raw_hex = ?, resolved_path = ? WHERE id = ?`, raw, resolved, r.id); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		rw.Close()
	}
	compact.compactStorage = true
	return full, compact
}

func asJSON(t *testing.T, v interface{}) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// evidence lists what the store keeps of each observation's frame.
func evidence(s *PacketStore) map[int]string {
	out := map[int]string{}
	for id, o := range s.byObsID {
		out[id] = fmt.Sprintf("%d %+v", o.relayHopHexLen, o.reception)
	}
	return out
}

func TestCompactStorageServesTheSame(t *testing.T) {
	full, compact := compactPair(t)
	fs, cs := loadedStore(t, full, &PacketStoreConfig{}), loadedStore(t, compact, &PacketStoreConfig{})

	if got, want := evidence(cs), evidence(fs); !reflect.DeepEqual(got, want) {
		t.Errorf("frame evidence differs:\n got %v\nwant %v", got, want)
	}
	received := 0
	for _, o := range fs.byObsID {
		if o.reception.kind == advertReceived && o.reception.wireHopsPlusOne == 1 {
			received++
		}
	}
	if received == 0 {
		t.Fatal("no advert heard without hops: the evidence above needs no payload")
	}

	for _, q := range []PacketQuery{{Limit: 50}, {Limit: 20, ExpandObservations: true}} {
		got, want := asJSON(t, cs.QueryPackets(q)), asJSON(t, fs.QueryPackets(q))
		if got != want || !strings.Contains(want, "resolved_path") {
			t.Errorf("packet page %+v differs", q)
		}
	}
	for i := 1; i <= 200; i += 7 {
		hash := fmt.Sprintf("h%d", i)
		if got, want := asJSON(t, cs.GetPacketByHash(hash)), asJSON(t, fs.GetPacketByHash(hash)); got != want {
			t.Errorf("%s detail:\n got %s\nwant %s", hash, got, want)
		}
		if got, want := asJSON(t, cs.GetObservationsForHash(hash)), asJSON(t, fs.GetObservationsForHash(hash)); got != want {
			t.Errorf("%s observations:\n got %s\nwant %s", hash, got, want)
		}
		if got, want := compact.ObservationRawHexForHash(hash), full.ObservationRawHexForHash(hash); !reflect.DeepEqual(got, want) || len(want) != 4 {
			t.Errorf("%s frames:\n got %v\nwant %v", hash, got, want)
		}
	}
}

func TestCompactStorageNodePaths(t *testing.T) {
	full, compact := compactPair(t)
	var servers []*httptest.Server
	for _, db := range []*DB{full, compact} {
		srv := NewServer(db, &Config{}, NewHub())
		srv.store = loadedStore(t, db, &PacketStoreConfig{})
		router := mux.NewRouter()
		srv.RegisterRoutes(router)
		ts := httptest.NewServer(router)
		defer ts.Close()
		servers = append(servers, ts)
	}
	rows, err := full.conn.Query(`SELECT public_key FROM nodes`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	withPaths := 0
	for rows.Next() {
		var pk string
		if err := rows.Scan(&pk); err != nil {
			t.Fatal(err)
		}
		var got [2]NodePathsResponse
		for i, ts := range servers {
			resp, err := http.Get(ts.URL + "/api/nodes/" + pk + "/paths")
			if err != nil {
				t.Fatal(err)
			}
			err = json.NewDecoder(resp.Body).Decode(&got[i])
			resp.Body.Close()
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("status %d: %v", resp.StatusCode, err)
			}
		}
		if got[0].TotalPaths != got[1].TotalPaths || got[0].TotalTransmissions != got[1].TotalTransmissions {
			t.Errorf("%s: %d paths of %d packets, want %d of %d", pk[:6], got[1].TotalPaths, got[1].TotalTransmissions, got[0].TotalPaths, got[0].TotalTransmissions)
		}
		if got[0].TotalPaths > 0 {
			withPaths++
		}
	}
	if withPaths == 0 {
		t.Error("no node has a path")
	}
}

// The live poller reads frames on its own, late observations without their
// transmission's row.
func TestCompactStorageLiveIngest(t *testing.T) {
	full, compact := compactPair(t)
	var stores []*PacketStore
	for _, db := range []*DB{full, compact} {
		s := NewPacketStore(db, &PacketStoreConfig{})
		s.IngestNewFromDB(0, 1000)
		// Forget every second observation, so the next poll finds it late.
		for _, tx := range s.packets {
			keep := tx.Observations[:0:0]
			for _, o := range tx.Observations {
				if o.ID%2 == 0 {
					delete(s.byObsID, o.ID)
				} else {
					keep = append(keep, o)
				}
			}
			tx.Observations, tx.obsIndex = keep, nil
		}
		s.IngestNewObservations(0, 10000)
		if len(s.byObsID) != 800 {
			t.Fatalf("%d observations in the store, want 800", len(s.byObsID))
		}
		stores = append(stores, s)
	}
	if got, want := evidence(stores[1]), evidence(stores[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("frame evidence differs:\n got %v\nwant %v", got, want)
	}
}

// Without the setting a missing path stays missing and shortened frames are
// not reconstructed: NULL then says no hop was certain when the packet was
// heard, and a header-only frame is treated as truncated rather than compact.
func TestNoPathResolutionWithoutCompactStorage(t *testing.T) {
	full, compact := compactPair(t)
	compact.compactStorage = false
	s := loadedStore(t, compact, &PacketStoreConfig{})
	if page := asJSON(t, s.QueryPackets(PacketQuery{Limit: 50})); strings.Contains(page, "resolved_path") {
		t.Error("resolved a path that the database holds as NULL")
	}
	if got, want := compact.ObservationRawHexForHash("h1"), full.ObservationRawHexForHash("h1"); reflect.DeepEqual(got, want) {
		t.Error("reconstructed observation frames while db.compactStorage is off")
	}
}
