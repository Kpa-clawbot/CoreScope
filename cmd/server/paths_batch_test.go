package main

import (
	"database/sql"
	"reflect"
	"testing"
)

// #2146: /api/nodes/{pk}/paths looked up each candidate's canonical resolved
// path with bestResolvedPath, one or two queries per transmission. The batched
// loader must return the same path for every transmission.

func newPathsBatchStore(t *testing.T) (*PacketStore, map[int][]rpObs) {
	t.Helper()
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Exec(`CREATE TABLE observations (
		id INTEGER PRIMARY KEY, transmission_id INTEGER, path_json TEXT, resolved_path TEXT)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		id, tx   int
		path, rp interface{}
	}{
		// tx 1 (#810): the longest path has no stored resolved_path.
		{1, 1, `["a","b","c"]`, nil},
		{2, 1, `["a","b"]`, `["aa11aa11","bb22bb22"]`},
		// tx 2: equal lengths, the first in snapshot order wins.
		{3, 2, `["a","b"]`, `["cc33cc33","dd44dd44"]`},
		{4, 2, `["a","c"]`, `["aa11aa11","ee55ee55"]`},
		// tx 3: nothing stored.
		{5, 3, `["a"]`, nil},
		// tx 4: an empty stored path counts as none.
		{6, 4, `["a"]`, ``},
		// tx 5: the match is case-insensitive.
		{7, 5, `["a","b"]`, `["AA11AA11","ff66ff66"]`},
		// tx 6: observation 9 is in the database but not in the store's
		// snapshot; it still counts for the mention, not for the best path.
		{8, 6, `["a","b"]`, `["ff66ff66","bb22bb22"]`},
		{9, 6, `["a","b","c"]`, `["aa11aa11","x","y"]`},
		// tx 7: the longest path wins over an earlier shorter one.
		{10, 7, `["a"]`, `["bb22bb22"]`},
		{11, 7, `["a","b","c"]`, `["cc33cc33","aa11aa11","dd44dd44"]`},
	}
	for _, r := range rows {
		if _, err := conn.Exec(`INSERT INTO observations (id, transmission_id, path_json, resolved_path) VALUES (?,?,?,?)`,
			r.id, r.tx, r.path, r.rp); err != nil {
			t.Fatal(err)
		}
	}
	snapshots := map[int][]rpObs{
		1: {{1, `["a","b","c"]`}, {2, `["a","b"]`}},
		2: {{3, `["a","b"]`}, {4, `["a","c"]`}},
		3: {{5, `["a"]`}},
		4: {{6, `["a"]`}},
		5: {{7, `["a","b"]`}},
		6: {{8, `["a","b"]`}},
		7: {{10, `["a"]`}, {11, `["a","b","c"]`}},
	}
	return &PacketStore{db: &DB{conn: conn}}, snapshots
}

func TestLoadCanonicalResolvedPathsMatchesBestResolvedPath(t *testing.T) {
	s, snapshots := newPathsBatchStore(t)
	got := s.loadCanonicalResolvedPaths(snapshots, false)
	for txID, snap := range snapshots {
		want := s.bestResolvedPath(txID, snap)
		if !reflect.DeepEqual(got[txID], want) {
			t.Errorf("tx %d: batched %v, bestResolvedPath %v", txID, derefAll(got[txID]), derefAll(want))
		}
		if _, present := got[txID]; present != (want != nil) {
			t.Errorf("tx %d: present in result = %v, want %v", txID, present, want != nil)
		}
	}
}

func derefAll(rp []*string) []string {
	out := make([]string, len(rp))
	for i, p := range rp {
		if p != nil {
			out[i] = *p
		}
	}
	return out
}

// #2746: packet detail reads both the nested and enriched observations. A
// NULL path must be retried without issuing one query per missing report.
func TestPacketDetailBatchesObservationPaths(t *testing.T) {
	s, snapshots := newPathsBatchStore(t)
	clearResolvedPathLRU(s)
	tx := &StoreTx{ID: 1, Hash: "detail"}
	for _, o := range snapshots[tx.ID] {
		tx.Observations = append(tx.Observations, &StoreObs{ID: o.id, TransmissionID: tx.ID, PathJSON: o.pathJSON})
	}
	// The first report is longest but NULL. Give the extra reports the
	// second report's raw path, with enough misses to cross a batch boundary.
	for i := range resolvedPathBatchSize + 1 {
		o := &StoreObs{ID: 100 + i, TransmissionID: tx.ID, PathJSON: tx.Observations[1].PathJSON}
		mustExec(t, s.db, `INSERT INTO observations (id, transmission_id, path_json) VALUES (?, ?, ?)`, o.ID, tx.ID, o.PathJSON)
		tx.Observations = append(tx.Observations, o)
	}
	mustExec(t, s.db, `UPDATE observations SET resolved_path = '["aa33aa33","bb44bb44"]' WHERE id = 100`)
	s.byTxID = map[int]*StoreTx{tx.ID: tx}
	s.byHash = map[string]*StoreTx{tx.Hash: tx}

	var singles, batches int
	s.cacheLoadHook = func(kind string) {
		switch kind {
		case "resolvedPath":
			singles++
		case "resolvedPathBatch":
			batches++
		default:
			return
		}
		if !s.mu.TryLock() {
			t.Fatal("resolved path SQL ran under the store lock")
		}
		s.mu.Unlock()
	}
	checkReads := func(name string, maxSingles, wantBatches int) {
		t.Helper()
		if singles > maxSingles || batches != wantBatches {
			t.Errorf("%s: got %d single and %d batch reads, want at most %d single and %d batch reads", name, singles, batches, maxSingles, wantBatches)
		}
		singles, batches = 0, 0
	}
	checkPath := func(row map[string]any, want ...string) {
		t.Helper()
		value, present := row["resolved_path"]
		if !present && want == nil {
			return
		}
		rp, ok := value.([]*string)
		if !ok || !reflect.DeepEqual(derefAll(rp), want) {
			t.Fatalf("id %v: got path %v, want %v", row["id"], derefAll(rp), want)
		}
	}
	checkDetail := func(name string, m map[string]any) {
		t.Helper()
		// The packet's canonical path takes two batches (the longest report,
		// then the fallback) and the reports two more.
		checkReads(name, 0, 4)
		checkPath(m, "aa11aa11", "bb22bb22") // shorter sibling is canonical
		obs, _ := m["observations"].([]map[string]any)
		if len(obs) != len(tx.Observations) {
			t.Fatalf("%s: got %d observations, want %d", name, len(obs), len(tx.Observations))
		}
		checkPath(obs[0])
		checkPath(obs[1], "aa11aa11", "bb22bb22")
		checkPath(obs[2], "aa33aa33", "bb44bb44")
		checkPath(obs[len(obs)-1])
	}
	checkDetail("by ID", s.GetTransmissionByID(tx.ID))
	checkDetail("by hash", s.GetPacketByHash(tx.Hash))
	obs := s.GetObservationsForHash(tx.Hash)
	checkReads("enriched", 0, 2)
	checkPath(obs[0])

	mustExec(t, s.db, `UPDATE observations SET resolved_path = '["aa55aa55","bb66bb66"]' WHERE transmission_id = 1 AND id > 100`)
	mustExec(t, s.db, `UPDATE observations SET resolved_path = '["aa","bb","cc"]' WHERE id = 1`)
	obs = s.GetObservationsForHash(tx.Hash)
	checkReads("retry", 0, 2)
	checkPath(obs[0], "aa", "bb", "cc")
	checkPath(obs[1], "aa11aa11", "bb22bb22")
	checkPath(obs[len(obs)-1], "aa55aa55", "bb66bb66")

	checkPath(s.GetTransmissionByID(tx.ID), "aa", "bb", "cc")
	checkPath(s.GetPacketByHash(tx.Hash), "aa", "bb", "cc")
	checkPath(s.GetObservationsForHash(tx.Hash)[1], "aa11aa11", "bb22bb22")
	checkReads("warm", 0, 0)
}

func TestLoadCanonicalResolvedPathsBatchesQueries(t *testing.T) {
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE observations (
		id INTEGER PRIMARY KEY, transmission_id INTEGER, path_json TEXT, resolved_path TEXT)`); err != nil {
		t.Fatal(err)
	}
	const n = 2*resolvedPathBatchSize + 1
	snapshots := make(map[int][]rpObs, n)
	for i := 1; i <= n; i++ {
		conn.Exec(`INSERT INTO observations (id, transmission_id, path_json, resolved_path) VALUES (?,?,?,?)`,
			i, i, `["a"]`, `["aa11aa11"]`)
		snapshots[i] = []rpObs{{i, `["a"]`}}
	}
	s := &PacketStore{db: &DB{conn: conn}}
	batched, single := 0, 0
	s.cacheLoadHook = func(kind string) {
		switch kind {
		case "resolvedPathBatch":
			batched++
		case "resolvedPath":
			single++
		}
	}
	got := s.loadCanonicalResolvedPaths(snapshots, false)
	if batched != 3 || single != 0 {
		t.Errorf("want 3 batched and 0 single queries for %d transmissions, got %d and %d", n, batched, single)
	}
	if len(got) != n {
		t.Errorf("want %d canonical paths, got %d", n, len(got))
	}
}

