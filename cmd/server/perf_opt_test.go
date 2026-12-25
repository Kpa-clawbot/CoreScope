package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/rand"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedValues(t *testing.T) {
	for _, v := range []float64{-30, -12.75, 0, 5.25, 30} {
		if p := sharedSNR(v); *p != v || p != sharedSNR(v) {
			t.Errorf("SNR %v: got %v, shared=%v", v, *p, p == sharedSNR(v))
		}
	}
	for _, v := range []float64{-160, -104, 0, 20} {
		if p := sharedRSSI(v); *p != v || p != sharedRSSI(v) {
			t.Errorf("RSSI %v: got %v, shared=%v", v, *p, p == sharedRSSI(v))
		}
	}
	// Anything else keeps its exact value.
	for _, v := range []float64{5.123, -30.25, 30.25, 1e300, -1e300, math.Nextafter(5.25, 6)} {
		if got := *sharedSNR(v); got != v {
			t.Errorf("SNR %v became %v", v, got)
		}
		if got := *sharedRSSI(v); got != v {
			t.Errorf("RSSI %v became %v", v, got)
		}
	}
	for _, v := range []int{math.MinInt, -17, -16, 0, 255, 256, math.MaxInt} {
		if got := *sharedInt(v); got != v {
			t.Errorf("int %d became %d", v, got)
		}
	}
}

// A full table starts over instead of never sharing a new path again.
func TestInternPathKeepsWorkingWhenFull(t *testing.T) {
	internPathMu.Lock()
	saved := internPathTable
	internPathTable = make(map[string]string)
	for i := 0; i < internPathMax; i++ {
		internPathTable[fmt.Sprint(i)] = ""
	}
	internPathMu.Unlock()
	defer func() {
		internPathMu.Lock()
		internPathTable = saved
		internPathMu.Unlock()
	}()
	path := strings.Clone(`["AA","BB"]`)
	if got := internPath(path); got != path {
		t.Fatalf("got %q", got)
	}
	if n := len(internPathTable); n != 1 {
		t.Errorf("table holds %d paths after it filled up, want 1", n)
	}
	long := `["` + strings.Repeat("A", internPathMaxLen) + `"]`
	if got := internPath(long); got != long || len(internPathTable) != 1 {
		t.Error("a long path must pass through without being kept")
	}
}

