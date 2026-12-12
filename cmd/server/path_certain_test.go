package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/meshcore-analyzer/dbschema"
)

var (
	pcUnique = "a1b2" + strings.Repeat("11", 30)
	pcTwinA  = "c0de" + strings.Repeat("22", 30)
	pcTwinB  = "c0de" + strings.Repeat("33", 30)
)

func pcSeedNodes(t *testing.T, db *DB) {
	t.Helper()
	for _, n := range []struct{ pk, name string }{{pcUnique, "Unique"}, {pcTwinA, "TwinA"}, {pcTwinB, "TwinB"}} {
		phdExec(t, db, `INSERT INTO nodes (public_key, name, role, lat, lon, last_seen, first_seen, advert_count)
			VALUES (?, ?, 'repeater', 51, 5, '2026-01-01T00:00:00Z', '2026-01-01', 1)`, n.pk, n.name)
	}
}

// trustOneByteHops sets pathTrust to 1 byte for a fixture whose hops are
// 1-byte prefixes: the default (2) would not name a node for them.
func trustOneByteHops(s *PacketStore) {
	if s.config == nil {
		s.config = &Config{}
	}
	s.config.PathTrust = &PathTrustConfig{MinHashBytesForMapping: 1}
	s.InvalidateNodeCache()
}

// certainHopNode names a node for a prefix only that node has, from the
// pathTrust threshold up. By default (2 bytes) a 1-byte hop names nothing;
// a mesh on 1-byte path hashes sets 1.
func TestCertainHopNodeFollowsPathTrust(t *testing.T) {
	for _, c := range []struct {
		hop      string
		minBytes int
		want     string
	}{
		{"a1", 0, ""},
		{"a1", 1, pcUnique},
		{"a1", 2, ""},
		{"a1b2", 2, pcUnique},
		{"a1b2", 3, ""},
		{"a1b211", 3, pcUnique},
		{"c0", 1, ""},
		{"c0de", 1, ""},
		{"c0de22", 1, pcTwinA},
		{"ff", 1, ""},
	} {
		pm := buildPrefixMap([]nodeInfo{
			{PublicKey: pcUnique, Role: "repeater"},
			{PublicKey: pcTwinA, Role: "repeater"},
			{PublicKey: pcTwinB, Role: "repeater"},
		})
		pm.trust = &PathTrustConfig{MinHashBytesForMapping: c.minBytes}
		got := ""
		if n := certainHopNode(c.hop, pm); n != nil {
			got = n.PublicKey
		}
		if got != c.want {
			t.Errorf("hop %s at %d bytes = %q, want %q", c.hop, c.minBytes, got, c.want)
		}
	}
}

// The store takes the threshold from config.json.
func TestTopologyFollowsConfiguredPathTrust(t *testing.T) {
	store := topologyStoreWith(t, [][3]interface{}{
		{1, 2, `["07","99"]`},
		{1, 2, `["0735","99aa"]`},
	})
	if c := repeaterCounts(store.computeAnalyticsTopology("", "", TimeWindow{}))["AQUA"]; c != 1 {
		t.Errorf("default threshold: AQUA counted %d times, want 1", c)
	}
	store.config = &Config{PathTrust: &PathTrustConfig{MinHashBytesForMapping: 1}}
	store.InvalidateNodeCache()
	if c := repeaterCounts(store.computeAnalyticsTopology("", "", TimeWindow{}))["AQUA"]; c != 2 {
		t.Errorf("1-byte threshold: AQUA counted %d times, want 2", c)
	}
	store.config = &Config{PathTrust: &PathTrustConfig{MinHashBytesForMapping: 2}}
	store.InvalidateNodeCache()
	if c := repeaterCounts(store.computeAnalyticsTopology("", "", TimeWindow{}))["AQUA"]; c != 1 {
		t.Errorf("2-byte threshold: AQUA counted %d times, want 1", c)
	}
}