// #2146: an index hit with a canonical path no longer gets the per-
// transmission SQL collision check; the aggregation decides from the
// canonical path, which is what it did after that check anyway. Here the
// longest observation (the canonical one) names A and a shorter one names B:
// both A and B are index hits, only A is on the canonical path.
func TestHandleNodePaths_CanonicalPathDecidesIndexHits(t *testing.T) {
	sc := setupCollisionScenario(t, false)
	mustExec(t, sc.db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen) VALUES (43, 'BEEF', 'hash_2146', ?)`, sc.recent)
	mustExec(t, sc.db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp, resolved_path)
		VALUES (43, NULL, '["c0","aa"]', ?, ?)`, sc.recentEpoch, `["`+sc.nodeAPK+`","aaaa0000aaaa0000"]`)
	mustExec(t, sc.db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp, resolved_path)
		VALUES (43, NULL, '["c0"]', ?, ?)`, sc.recentEpoch-10, `["`+sc.nodeBPK+`"]`)
	sc.reloadStore(t)

	queries := 0
	sc.srv.store.cacheLoadHook = func(kind string) {
		if kind == "resolvedPath" {
			queries++
		}
	}
	if got := sc.query(t, sc.nodeAPK).TotalTransmissions; got != 1 {
		t.Errorf("A is on the canonical path: want 1 transmission, got %d", got)
	}
	if got := sc.query(t, sc.nodeBPK).TotalTransmissions; got != 0 {
		t.Errorf("B is only on a non-canonical observation: want 0 transmissions, got %d", got)
	}
	if queries != 0 {
		t.Errorf("want no per-transmission resolved_path queries, got %d", queries)
	}
}

// An observation already in the resolved-path LRU is served from it, as
// bestResolvedPath does, even when the stored path changed since.
func TestLoadCanonicalResolvedPathsUsesLRU(t *testing.T) {
	s, snapshots := newPathsBatchStore(t)
	s.apiResolvedPathLRU = make(map[int][]*string)
	cached := "cached00cached00"
	s.lruMu.Lock()
	s.lruPut(11, []*string{&cached}) // longest observation of tx 7
	s.lruMu.Unlock()
	got := s.loadCanonicalResolvedPaths(map[int][]rpObs{7: snapshots[7]}, false)
	want := s.bestResolvedPath(7, snapshots[7])
	if !reflect.DeepEqual(got[7], want) || len(want) != 1 || *want[0] != cached {
		t.Fatalf("batched %v, bestResolvedPath %v, want the LRU entry", derefAll(got[7]), derefAll(want))
	}
}

// /paths reads without remembering: the LRU belongs to the packet pages, and
// one /paths request can read more paths than it holds. Neither the batch of
// longest observations nor the fallback may write to it.
func TestLoadCanonicalResolvedPathsLeavesLRUAlone(t *testing.T) {
	s, snapshots := newPathsBatchStore(t)
	s.apiResolvedPathLRU = make(map[int][]*string)
	cached := "cached00cached00"
	s.lruMu.Lock()
	s.lruPut(999, []*string{&cached}) // some packet page's entry
	s.lruMu.Unlock()
	lru := func() map[int][]string {
		s.lruMu.RLock()
		defer s.lruMu.RUnlock()
		out := make(map[int][]string, len(s.apiResolvedPathLRU))
		for id, rp := range s.apiResolvedPathLRU {
			out[id] = derefAll(rp)
		}
		return out
	}
	before := lru()

	got := s.loadCanonicalResolvedPaths(snapshots, false)
	// tx 1 takes the fallback, tx 2, 5, 6 and 7 the batch of longest observations.
	if len(got) != 5 || got[1] == nil {
		t.Fatalf("%d canonical paths, want 5 with the fallback of tx 1", len(got))
	}
	if after := lru(); !reflect.DeepEqual(after, before) || len(s.lruOrder) != 1 {
		t.Errorf("the LRU changed without remember: %v, was %v", after, before)
	}

	// The packet lists remember what they read: the stored longest
	// observations (3, 6, 7, 8, 11) and the fallback's pick (2).
	s.loadCanonicalResolvedPaths(snapshots, true)
	after := lru()
	for _, id := range []int{2, 3, 6, 7, 8, 11, 999} {
		if _, ok := after[id]; !ok {
			t.Errorf("observation %d is not in the LRU after a remembering read: %v", id, after)
		}
	}
	if len(after) != 7 {
		t.Errorf("%d LRU entries after a remembering read, want 7: %v", len(after), after)
	}
}

// The same through the endpoint: a /paths request whose candidate takes the
// fallback (its longest observation has no stored path) leaves the LRU as the
// packet pages left it.
func TestHandleNodePaths_LeavesResolvedPathLRUAlone(t *testing.T) {
	sc := setupCollisionScenario(t, false)
	mustExec(t, sc.db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen) VALUES (44, 'F00D', 'hash_lru', ?)`, sc.recent)
	mustExec(t, sc.db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
		VALUES (44, NULL, '["c0","aa"]', ?)`, sc.recentEpoch)
	mustExec(t, sc.db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp, resolved_path)
		VALUES (44, NULL, '["c0"]', ?, ?)`, sc.recentEpoch-10, `["`+sc.nodeAPK+`"]`)
	sc.reloadStore(t)
	s := sc.srv.store

	cached := "cached00cached00"
	s.lruMu.Lock()
	s.lruPut(999, []*string{&cached})
	s.lruMu.Unlock()
	batches := 0
	s.cacheLoadHook = func(kind string) {
		if kind == "resolvedPathBatch" {
			batches++
		}
	}
	if got := sc.query(t, sc.nodeAPK).TotalTransmissions; got != 1 {
		t.Fatalf("A is named by the fallback path: want 1 transmission, got %d", got)
	}
	if batches != 2 {
		t.Fatalf("%d batch reads, want 2: the longest observation, then the fallback", batches)
	}
	s.lruMu.RLock()
	defer s.lruMu.RUnlock()
	if rp := s.apiResolvedPathLRU[999]; len(s.apiResolvedPathLRU) != 1 || len(s.lruOrder) != 1 || len(rp) != 1 || *rp[0] != cached {
		t.Errorf("/paths changed the LRU: %d entries, order %v", len(s.apiResolvedPathLRU), s.lruOrder)
	}
}