// The loaders used to have SQLite format the timestamp.
func TestObsTimesMatchesSQLite(t *testing.T) {
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var times obsTimes
	rng := rand.New(rand.NewSource(1))
	values := []interface{}{int64(0), int64(1), int64(1_790_000_000), int64(1_790_000_000), int64(maxObsEpoch - 1), 1_790_000_000.25, nil}
	for i := 0; i < 200; i++ {
		values = append(values, rng.Int63n(4_000_000_000))
	}
	for _, v := range values {
		var want sql.NullString
		if err := conn.QueryRow(`SELECT strftime('%Y-%m-%dT%H:%M:%fZ', ?, 'unixepoch')`, v).Scan(&want); err != nil {
			t.Fatal(err)
		}
		got, nano := times.parse(v)
		if got != want.String {
			t.Errorf("%v: got %q, SQLite says %q", v, got, want.String)
		}
		if parsed, ok := parseObsTimestamp(got); ok && nano != 0 && parsed.UnixNano() != nano {
			t.Errorf("%v: nanoseconds %d, want %d", v, nano, parsed.UnixNano())
		}
	}
	// The v2 schema stores text.
	for in, want := range map[string]string{
		"2026-01-02 03:04:05":      "2026-01-02T03:04:05.000Z",
		"2026-01-02 03:04:05.678":  "2026-01-02T03:04:05.678Z",
		"2026-01-02T03:04:05.000Z": "2026-01-02T03:04:05.000Z",
		"":                         "",
		"yesterday":                "yesterday",
	} {
		if got, _ := times.parse(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
		if got, _ := times.parse([]byte(in)); got != want {
			t.Errorf("[]byte %q: got %q, want %q", in, got, want)
		}
	}
}

func TestFirstByIDMatchesFullSort(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 50; round++ {
		n := 1 + rng.Intn(300)
		txs := make([]*StoreTx, n)
		for i, id := range rng.Perm(n) {
			txs[i] = &StoreTx{ID: id}
		}
		before := slices.Clone(txs)
		for _, ascending := range []bool{true, false} {
			want := slices.Clone(txs)
			sort.Slice(want, func(i, j int) bool { return (want[i].ID < want[j].ID) == ascending })
			for _, k := range []int{0, 1, n / 2, n} {
				if got := firstByID(txs, k, ascending); !slices.Equal(got, want[:k]) {
					t.Fatalf("n=%d k=%d ascending=%v: wrong page", n, k, ascending)
				}
			}
		}
		if !slices.Equal(txs, before) {
			t.Fatal("the input was reordered")
		}
	}
}

func TestAnalyticsCacheIsBounded(t *testing.T) {
	m := map[string]*cachedResult{}
	now := time.Now()
	for i := 0; i < 3*maxAnalyticsCacheEntries; i++ {
		putAnalyticsCache(m, fmt.Sprint(i), &cachedResult{expiresAt: now.Add(time.Hour + time.Duration(i)*time.Second)})
	}
	last := fmt.Sprint(3*maxAnalyticsCacheEntries - 1)
	if len(m) != maxAnalyticsCacheEntries || m[last] == nil || m["0"] != nil {
		t.Fatalf("%d entries, newest kept=%v, oldest kept=%v", len(m), m[last] != nil, m["0"] != nil)
	}
	putAnalyticsCache(m, last, &cachedResult{expiresAt: now.Add(-time.Second)})
	if len(m) != maxAnalyticsCacheEntries {
		t.Error("replacing an entry must not evict another one")
	}
	putAnalyticsCache(m, "new", &cachedResult{expiresAt: now.Add(time.Hour)})
	if m[last] != nil || m["new"] == nil || len(m) != maxAnalyticsCacheEntries {
		t.Error("an expired entry must go before a fresh one")
	}
}

func TestRemoveBatchFromResolvedPubkeyIndex(t *testing.T) {
	s := NewPacketStore(nil, &PacketStoreConfig{})
	s.useResolvedPathIndex = true
	s.addToResolvedPubkeyIndex(1, []string{"pk1", "pk2"})
	s.addToResolvedPubkeyIndex(2, []string{"pk1"})
	s.addToResolvedPubkeyIndex(3, []string{"pk2", "pk3"})
	s.removeBatchFromResolvedPubkeyIndex(map[int]struct{}{1: {}, 3: {}, 99: {}})
	if got, want := s.resolvedPubkeyIndex, (map[uint64][]int{resolvedPubkeyHash("pk1"): {2}}); !reflect.DeepEqual(got, want) {
		t.Errorf("index %v, want %v", got, want)
	}
	if got, want := s.resolvedPubkeyReverse, (map[int][]uint64{2: {resolvedPubkeyHash("pk1")}}); !reflect.DeepEqual(got, want) {
		t.Errorf("reverse map %v, want %v", got, want)
	}
}

func TestFirstLastHopMatchesParsedPath(t *testing.T) {
	for _, p := range []string{"", "[]", "null", `["AA"]`, `["AA","BB"]`, `["AA","BB","CC"]`, `[ "01FA" , "02FB" ]`} {
		path := parsePathJSON(p)
		first, last, n := firstLastHop(p)
		if n != len(path) || n > 0 && (first != path[0] || last != path[n-1]) {
			t.Errorf("%q: got %q, %q, %d for %v", p, first, last, n, path)
		}
	}
}

func TestNewestObs(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 1, 20, 21, 500} {
		obs := make([]*StoreObs, n)
		for i := range obs {
			obs[i] = &StoreObs{ID: i, Timestamp: fmt.Sprintf("2026-01-01T00:%02d:00.000Z", rng.Intn(60))}
		}
		want := slices.Clone(obs)
		sort.SliceStable(want, func(i, j int) bool { return want[i].Timestamp > want[j].Timestamp })
		if got := newestObs(obs, 20); !slices.Equal(got, want[:min(n, 20)]) {
			t.Errorf("n=%d: wrong selection or order", n)
		}
	}
}

