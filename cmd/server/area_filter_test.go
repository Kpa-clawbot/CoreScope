package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

func mustExecDB(t *testing.T, db *DB, q string) {
	t.Helper()
	if _, err := db.conn.Exec(q); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func TestAreaEntryParsing(t *testing.T) {
	raw := `{
		"port": 3000,
		"areas": {
			"BEL": {
				"label": "Belgium",
				"polygon": [[50.0, 2.5], [51.5, 2.5], [51.5, 6.4], [50.0, 6.4]]
			},
			"BOX": {
				"label": "Bounding Box Area",
				"latMin": 50.0, "latMax": 51.5, "lonMin": 2.5, "lonMax": 6.4
			}
		}
	}`
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(cfg.Areas) != 2 {
		t.Fatalf("want 2 areas, got %d", len(cfg.Areas))
	}
	bel := cfg.Areas["BEL"]
	if bel.Label != "Belgium" {
		t.Errorf("label: want Belgium, got %q", bel.Label)
	}
	if len(bel.Polygon) != 4 {
		t.Errorf("polygon: want 4 points, got %d", len(bel.Polygon))
	}
	box := cfg.Areas["BOX"]
	if box.LatMin == nil || *box.LatMin != 50.0 {
		t.Error("LatMin not parsed")
	}
}

func TestGetNodePubkeysInArea_Polygon(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk-inside', 50.85, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk-outside', 48.0, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk-nogps', NULL, NULL)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk-zero', 0.0, 0.0)`)

	entry := AreaEntry{
		Label:   "Belgium",
		Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}},
	}
	pks, err := db.GetNodePubkeysInArea(entry)
	if err != nil {
		t.Fatalf("GetNodePubkeysInArea: %v", err)
	}
	if len(pks) != 1 || pks[0] != "pk-inside" {
		t.Errorf("want [pk-inside], got %v", pks)
	}
}

// newTestStoreWithDB builds a minimal PacketStore wired to the given DB and config.
func newTestStoreWithDB(t testing.TB, db *DB, cfg *Config) *PacketStore {
	t.Helper()
	return &PacketStore{
		db:                 db,
		config:             cfg,
		byNode:             make(map[string][]*StoreTx),
		byTxID:             make(map[int]*StoreTx),
		byObsID:            make(map[int]*StoreObs),
		byObserver:         make(map[string][]*StoreObs),
		byHash:             make(map[string]*StoreTx),
		byPayloadType:      make(map[int][]*StoreTx),
		nodeHashes:         newNodeSets(),
		byPathHop:          make(map[string][]*StoreTx),
		advertPubkeys:      make(map[string]int),
		rfCache:            make(map[string]*cachedResult),
		topoCache:          make(map[string]*cachedResult),
		hashCache:          make(map[string]*cachedResult),
		collisionCache:     make(map[string]*cachedResult),
		chanCache:          make(map[string]*cachedResult),
		distCache:          make(map[string]*cachedDistance),
		subpathCache:       make(map[string]*cachedResult),
		regionObsCache:     make(map[string]map[string]bool),
		areaNodeCache:      make(map[string]map[string]bool),
		areaNodeCacheTimes: make(map[string]time.Time),
		rfCacheTTL:         15 * time.Second,
	}
}

func TestResolveAreaNodes_UnknownKey(t *testing.T) {
	db := setupTestDBv2(t)
	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)
	result := s.resolveAreaNodes("UNKNOWN")
	if result != nil {
		t.Errorf("want nil for unknown area, got %v", result)
	}
}

// An area without nodes is an empty set, not nil: nil means "no filter".
func TestEmptyAreaFiltersEverything(t *testing.T) {
	srv, router := setupTestServer(t)
	cfg := &Config{Areas: map[string]AreaEntry{
		"NONE": {Label: "No nodes", Polygon: [][2]float64{{10, 10}, {11, 10}, {11, 11}}},
	}}
	srv.store.config = cfg
	srv.cfg.Areas = cfg.Areas

	if m := srv.store.resolveAreaNodes("NONE"); m == nil || len(m) != 0 {
		t.Fatalf("resolveAreaNodes = %v, want an empty set", m)
	}
	list := func(area string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/nodes?limit=100&area="+area, nil))
		var got NodeListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return len(got.Nodes)
	}
	if list("") == 0 || list("NONE") != 0 {
		t.Errorf("/api/nodes: %d nodes without a filter, %d in an empty area; want some and 0", list(""), list("NONE"))
	}
	if n := len(srv.store.GetBulkHealth(100, "", "NONE")); n != 0 {
		t.Errorf("bulk health of an empty area has %d nodes", n)
	}
}

// A failed query keeps the last known set and is tried again on the next call.
func TestResolveAreaNodes_QueryFails(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk1', 50.85, 4.35)`)
	bel := AreaEntry{Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}}
	s := newTestStoreWithDB(t, db, &Config{Areas: map[string]AreaEntry{"BEL": bel}})
	s.resolveAreaNodes("BEL")
	read := s.areaNodeCacheTimes["BEL"]
	mustExecDB(t, db, `ALTER TABLE nodes RENAME TO nodes_gone`)
	if m := s.loadAreaNodes("BEL", bel); !m["pk1"] {
		t.Errorf("after a failed query: %v, want the last known set", m)
	}
	if s.areaNodeCacheTimes["BEL"] != read {
		t.Error("a failed query must not count as a refresh")
	}
	if m := s.loadAreaNodes("OTHER", bel); m != nil {
		t.Errorf("never read: %v, want nil", m)
	}
	if _, cached := s.areaNodeCacheTimes["OTHER"]; cached {
		t.Error("a failed query must not be cached")
	}
}