// Live ingest credits the same nodes as a restart: the unique hop, and
// neither twin of the shared one, even with the neighbour graph and GPS
// pointing at a twin.
func TestLiveIngestCreditsSameNodesAsRestart(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	pcSeedNodes(t, db)
	phdExec(t, db, `INSERT INTO observers (idx, id, name, iata) VALUES (1, 'pcObs', 'Observer', 'TST')`)

	live := phdLoadedStore(t, db)
	graph := NewNeighborGraph()
	for i := 0; i < 2*affinityMinObservations; i++ {
		graph.upsertEdge(pcUnique, pcTwinA, "c0de", "pcObs", nil, time.Now())
	}
	live.graph.Store(graph)

	ts := time.Now().UTC().Add(-10 * time.Minute)
	phdInsertTx(t, db, 0, ts)
	phdExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
		VALUES (1, 1, '["a1b2","c0de"]', ?)`, ts.Unix())
	live.IngestNewFromDB(0, 100)

	credited := func(s *PacketStore) string {
		s.mu.RLock()
		defer s.mu.RUnlock()
		var pks []string
		for pk, txs := range s.byNode {
			if len(txs) > 0 {
				pks = append(pks, pk)
			}
		}
		sort.Strings(pks)
		return strings.Join(pks, ",")
	}
	if got := credited(live); got != pcUnique {
		t.Errorf("live ingest credits %q, want only %q", got, pcUnique)
	}
	if got := credited(phdLoadedStore(t, db)); got != pcUnique {
		t.Errorf("restart credits %q, want only %q", got, pcUnique)
	}

	// /paths, live and after a restart: the packet without a stored
	// resolved_path is there for the unique node, its shared hop unnamed.
	for name, store := range map[string]*PacketStore{"live": live, "restart": phdLoadedStore(t, db)} {
		srv := NewServer(db, &Config{Port: 3000}, NewHub())
		srv.store = store
		router := mux.NewRouter()
		srv.RegisterRoutes(router)
		for pk, want := range map[string]int{pcUnique: 1, pcTwinA: 0, pcTwinB: 0} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", "/api/nodes/"+pk+"/paths", nil))
			var resp NodePathsResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("%s: %v (%d %s)", name, err, w.Code, w.Body.String())
			}
			if resp.TotalTransmissions != want {
				t.Errorf("%s: /paths of %s… has %d transmissions, want %d", name, pk[:8], resp.TotalTransmissions, want)
			}
			if pk != pcUnique || len(resp.Paths) != 1 {
				continue
			}
			hops := resp.Paths[0].Hops
			if len(hops) != 2 || hops[0].Name != "Unique" || hops[1].Name != "c0de" || hops[1].Pubkey != nil {
				t.Errorf("%s: hops = %+v, want Unique then the bare prefix c0de", name, hops)
			}
		}
	}
}

// pathTrust decides which hops credit a node with a packet, not which prove
// it alive: at 2 bytes a unique 1-byte hop credits nobody and still refreshes
// the only node that has it, live and after a restart.
func TestPathTrustDoesNotLimitLiveness(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	db.hasObsRawHex = true
	pcSeedNodes(t, db)
	phdExec(t, db, `INSERT INTO observers (idx, id, name, iata) VALUES (1, 'pcObs', 'Observer', 'TST')`)
	newStore := func() *PacketStore {
		s := NewPacketStore(db, nil)
		s.config = &Config{PathTrust: &PathTrustConfig{MinHashBytesForMapping: 2}}
		if err := s.Load(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	live := newStore()
	ts := time.Now().UTC().Add(-10 * time.Minute)
	// FLOOD ACK through a1 (unique) and c0 (shared by the twins).
	phdExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
		VALUES (1, '0d02a1c011223344', 'pcTrust', ?, 1, 3, '{}')`, ts.Format(time.RFC3339))
	phdExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp, raw_hex)
		VALUES (1, 1, '["a1","c0"]', ?, '0d02a1c011223344')`, ts.Unix())
	live.IngestNewFromDB(0, 100)

	for name, s := range map[string]*PacketStore{"live": live, "restart": newStore()} {
		if n := len(s.byNode[pcUnique]); n != 0 {
			t.Errorf("%s: 1-byte hop credits the node with %d packets, want 0", name, n)
		}
		if s.certainHeard[pcUnique] == "" || s.certainRelayed[pcUnique].IsZero() {
			t.Errorf("%s: the only node with prefix a1 is not marked alive", name)
		}
		if s.certainHeard[pcTwinA] != "" || s.certainHeard[pcTwinB] != "" {
			t.Errorf("%s: a twin of the shared prefix c0 is marked alive", name)
		}
	}
}

// An advert's own sender is no relay of it: /paths does not list the sender
// for a hop that matches its prefix, live or after a restart.
func TestPathsDoNotNameTheAdvertSenderAsRelay(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	pcSeedNodes(t, db)
	phdExec(t, db, `INSERT INTO observers (idx, id, name, iata) VALUES (1, 'pcObs', 'Observer', 'TST')`)
	live := phdLoadedStore(t, db)
	ts := time.Now().UTC().Add(-10 * time.Minute)
	phdExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
		VALUES (1, 'CAFE', 'pcAdvert', ?, 1, 4, ?)`, ts.Format(time.RFC3339), `{"type":"ADVERT","pubKey":"`+pcUnique+`"}`)
	phdExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
		VALUES (1, 1, '["c0de22","a1b2"]', ?)`, ts.Unix())
	live.IngestNewFromDB(0, 100)

	for name, store := range map[string]*PacketStore{"live": live, "restart": phdLoadedStore(t, db)} {
		srv := NewServer(db, &Config{Port: 3000}, NewHub())
		srv.store = store
		router := mux.NewRouter()
		srv.RegisterRoutes(router)
		for pk, want := range map[string]int{pcUnique: 0, pcTwinA: 1} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", "/api/nodes/"+pk+"/paths", nil))
			var resp NodePathsResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.TotalTransmissions != want {
				t.Errorf("%s: /paths of %s… has %d transmissions, want %d", name, pk[:8], resp.TotalTransmissions, want)
			}
		}
	}
}

// certainHopFixture is test-fixtures/certain-hops.json.
type certainHopFixture struct {
	Nodes     []struct{ Pubkey, Role string }
	Listeners []string
	Retired   []struct {
		Pubkey, Role string
		Days         int
	}
	Hops []struct {
		Hop, Names, Why string
		MinBytes        int
	}
}

// loadCertainHopFixture reads the fixture and writes its rows through exec.
func loadCertainHopFixture(t *testing.T, exec func(query string, args ...any)) certainHopFixture {
	t.Helper()
	raw, err := os.ReadFile("../../test-fixtures/certain-hops.json")
	if err != nil {
		t.Fatal(err)
	}
	var f certainHopFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.Nodes {
		exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, 'n', ?)`, n.Pubkey, n.Role)
	}
	for _, id := range f.Listeners {
		exec(`INSERT INTO observers (id, name, can_relay) VALUES (?, 'l', 0)`, id)
	}
	for _, n := range f.Retired {
		exec(`INSERT INTO inactive_nodes (public_key, name, role, last_seen) VALUES (?, 'r', ?, ?)`,
			n.Pubkey, n.Role, time.Now().UTC().AddDate(0, 0, -n.Days).Format(time.RFC3339))
	}
	return f
}

// The ingestor runs the same fixture (TestBuildPrefixIndexFollowsServerRule).
func TestCertainHopFixture(t *testing.T) {
	db := setupTestDB(t)
	defer db.conn.Close()
	if has, _ := dbschema.TableHasColumn(db.conn, "observers", "can_relay"); !has {
		phdExec(t, db, `ALTER TABLE observers ADD COLUMN can_relay INTEGER DEFAULT 1`)
	}
	phdExec(t, db, `DROP TABLE IF EXISTS inactive_nodes`)
	phdExec(t, db, `CREATE TABLE inactive_nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, last_seen TEXT)`)
	f := loadCertainHopFixture(t, func(q string, args ...any) { phdExec(t, db, q, args...) })
	store := NewPacketStore(db, nil)
	for _, h := range f.Hops {
		store.config = &Config{PathTrust: &PathTrustConfig{MinHashBytesForMapping: h.MinBytes}}
		_, pm := store.rebuildNodeCache()
		got := ""
		if n := certainHopNode(h.Hop, pm); n != nil {
			got = n.PublicKey
		}
		if got != h.Names {
			t.Errorf("hop %s names %q, want %q: %s", h.Hop, got, h.Names, h.Why)
		}
	}
}