func TestValueCountsMatchesSamples(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{1, 2, 3, 1000, 1001} {
		counts, samples := valueCounts{}, make([]float64, n)
		for i := range samples {
			samples[i] = math.Round(rng.NormFloat64()*40) / 4
			counts[samples[i]]++
		}
		sort.Float64s(samples)
		sum := 0.0
		for _, v := range samples {
			sum += v
		}
		avg, variance := sum/float64(n), 0.0
		for _, v := range samples {
			variance += (v - avg) * (v - avg)
		}
		got := counts.stats()
		if got.n != n || got.min != samples[0] || got.max != samples[n-1] || got.median != samples[n/2] {
			t.Errorf("n=%d: %+v, want min %v max %v median %v", n, got, samples[0], samples[n-1], samples[n/2])
		}
		if math.Abs(got.avg-avg) > 1e-9 || math.Abs(got.stdDev-math.Sqrt(variance/float64(n))) > 1e-9 {
			t.Errorf("n=%d: avg %v stddev %v, want %v %v", n, got.avg, got.stdDev, avg, math.Sqrt(variance/float64(n)))
		}
		total := 0
		for _, bin := range counts.histogram(got, 20)["bins"].([]map[string]interface{}) {
			total += bin["count"].(int)
		}
		if total != n {
			t.Errorf("n=%d: the histogram holds %d samples", n, total)
		}
	}
	if got := (valueCounts{}).stats(); got != (valueStats{}) {
		t.Errorf("no samples: %+v", got)
	}
}

func TestRFScatterIsAnEvenSample(t *testing.T) {
	for _, n := range []int{0, 1, 999, 1000, 1001, 2000, 123457} {
		var s rfScatter
		for i := 0; i < n; i++ {
			s.add(rfScatterPoint{SNR: float64(i)})
		}
		if len(s.points) > maxScatterPoints || len(s.points) < min(n, maxScatterPoints/2) {
			t.Errorf("n=%d: %d points", n, len(s.points))
		}
		for i, p := range s.points {
			if p.SNR != float64(i*s.step) {
				t.Fatalf("n=%d: point %d is sample %v, want every %dth", n, i, p.SNR, s.step)
			}
		}
	}
}

func TestIdleGateLoop(t *testing.T) {
	run := func(pause bool) (g *idleGate, loaded chan struct{}, runs *atomic.Int64) {
		g, loaded, runs = newIdleGate(pause), make(chan struct{}), new(atomic.Int64)
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			g.loop(10*time.Millisecond, loaded, stop, func() { runs.Add(1) })
		}()
		t.Cleanup(func() { close(stop); <-done })
		return g, loaded, runs
	}
	atLeast := func(runs *atomic.Int64, n int64) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); runs.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d computes, want at least %d", runs.Load(), n)
			}
		}
	}

	_, _, always := run(false)
	atLeast(always, 3)

	g, loaded, runs := run(true)
	time.Sleep(100 * time.Millisecond)
	if n := runs.Load(); n != 0 {
		t.Fatalf("%d computes although nothing was read", n)
	}
	g.markRead() // paused: recompute now
	atLeast(runs, 1)
	close(loaded) // the startup load ended: recompute, read or not
	atLeast(runs, 2)

	(*idleGate)(nil).markRead() // the recomputer has not started
}

// A geo-far pair is rejected for every observation but logged once.
func TestGeoFarEdgeLoggedOnce(t *testing.T) {
	g := NewNeighborGraph()
	g.maxEdgeKm = 500
	g.nodeGeo = map[string]nodeGeoInfo{"a": {Lat: -33.9, Lon: 151.2, HasGPS: true}, "b": {Lat: 52.5, Lon: 13.4, HasGPS: true}}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(log.Default().Writer())
	for i := 0; i < 3; i++ {
		g.upsertEdge("a", "b", "", "", nil, time.Time{})
	}
	if n := strings.Count(buf.String(), "reject geo-far edge"); n != 1 || g.RejectedEdgesGeoFar != 3 || len(g.edges) != 0 {
		t.Errorf("logged %d times, counted %d, %d edges; want 1, 3, 0", n, g.RejectedEdgesGeoFar, len(g.edges))
	}
}