// Hash sizes under an area filter count the adverts of area nodes only, and the
// shared capability snapshot does not depend on the filter.
func TestAnalyticsHashSizesAreaFilter(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, name, role, lat, lon) VALUES ('aa01', 'In', 'repeater', 50.85, 4.35), ('bb01', 'Out', 'repeater', 10, 10)`)
	s := newTestStoreWithDB(t, db, &Config{Areas: map[string]AreaEntry{
		"BEL":  {Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
		"NONE": {Polygon: [][2]float64{{70, 70}, {71, 70}, {71, 71}}},
	}})
	for i, p := range []struct {
		typ          int
		raw, decoded string
	}{
		{PayloadADVERT, "1141cc01", `{"pubKey":"aa01","name":"In"}`},
		{PayloadADVERT, "1141cc01", `{"pubKey":"bb01","name":"Out"}`},
		{PayloadGRP_TXT, "1541cc01", `{}`}, // sender unknown
	} {
		s.packets = append(s.packets, &StoreTx{
			Hash: fmt.Sprint(i), RawHex: p.raw, PathJSON: `["cc01"]`, PayloadType: &p.typ,
			DecodedJSON: p.decoded, FirstSeen: "2026-01-01T00:00:00Z",
		})
	}
	for area, want := range map[string]int{"": 3, "BEL": 1, "NONE": 0} {
		res := s.computeAnalyticsHashSizesWithCapability("", area, TimeWindow{})
		if got := res["distribution"].(map[string]int)["2"]; got != want {
			t.Errorf("area %q: %d packets with 2-byte hops, want %d", area, got, want)
		}
		if got := s.mbCapIndex["bb01"].Status; got != "confirmed" {
			t.Errorf("area %q: snapshot has bb01 as %q, want confirmed", area, got)
		}
	}
}

func TestResolveAreaNodes_CacheHit(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('pk1', 50.85, 4.35)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	r1 := s.resolveAreaNodes("BEL")
	if !r1["pk1"] {
		t.Fatal("pk1 should be in area BEL on first call")
	}

	// Delete node so a live DB query would return nothing — second call must use cache.
	mustExecDB(t, db, `DELETE FROM nodes WHERE public_key = 'pk1'`)

	r2 := s.resolveAreaNodes("BEL")
	if !r2["pk1"] {
		t.Fatal("cache hit should still return pk1 after DB delete")
	}
}

// ingestAdvert adds a synthetic ADVERT packet to the store's in-memory packet list.
func ingestAdvert(t *testing.T, s *PacketStore, hash, decodedJSON string) {
	t.Helper()
	pt := PayloadADVERT
	tx := &StoreTx{
		Hash:        hash,
		FirstSeen:   "2026-01-01T00:00:00Z",
		PayloadType: &pt,
		DecodedJSON: decodedJSON,
	}
	s.mu.Lock()
	s.packets = append(s.packets, tx)
	s.byHash[hash] = tx
	s.byPayloadType[PayloadADVERT] = append(s.byPayloadType[PayloadADVERT], tx)
	s.mu.Unlock()
}

func TestFilterPacketsByArea(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('inside-node', 50.85, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('outside-node', 48.0, 4.35)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	ingestAdvert(t, s, "hash-in", `{"public_key":"inside-node","name":"Inside"}`)
	ingestAdvert(t, s, "hash-out", `{"public_key":"outside-node","name":"Outside"}`)

	result := s.QueryPackets(PacketQuery{Limit: 50, Area: "BEL"})
	if result.Total != 1 {
		t.Fatalf("want 1 packet in area BEL, got %d (packets: %v)", result.Total, result.Packets)
	}
}

func TestAnalyticsRFAreaFilter(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('inside-node', 50.85, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('outside-node', 48.0, 4.35)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	ingestAdvert(t, s, "hash-rf-in", `{"public_key":"inside-node","name":"Inside"}`)
	ingestAdvert(t, s, "hash-rf-out", `{"public_key":"outside-node","name":"Outside"}`)

	result := s.GetAnalyticsRF("", "BEL")
	if result == nil {
		t.Fatal("GetAnalyticsRF returned nil")
	}
	total, _ := result["totalTransmissions"].(int)
	if total != 1 {
		t.Errorf("want totalTransmissions=1 for BEL, got %d", total)
	}
}

// Two observers report the first advert. Only one reports the second
// advert and the message without an attributable sender.
func TestAnalyticsRFRegionAndArea(t *testing.T) {
	srv, router := setupTestServer(t)
	srv.cfg.Areas = map[string]AreaEntry{
		"LOCAL": {Label: "Local", Polygon: [][2]float64{{37, -123}, {38, -123}, {38, -121}, {37, -121}}},
		"EMPTY": {Label: "Empty", Polygon: [][2]float64{{10, 10}, {11, 10}, {11, 11}}},
	}
	srv.store.config = srv.cfg

	for _, tc := range []struct {
		query           string
		reports, hashes int
	}{
		{"", 4, 3},
		{"region=SJC", 3, 3},
		{"area=LOCAL", 3, 2},
		{"region=SJC&area=LOCAL", 2, 2},
		{"region=SJC,SFO&area=LOCAL", 3, 2},
		{"region=SJC&area=EMPTY", 0, 0},
	} {
		var got RFAnalyticsResponse
		getJSON(t, router, "/api/analytics/rf?"+tc.query, &got)
		if got.TotalAllPackets != tc.reports || got.TotalTransmissions != tc.hashes {
			t.Errorf("%q: got %d reports and %d hashes, want %d and %d", tc.query,
				got.TotalAllPackets, got.TotalTransmissions, tc.reports, tc.hashes)
		}
	}
}

// ingestChanMsg adds a synthetic GRP_TXT packet with the given sender pubkey and channel hash.
func ingestChanMsg(t *testing.T, s *PacketStore, hash, senderPK string, chanHash int) {
	t.Helper()
	pt := PayloadGRP_TXT
	decodedJSON := fmt.Sprintf(`{"public_key":%q,"channelHash":%d}`, senderPK, chanHash)
	tx := &StoreTx{
		Hash:        hash,
		FirstSeen:   "2026-01-01T00:00:00Z",
		PayloadType: &pt,
		DecodedJSON: decodedJSON,
	}
	s.mu.Lock()
	s.packets = append(s.packets, tx)
	s.byHash[hash] = tx
	s.byPayloadType[PayloadGRP_TXT] = append(s.byPayloadType[PayloadGRP_TXT], tx)
	s.mu.Unlock()
}

func TestAnalyticsChannelsAreaFilter(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('inside-node', 50.85, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('outside-node', 48.0, 4.35)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	// inside-node sends on channel hash 42, outside-node on channel hash 99.
	ingestChanMsg(t, s, "ch-in", "inside-node", 42)
	ingestChanMsg(t, s, "ch-out", "outside-node", 99)

	unfiltered := s.GetAnalyticsChannels("", "")
	filtered := s.GetAnalyticsChannels("", "BEL")
	if filtered == nil {
		t.Fatal("GetAnalyticsChannels returned nil")
	}
	unfilteredCount, _ := unfiltered["activeChannels"].(int)
	filteredCount, _ := filtered["activeChannels"].(int)
	if unfilteredCount != 2 {
		t.Errorf("want 2 active channels unfiltered, got %d", unfilteredCount)
	}
	if filteredCount != 1 {
		t.Errorf("want 1 active channel for BEL, got %d", filteredCount)
	}
}

func TestGetNodePubkeysInArea_BoundingBox(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('in', 50.5, 5.0)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('out', 52.0, 5.0)`)

	minLat, maxLat, minLon, maxLon := 50.0, 51.5, 2.5, 6.4
	entry := AreaEntry{LatMin: &minLat, LatMax: &maxLat, LonMin: &minLon, LonMax: &maxLon}
	pks, err := db.GetNodePubkeysInArea(entry)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if len(pks) != 1 || pks[0] != "in" {
		t.Errorf("want [in], got %v", pks)
	}
}