// A transmission whose longest observation has no stored resolved_path went
// through bestResolvedPath on its own: one query for that same observation,
// which the batch had just read, and one for all of the transmission's
// observations. 24% of the observations with a path had no resolved_path on a
// production database, so most /paths requests paid this per transmission.
// The fallback is batched too.
func TestLoadCanonicalResolvedPathsBatchesFallback(t *testing.T) {
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE observations (
		id INTEGER PRIMARY KEY, transmission_id INTEGER, path_json TEXT, resolved_path TEXT)`); err != nil {
		t.Fatal(err)
	}
	const n = 2*resolvedPathBatchSize + 1
	snapshots := make(map[int][]rpObs, n)
	for tx := 1; tx <= n; tx++ {
		longest, shorter := 2*tx-1, 2*tx
		conn.Exec(`INSERT INTO observations (id, transmission_id, path_json, resolved_path) VALUES (?,?,?,NULL)`,
			longest, tx, `["a","b"]`)
		conn.Exec(`INSERT INTO observations (id, transmission_id, path_json, resolved_path) VALUES (?,?,?,?)`,
			shorter, tx, `["a"]`, `["aa11aa11"]`)
		snapshots[tx] = []rpObs{{longest, `["a","b"]`}, {shorter, `["a"]`}}
	}
	s := &PacketStore{db: &DB{conn: conn}}
	batched, single := 0, 0
	s.cacheLoadHook = func(kind string) {
		switch kind {
		case "resolvedPathBatch":
			batched++
		case "resolvedPath":
			single++
		}
	}
	got := s.loadCanonicalResolvedPaths(snapshots, false)
	if single != 0 {
		t.Errorf("want no per-transmission queries for %d fallback transmissions, got %d", n, single)
	}
	if batched != 6 {
		t.Errorf("want 3 batched queries for the longest observations and 3 for the fallback, got %d", batched)
	}
	if len(got) != n {
		t.Fatalf("want %d canonical paths, got %d", n, len(got))
	}
	for tx, rp := range got {
		if len(rp) != 1 || rp[0] == nil || *rp[0] != "aa11aa11" {
			t.Fatalf("tx %d: got %v, want the shorter observation's path", tx, derefAll(rp))
		}
	}
}