func TestAutoStoreBudget(t *testing.T) {
	parse := func(raw string) *Config {
		cfg := &Config{}
		if err := json.Unmarshal([]byte(raw), cfg); err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	for _, tc := range []struct {
		name, config string
		env          bool
		cgroup, host int64
		want         int
	}{
		{"nothing configured", `{}`, false, 0, 8000, 4000},
		{"packetStore without a limit", `{"packetStore":{"retentionHours":24}}`, false, 0, 8000, 4000},
		{"container limit", `{}`, false, 1024, 8000, 512},
		{"container limit above the machine", `{}`, false, 16000, 8000, 4000},
		{"unknown memory", `{}`, false, 0, 0, 0},
		{"explicitly unlimited", `{"packetStore":{"maxMemoryMB":0}}`, false, 0, 8000, 0},
		{"store limit", `{"packetStore":{"maxMemoryMB":100}}`, false, 0, 8000, 0},
		{"runtime limit", `{"runtime":{"maxMemoryMB":100}}`, false, 0, 8000, 0},
		{"GOMEMLIMIT", `{}`, true, 0, 8000, 0},
	} {
		if got := autoStoreBudgetMB(parse(tc.config), tc.env, tc.cgroup, tc.host); got != tc.want {
			t.Errorf("%s: %d MiB, want %d", tc.name, got, tc.want)
		}
	}
	if got := parse(`{"packetStore":{"maxMemoryMB":7,"retentionHours":24}}`).PacketStore; got.MaxMemoryMB != 7 || got.RetentionHours != 24 {
		t.Errorf("config lost values: %+v", got)
	}
	if got := parseMemTotalMB("MemFree: 1 kB\nMemTotal:       8175428 kB\n"); got != 7983 {
		t.Errorf("MemTotal = %d MiB, want 7983", got)
	}
}

// meshDB writes a database of n transmissions, each heard by obsPer observers
// within a few seconds, spread over the last span.
func meshDB(t testing.TB, n, obsPer int, span time.Duration) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mesh.db")
	rw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Exec(`
		CREATE TABLE nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT, first_seen TEXT, advert_count INTEGER);
		CREATE TABLE observers (idx INTEGER PRIMARY KEY, id TEXT, name TEXT, iata TEXT, inactive INTEGER, last_seen TEXT);
		CREATE TABLE transmissions (id INTEGER PRIMARY KEY, raw_hex TEXT, hash TEXT UNIQUE, first_seen TEXT, route_type INTEGER, payload_type INTEGER,
			payload_version INTEGER, decoded_json TEXT, from_pubkey TEXT, last_seen INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, observer_idx INTEGER, direction TEXT, snr REAL, rssi REAL,
			score INTEGER, path_json TEXT, timestamp INTEGER, raw_hex TEXT, resolved_path TEXT);
		CREATE INDEX idx_observations_tx_ts ON observations(transmission_id, timestamp);
		CREATE INDEX idx_observations_timestamp ON observations(timestamp)`); err != nil {
		t.Fatal(err)
	}
	tx, err := rw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...interface{}) {
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(1))
	const nodes = 200
	pk := func(i int) string { return fmt.Sprintf("%02x%04x%058x", i%256, i*7919%65536, i) }
	for i := 0; i < nodes; i++ {
		exec(`INSERT INTO nodes VALUES (?, ?, 'repeater', ?, ?, ?, ?, 1)`, pk(i), fmt.Sprint("node ", i), -33.0-float64(i%10)/10, 151.0, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	}
	for o := 1; o <= max(obsPer, 8); o++ {
		exec(`INSERT INTO observers VALUES (?, ?, ?, ?, 0, '')`, o, fmt.Sprintf("OBS%02d", o), fmt.Sprint("Obs ", o), []string{"SYD", "MEL"}[o%2])
	}
	start := time.Now().UTC().Add(-span)
	for i := 1; i <= n; i++ {
		at := start.Add(span * time.Duration(i-1) / time.Duration(n))
		typ, from, decoded := 5, interface{}(nil), `{"type":"GRP_TXT","text":"hello"}`
		if i%4 == 0 {
			sender := pk(rng.Intn(nodes))
			typ, from, decoded = 4, sender, `{"type":"ADVERT","pubKey":"`+sender+`"}`
		}
		last := at.Unix()
		for o := 0; o < obsPer; o++ {
			hops := make([]string, rng.Intn(4))
			raw := fmt.Sprintf("%02X%02X", typ<<2|1, 1<<6|len(hops))
			for h := range hops {
				hops[h] = strings.ToUpper(pk(rng.Intn(nodes))[:4])
				raw += hops[h]
			}
			path, _ := json.Marshal(hops)
			ts := at.Unix() + int64(rng.Intn(5))
			last = max(last, ts)
			exec(`INSERT INTO observations (transmission_id, observer_idx, direction, snr, rssi, path_json, timestamp, raw_hex) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				i, o+1, []interface{}{"rx", "rx", "rx", "tx", nil}[rng.Intn(5)], float64(rng.Intn(80)-40)/4, -60-rng.Intn(60), string(path), ts, raw+"DEADBEEF")
		}
		exec(`INSERT INTO transmissions VALUES (?, ?, ?, ?, 1, ?, 0, ?, ?, ?)`, i, "1500DEADBEEF", fmt.Sprintf("h%d", i), at.Format(time.RFC3339), typ, decoded, from, last)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func loadedStore(t testing.TB, db *DB, cfg *PacketStoreConfig) *PacketStore {
	t.Helper()
	s := NewPacketStore(db, cfg)
	if err := s.RunStartupLoad(500); err != nil {
		t.Fatal(err)
	}
	return s
}

// Requests must be answered while a chunk is read from SQLite.
func TestLoadChunkedReadsWithoutStoreLock(t *testing.T) {
	s := NewPacketStore(meshDB(t, 300, 3, time.Hour), &PacketStoreConfig{})
	free := 0
	s.chunkQueriedHook = func(int) {
		if s.mu.TryLock() {
			s.mu.Unlock()
			free++
		}
	}
	if err := s.LoadChunked(100); err != nil {
		t.Fatal(err)
	}
	if free < 3 {
		t.Errorf("the store lock was free for %d of the chunk reads", free)
	}
	for _, tx := range s.packets { // picked per chunk, not in a pass at the end
		want := &StoreTx{Observations: tx.Observations}
		pickBestObservation(want)
		if tx.PathJSON != want.PathJSON || tx.ObserverID != want.ObserverID {
			t.Fatalf("tx %d shows path %s of %s, want %s of %s", tx.ID, tx.PathJSON, tx.ObserverID, want.PathJSON, want.ObserverID)
		}
	}
}

// The poller can have merged a transmission, with some of its observations,
// before the chunk that holds it is merged.
func TestLoadChunkedMergesIntoPolledTransmission(t *testing.T) {
	db := meshDB(t, 50, 4, time.Hour)
	want := loadedStore(t, db, &PacketStoreConfig{})

	s := NewPacketStore(db, &PacketStoreConfig{})
	polled := s.newPolledTx(t, want, 20)
	if err := s.RunStartupLoad(10); err != nil {
		t.Fatal(err)
	}
	if s.byHash[polled.Hash] != polled {
		t.Fatal("the polled transmission was replaced")
	}
	if len(s.packets) != len(want.packets) || s.totalObs != want.totalObs || len(s.byObsID) != len(want.byObsID) || s.maxObsID != want.maxObsID {
		t.Errorf("%d packets, %d observations (%d indexed, max %d); want %d, %d (%d, %d)", len(s.packets), s.totalObs, len(s.byObsID), s.maxObsID,
			len(want.packets), want.totalObs, len(want.byObsID), want.maxObsID)
	}
	for hash, w := range want.byHash {
		got := s.byHash[hash]
		if got.ObservationCount != w.ObservationCount || pathLen(got.PathJSON) != pathLen(w.PathJSON) || got.LatestSeen != w.LatestSeen {
			t.Errorf("%s: %d observations, path %s, latest %s; want %d, %s, %s", hash, got.ObservationCount, got.PathJSON, got.LatestSeen, w.ObservationCount, w.PathJSON, w.LatestSeen)
		}
	}
	if s.trackedBytes != want.trackedBytes {
		t.Errorf("tracked %d bytes, want %d", s.trackedBytes, want.trackedBytes)
	}
}

// newPolledTx puts transmission id of from into s with its first observation
// only, as the poller does.
func (s *PacketStore) newPolledTx(t *testing.T, from *PacketStore, id int) *StoreTx {
	t.Helper()
	src := from.byTxID[id]
	tx := &StoreTx{ID: src.ID, RawHex: src.RawHex, Hash: src.Hash, FirstSeen: src.FirstSeen, LatestSeen: src.FirstSeen,
		RouteType: src.RouteType, PayloadType: src.PayloadType, DecodedJSON: src.DecodedJSON}
	o := src.Observations[0]
	tx.addObservation(&StoreObs{ID: o.ID, TransmissionID: o.TransmissionID, ObserverID: o.ObserverID, ObserverName: o.ObserverName, ObserverIATA: o.ObserverIATA,
		Direction: o.Direction, SNR: o.SNR, RSSI: o.RSSI, PathJSON: o.PathJSON, Timestamp: o.Timestamp, relayHopHexLen: o.relayHopHexLen, reception: o.reception})
	tx.LatestSeen = max(tx.LatestSeen, o.Timestamp)
	pickBestObservation(tx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeChunkLocked(loadedChunk{packets: []*StoreTx{tx}}, nil)
	return tx
}

// The in-memory reach scan must return what the SQL scan returns, and only
// answer when it can.
func TestReachRowsMatchSQL(t *testing.T) {
	db := meshDB(t, 600, 4, 48*time.Hour)
	s := loadedStore(t, db, &PacketStoreConfig{RetentionHours: 72})
	srv := &Server{db: db, store: s}
	key := func(rows []pathRow) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = fmt.Sprintf("%+v", r)
		}
		sort.Strings(out)
		return out
	}
	since := time.Now().Add(-30 * time.Hour).Unix()
	matched := 0
	for node := 0; node < 40; node++ {
		pk := fmt.Sprintf("%02X%04X", node, node*7919%65536)
		tokens := map[string]bool{pk[:4]: true}
		got, truncated, ok := s.reachRows(tokens, since)
		if !ok || truncated {
			t.Fatalf("ok=%v truncated=%v", ok, truncated)
		}
		srv.store = nil
		want, _, err := srv.scanReachRows(t.Context(), tokens, since)
		srv.store = s
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(key(got), key(want)) {
			t.Fatalf("%v: memory\n%v\nSQL\n%v", tokens, key(got), key(want))
		}
		matched += len(got)
	}
	if matched < 100 {
		t.Fatalf("only %d rows matched, the comparison proves little", matched)
	}

	tokens := map[string]bool{"0000": true}
	if _, _, ok := s.reachRows(tokens, time.Now().Add(-80*time.Hour).Unix()); ok {
		t.Error("answered a window longer than the retention")
	}
	// A packet first seen long ago and heard again inside the window.
	s.mu.Lock()
	s.noteMissingObs(time.Now().UTC().Add(-time.Hour).Format("2006-01-02T15:04:05.000Z"))
	s.mu.Unlock()
	if _, _, ok := s.reachRows(tokens, since); ok {
		t.Error("answered although an observation inside the window is missing")
	}
	if _, _, ok := s.reachRows(tokens, time.Now().Add(-30*time.Minute).Unix()); !ok {
		t.Error("the missing observation is older than this window")
	}
	capped := loadedStore(t, meshDB(t, 1500, 8, time.Hour), &PacketStoreConfig{MaxMemoryMB: 1})
	if _, _, ok := capped.reachRows(tokens, time.Now().Add(-time.Minute).Unix()); ok {
		t.Error("answered from a store whose load was capped")
	}
}

// A page of packets must get the paths each packet got on its own.
func TestApplyResolvedPathsBatchMatchesSingle(t *testing.T) {
	db := meshDB(t, 40, 3, time.Hour)
	rw, err := sql.Open("sqlite3", db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Exec(`UPDATE observations SET resolved_path = '["' || id || '"]' WHERE id % 3 != 0`); err != nil {
		t.Fatal(err)
	}
	jobs := func(s *PacketStore) (out []rpJob) {
		for _, tx := range s.packets {
			out = append(out, txRPJob(map[string]interface{}{}, tx), obsRPJob(map[string]interface{}{}, tx.Observations[0], tx))
		}
		return out
	}
	paths := func(js []rpJob) string {
		var ms []map[string]interface{}
		for _, j := range js {
			ms = append(ms, j.m)
		}
		b, _ := json.Marshal(ms)
		return string(b)
	}
	single, batch := loadedStore(t, db, &PacketStoreConfig{}), loadedStore(t, db, &PacketStoreConfig{})
	want, got := jobs(single), jobs(batch)
	for i := range want {
		single.applyResolvedPaths(want[i : i+1])
	}
	batch.applyResolvedPaths(got)
	if paths(got) != paths(want) || !strings.Contains(paths(got), "resolved_path") {
		t.Errorf("batch\n%s\nsingle\n%s", paths(got), paths(want))
	}
}

func BenchmarkLoadChunked(b *testing.B) {
	db := meshDB(b, 20000, 10, 24*time.Hour)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := NewPacketStore(db, &PacketStoreConfig{})
		if err := s.LoadChunked(5000); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAnalyticsRF(b *testing.B) {
	s := NewPacketStore(meshDB(b, 20000, 10, 24*time.Hour), &PacketStoreConfig{})
	if err := s.LoadChunked(5000); err != nil {
		b.Fatal(err)
	}
	region := map[string]bool{}
	for o := 1; o <= 10; o += 2 {
		region[fmt.Sprintf("OBS%02d", o)] = true
	}
	for name, obs := range map[string]map[string]bool{"all": nil, "region": region} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s.computeAnalyticsRF(obs, "", TimeWindow{})
			}
		})
	}
}

func BenchmarkQueryPacketsPage(b *testing.B) {
	s := NewPacketStore(nil, &PacketStoreConfig{})
	for i := 0; i < 90000; i++ {
		s.packets = append(s.packets, &StoreTx{ID: i, Hash: fmt.Sprint(i), FirstSeen: "2026-01-01T00:00:00Z"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.QueryPackets(PacketQuery{Limit: 50})
	}
}

func BenchmarkNeighborGraphBuild(b *testing.B) {
	s := NewPacketStore(meshDB(b, 20000, 10, 24*time.Hour), &PacketStoreConfig{})
	if err := s.LoadChunked(5000); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		BuildFromStore(s)
	}
}

func BenchmarkEviction(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s := NewPacketStore(nil, &PacketStoreConfig{RetentionHours: 1})
		s.useResolvedPathIndex = true
		now := time.Now().UTC()
		relays := []string{"busy-1", "busy-2", "busy-3"}
		for id := 1; id <= 20000; id++ {
			at := now
			if id <= 5000 {
				at = now.Add(-2 * time.Hour)
			}
			tx := &StoreTx{ID: id, Hash: fmt.Sprint(id), FirstSeen: at.Format(time.RFC3339), LatestSeen: at.Format(time.RFC3339)}
			s.packets = append(s.packets, tx)
			s.byHash[tx.Hash], s.byTxID[id] = tx, tx
			s.addToResolvedPubkeyIndex(id, relays)
		}
		b.StartTimer()
		if n := s.RunEviction(); n != 5000 {
			b.Fatal(n)
		}
	}
}

// TestBackgroundLoadMemoryCapMatchesHotZero verifies that stopping background
// fill intentionally at maxMemoryMB gives the same completion status as
// hotStartupHours=0 (complete=true, failed=false, measured coverage ratio, and
// SQL fallback preserved), while a genuine short read without a memory cap
// still fails.
func TestBackgroundLoadMemoryCapMatchesHotZero(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	setupSmallFixture := func(t *testing.T) *DB {
		t.Helper()
		db := setupTestDB(t)
		mustExec(t, db, `INSERT INTO observers (id, name, iata) VALUES ('OBS1', 'Obs 1', 'SYD')`)
		times := []time.Time{
			now.Add(-10 * time.Minute), // inside 1h hot window
			now.Add(-48 * time.Hour),   // outside 1h hot window, inside 168h retention
			now.Add(-96 * time.Hour),   // outside 1h hot window, inside 168h retention
		}
		for i, ts := range times {
			iso := ts.Format(time.RFC3339)
			mustExec(t, db, `INSERT INTO transmissions (id, hash, raw_hex, first_seen, payload_type, route_type)
				VALUES (?, ?, '1100DEADBEEF', ?, 4, 1)`, i+1, fmt.Sprintf("h%d", i+1), iso)
			mustExec(t, db, `INSERT INTO observations (id, transmission_id, observer_idx, direction, raw_hex, path_json, timestamp)
				VALUES (?, ?, 1, 'rx', '1100DEADBEEF', '[]', ?)`, i+1, i+1, ts.Unix())
		}
		return db
	}

	// Exact synthetic repro: 168h retention, 1h hot window, 3 retained rows,
	// 1 MiB cap reached after the 1h hot row is loaded.
	t.Run("synthetic 1MiB cap in loadBackgroundChunks", func(t *testing.T) {
		db := setupSmallFixture(t)
		defer db.Close()
		s := NewPacketStore(db, &PacketStoreConfig{
			RetentionHours:  168,
			HotStartupHours: 1,
			MaxMemoryMB:     1,
		})
		s.bgLoaderEntryHook = func() {
			s.mu.Lock()
			s.trackedBytes = 1 * 1048576
			s.mu.Unlock()
		}
		if err := s.RunStartupLoad(100); err != nil {
			t.Fatal(err)
		}
		s.mu.RLock()
		capSet := s.loadCapEdge != ""
		_, covReason := s.coverageStart(now)
		s.mu.RUnlock()
		if !capSet || !s.backgroundLoadDone.Load() || s.backgroundLoadFailed.Load() || covReason != coverageMemory {
			t.Fatalf("got cap=%v complete=%v failed=%v reason=%v err=%q, want cap=true complete=true failed=false reason=memory",
				capSet, s.backgroundLoadDone.Load(), s.backgroundLoadFailed.Load(), covReason, s.BackgroundLoadError())
		}
		if got := s.LoadCoverageRatio(); math.Abs(got-1.0/3.0) > 0.02 {
			t.Errorf("ratio=%.3f, want ~0.333", got)
		}
		// SQL fallback must still find rows older than the cap edge.
		older := s.QueryPackets(PacketQuery{
			Until: now.Add(-24 * time.Hour).Format(time.RFC3339),
			Limit: 10,
		})
		if older.Total != 2 {
			t.Errorf("SQL fallback returned %d older rows, want 2", older.Total)
		}
	})

	// Paired RunStartupLoad test with identical retention and memory settings,
	// toggling only hotStartupHours (0 vs 1), using a natural memory-capped DB.
	t.Run("paired hotStartupHours 0 vs 1 under real cap", func(t *testing.T) {
		// 1200 tx x 10 obs over 120h exceeds 1 MiB (~10 tx in 1h hot window,
		// rest older inside 168h retention).
		db := meshDB(t, 1200, 10, 120*time.Hour)
		defer db.Close()
		type state struct {
			cap           bool
			complete      bool
			failed        bool
			fallback      bool
			sqlOlderTotal int
			ratio         float64
		}
		run := func(hotHours float64) state {
			s := NewPacketStore(db, &PacketStoreConfig{
				RetentionHours:  168,
				HotStartupHours: hotHours,
				MaxMemoryMB:     1,
			})
			if err := s.RunStartupLoad(200); err != nil {
				t.Fatalf("hotStartupHours=%g: %v", hotHours, err)
			}
			s.mu.RLock()
			capSet := s.loadCapEdge != ""
			inMem := len(s.packets)
			oldest := s.oldestLoaded
			s.mu.RUnlock()
			oldestT, err := time.Parse(time.RFC3339, oldest)
			if err != nil {
				t.Fatalf("hotStartupHours=%g: parse oldestLoaded %q: %v", hotHours, oldest, err)
			}
			older := s.QueryPackets(PacketQuery{
				Until: oldestT.Add(-time.Second).Format(time.RFC3339),
				Limit: 10,
			})
			return state{
				cap:           capSet,
				complete:      s.backgroundLoadDone.Load(),
				failed:        s.backgroundLoadFailed.Load(),
				fallback:      inMem < 1200 && older.Total > 0,
				sqlOlderTotal: older.Total,
				ratio:         s.LoadCoverageRatio(),
			}
		}
		s0 := run(0)
		s1 := run(1)
		for name, st := range map[string]state{"hotStartupHours=0": s0, "hotStartupHours=1": s1} {
			if !st.cap || !st.complete || st.failed || !st.fallback {
				t.Errorf("%s: got %+v, want cap=true complete=true failed=false fallback=true", name, st)
			}
			if st.ratio <= 0 || st.ratio >= 0.90 {
				t.Errorf("%s: expected partial coverage ratio in (0, 0.90), got %.3f", name, st.ratio)
			}
		}
	})

	// Control: a genuine short read (no memory cap, loop exits early without
	// reaching retention floor) must still fail the coverage gate.
	t.Run("genuine short read still fails", func(t *testing.T) {
		db := setupSmallFixture(t)
		defer db.Close()
		s := NewPacketStore(db, &PacketStoreConfig{
			RetentionHours:  168,
			HotStartupHours: 1,
			MaxMemoryMB:     0,
		})
		s.bgLoaderEntryHook = func() {
			s.mu.Lock()
			s.oldestLoaded = "not-a-timestamp"
			s.mu.Unlock()
		}
		if err := s.RunStartupLoad(100); err != nil {
			t.Fatal(err)
		}
		if !s.backgroundLoadFailed.Load() || s.backgroundLoadDone.Load() {
			t.Errorf("expected short read to fail: complete=%v failed=%v err=%q",
				s.backgroundLoadDone.Load(), s.backgroundLoadFailed.Load(), s.BackgroundLoadError())
		}
	})
}