func TestHandleConfigAreas(t *testing.T) {
	db := setupTestDBv2(t)
	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
		"MST": {Label: "Maastricht"},
	}}

	r := mux.NewRouter()
	srv := &Server{db: db, cfg: cfg}
	r.HandleFunc("/api/config/areas", srv.handleConfigAreas).Methods("GET")

	req := httptest.NewRequest(http.MethodGet, "/api/config/areas", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var result []map[string]string
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("want 2 areas, got %d", len(result))
	}
	keys := map[string]bool{}
	for _, entry := range result {
		keys[entry["key"]] = true
		if entry["label"] == "" {
			t.Errorf("missing label for key %q", entry["key"])
		}
	}
	if !keys["BEL"] || !keys["MST"] {
		t.Errorf("expected BEL and MST, got %v", keys)
	}
}

func TestHandleConfigAreasEmpty(t *testing.T) {
	db := setupTestDBv2(t)
	cfg := &Config{}

	r := mux.NewRouter()
	srv := &Server{db: db, cfg: cfg}
	r.HandleFunc("/api/config/areas", srv.handleConfigAreas).Methods("GET")

	req := httptest.NewRequest(http.MethodGet, "/api/config/areas", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var result []interface{}
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("want empty array, got %v", result)
	}
}

func TestResolveAreaNodes_CalledBeforeRLock(t *testing.T) {
	// Verify resolveAreaNodes doesn't deadlock when called concurrently with writes.
	// This test catches the anti-pattern where resolveAreaNodes (which does a DB
	// query) is called while holding s.mu.RLock().
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('n1', 50.85, 4.35)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)
	ingestAdvert(t, s, "h1", `{"public_key":"n1","name":"N1"}`)

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.GetBulkHealth(10, "", "BEL")
		}()
	}
	wg.Wait() // must not deadlock
}

func TestResolveAreaNodes_PerKeyTTL(t *testing.T) {
	db := setupTestDBv2(t)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('bel-node', 50.85, 4.35)`)
	mustExecDB(t, db, `INSERT INTO nodes (public_key, lat, lon) VALUES ('nl-node', 52.4, 4.9)`)

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
		"NL":  {Label: "Netherlands", Polygon: [][2]float64{{51.5, 3.4}, {53.6, 3.4}, {53.6, 7.2}, {51.5, 7.2}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	// Populate both keys into cache.
	r1 := s.resolveAreaNodes("BEL")
	if !r1["bel-node"] {
		t.Fatal("bel-node should be in BEL")
	}
	r2 := s.resolveAreaNodes("NL")
	if !r2["nl-node"] {
		t.Fatal("nl-node should be in NL")
	}

	// Delete both nodes from DB to prove cache still serves them.
	mustExecDB(t, db, `DELETE FROM nodes`)

	// BEL cache should still be warm (not evicted by NL query).
	r3 := s.resolveAreaNodes("BEL")
	if !r3["bel-node"] {
		t.Error("BEL cache was evicted by NL query (global TTL bug)")
	}
	// NL cache should still be warm too.
	r4 := s.resolveAreaNodes("NL")
	if !r4["nl-node"] {
		t.Error("NL cache was evicted unexpectedly")
	}
}

func TestGetBulkHealth_AreaBypassesCap(t *testing.T) {
	db := setupTestDBv2(t)

	// Insert 510 nodes inside BEL — all at 50.85, 4.35.
	for i := 0; i < 510; i++ {
		mustExecDB(t, db, fmt.Sprintf(
			`INSERT INTO nodes (public_key, lat, lon) VALUES ('node-%d', 50.85, 4.35)`, i,
		))
	}

	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	s := newTestStoreWithDB(t, db, cfg)

	// With limit=10 but area filter active, all 510 in-area nodes must be returned.
	result := s.GetBulkHealth(10, "", "BEL")
	if len(result) != 510 {
		t.Errorf("want 510 nodes from area BEL, got %d", len(result))
	}
}

// An unknown area key filters nothing, so it is answered as the unfiltered
// request: no full computation and no cache entry of its own per key.
func TestUnknownAreaKeyIsTheUnfilteredRequest(t *testing.T) {
	srv, router := setupTestServer(t)
	cfg := &Config{Areas: map[string]AreaEntry{
		"BEL": {Label: "Belgium", Polygon: [][2]float64{{50.0, 2.5}, {51.5, 2.5}, {51.5, 6.4}, {50.0, 6.4}}},
	}}
	srv.store.config = cfg
	srv.cfg.Areas = cfg.Areas

	for key, want := range map[string]string{"": "", "BEL": "BEL", "nope": "", "bel": ""} {
		r := httptest.NewRequest("GET", "/api/analytics/hash-sizes?area="+key, nil)
		if got := srv.areaParam(r); got != want {
			t.Errorf("areaParam(%q) = %q, want %q", key, got, want)
		}
	}

	get := func(area string) string {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/hash-sizes?area="+area, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("area %q: status %d", area, w.Code)
		}
		return w.Body.String()
	}
	if get("nope") != get("") {
		t.Error("an unknown area key must answer as the unfiltered request")
	}
	for _, path := range []string{"rf", "topology", "channels", "distance", "hash-collisions"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/analytics/"+path+"?area=nope", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s?area=nope: status %d, the cache check below would prove nothing", path, w.Code)
		}
	}
	srv.store.cacheMu.Lock()
	defer srv.store.cacheMu.Unlock()
	for name, keys := range map[string][]string{
		"hash sizes": cacheKeysOf(srv.store.hashCache), "rf": cacheKeysOf(srv.store.rfCache),
		"topology": cacheKeysOf(srv.store.topoCache), "channels": cacheKeysOf(srv.store.chanCache),
		"collisions": cacheKeysOf(srv.store.collisionCache),
	} {
		for _, k := range keys {
			if strings.HasSuffix(k, "nope") {
				t.Errorf("an unknown area key got a %s cache entry of its own: %q", name, k)
			}
		}
	}
	for k := range srv.store.distCache {
		if strings.HasSuffix(k, "nope") {
			t.Errorf("an unknown area key got a distance cache entry of its own: %q", k)
		}
	}
}

func cacheKeysOf(m map[string]*cachedResult) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
