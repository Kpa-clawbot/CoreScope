package main

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Packet pages read resolved paths in batches (#2396 review). A packet
// without a stored resolved_path is never cached, so every request for a
// page looked each of them up again, with one or two statements per packet:
// 87 statements for the page of 50 seeded here and 61 on every later request,
// each a round trip on Postgres. A page now takes at most two statements for
// its packets and one per 500 expanded observations, and returns the same
// paths.

const (
	ppNode     = "abababababababababababababababababababababababababababababababab"
	ppPackets  = 120
	ppPageSize = 50
)

// The seeded transmissions come in four kinds, by id % 4. Each has three
// observations: A (3 hops, the longest), B (2 hops) and C (1 hop).
const (
	ppStored  = 0 // A, B and C have a stored path; payload type 2
	ppSibling = 1 // only B has one: the #810 fallback
	ppNone    = 2 // nothing stored
	ppEmpty   = 3 // A holds an empty string, B a path
)

func ppObsIDs(tx int) (a, b, c int) { return 3*tx - 2, 3*tx - 1, 3 * tx }

func ppPathA(tx int) []string {
	return []string{fmt.Sprintf("%04da1", tx), fmt.Sprintf("%04da2", tx), ""}
}
func ppPathB(tx int) []string { return []string{fmt.Sprintf("%04db1", tx), fmt.Sprintf("%04db2", tx)} }
func ppPathC(tx int) []string { return []string{fmt.Sprintf("%04dc1", tx)} }

// ppJSON renders a path as the ingestor stores it; "" is an unresolved hop.
func ppJSON(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = `"` + p + `"`
		if p == "" {
			parts[i] = "null"
		}
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// ppCanonical is the path a packet of transmission tx shows: bestResolvedPath's.
func ppCanonical(tx int) []string {
	switch tx % 4 {
	case ppStored:
		return ppPathA(tx)
	case ppSibling, ppEmpty:
		return ppPathB(tx)
	}
	return nil
}

// ppObsPath is the path observation obsID shows: its own, never a sibling's.
func ppObsPath(obsID int) []string {
	tx := (obsID + 2) / 3
	a, b, _ := ppObsIDs(tx)
	switch tx % 4 {
	case ppStored:
		switch obsID {
		case a:
			return ppPathA(tx)
		case b:
			return ppPathB(tx)
		}
		return ppPathC(tx)
	case ppSibling, ppEmpty:
		if obsID == b {
			return ppPathB(tx)
		}
	}
	return nil
}

// seedPacketPages writes ppPackets transmissions of the four kinds, all
// naming ppNode, newest id last.
func seedPacketPages(t testing.TB, exec func(query string, args ...any)) {
	t.Helper()
	base := time.Now().UTC().Truncate(time.Hour).Add(-6 * time.Hour)
	iso := func(d time.Duration) string { return base.Add(d).Format("2006-01-02T15:04:05.000Z") }
	for idx := 1; idx <= 3; idx++ {
		exec(`INSERT INTO observers (idx, id, name, last_seen, first_seen) VALUES (?, ?, ?, ?, ?)`,
			idx, fmt.Sprintf("%064d", idx), fmt.Sprintf("Obs-%d", idx), iso(0), iso(-time.Hour))
	}
	exec(`INSERT INTO nodes (public_key, name, role, last_seen, first_seen, advert_count) VALUES (?, 'Pages', 'repeater', ?, ?, 1)`,
		ppNode, iso(0), iso(-time.Hour))
	for tx := 1; tx <= ppPackets; tx++ {
		first := time.Duration(tx) * time.Minute
		ptype := 5
		if tx%4 == ppStored {
			ptype = 2
		}
		exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json, last_seen)
			VALUES (?, ?, ?, ?, 1, ?, 1, ?, ?)`,
			tx, fmt.Sprintf("11%04dAABB", tx), fmt.Sprintf("pphash%010d", tx), iso(first), ptype,
			`{"type":"TXT_MSG","pubKey":"`+ppNode+`"}`, base.Add(first+time.Minute).Unix())
		a, b, c := ppObsIDs(tx)
		var rpA, rpB, rpC any
		switch tx % 4 {
		case ppStored:
			rpA, rpB, rpC = ppJSON(ppPathA(tx)), ppJSON(ppPathB(tx)), ppJSON(ppPathC(tx))
		case ppSibling:
			rpB = ppJSON(ppPathB(tx))
		case ppEmpty:
			rpA, rpB = "", ppJSON(ppPathB(tx))
		}
		for _, o := range []struct {
			id, observer int
			path         string
			rp           any
		}{
			{a, 1, `["A1B2","C3D4","E5F6"]`, rpA},
			{b, 2, `["A1B2","C3D4"]`, rpB},
			{c, 3, `["A1B2"]`, rpC},
		} {
			exec(`INSERT INTO observations (id, transmission_id, observer_idx, direction, snr, rssi, path_json, timestamp, resolved_path)
				VALUES (?, ?, ?, 'rx', 5.5, -90.0, ?, ?, ?)`,
				o.id, tx, o.observer, o.path, base.Add(first).Unix()+int64(o.observer), o.rp)
		}
	}
}

func seedWith(t testing.TB, seed *sql.DB) func(string, ...any) {
	return func(query string, args ...any) {
		t.Helper()
		if _, err := seed.Exec(query, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, query)
		}
	}
}

// loadPacketPageStore loads everything db holds into a new store and waits
// for the background index builds, so nothing else sends statements.
func loadPacketPageStore(t testing.TB, db *DB) *PacketStore {
	t.Helper()
	s := NewPacketStore(db, &PacketStoreConfig{})
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if !s.WaitIndexesReady(10 * time.Second) {
		t.Fatal("background indexes never became ready")
	}
	return s
}

// ppRead is what one call sent: every statement on the wire, and the
// resolved_path reads among them by kind.
type ppRead struct{ statements, single, batched int }

// countPathReads returns a function that runs call and reports what it sent,
// and the counter behind it, which can make statements fail.
func countPathReads(t testing.TB, s *PacketStore) (func(call func()) ppRead, *statementCounter) {
	counter := countStatements(t, s.db)
	var single, batched int
	s.cacheLoadHook = func(kind string) {
		switch kind {
		case "resolvedPath":
			single++
		case "resolvedPathBatch":
			batched++
		}
	}
	return func(call func()) ppRead {
		counter.take()
		single, batched = 0, 0
		call()
		return ppRead{counter.take(), single, batched}
	}, counter
}

func ppPathOf(m map[string]interface{}) []string {
	rp, ok := m["resolved_path"].([]*string)
	if !ok {
		return nil
	}
	return derefAll(rp)
}

// checkPacketPage compares every packet of a page, and its observations when
// they are expanded, with what the seed stores for them.
func checkPacketPage(t *testing.T, name string, packets []map[string]interface{}, wantIDs []int, expanded bool) {
	t.Helper()
	if len(packets) != len(wantIDs) {
		t.Fatalf("%s: %d packets, want %d", name, len(packets), len(wantIDs))
	}
	for i, p := range packets {
		tx, _ := p["id"].(int)
		if tx != wantIDs[i] {
			t.Fatalf("%s: packet %d is transmission %v, want %d", name, i, p["id"], wantIDs[i])
		}
		if got, want := ppPathOf(p), ppCanonical(tx); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: transmission %d (kind %d) shows %v, want %v", name, tx, tx%4, got, want)
		}
		obs, _ := p["observations"].([]map[string]interface{})
		if !expanded {
			if obs != nil {
				t.Errorf("%s: transmission %d carries observations", name, tx)
			}
			continue
		}
		if len(obs) != 3 {
			t.Fatalf("%s: transmission %d has %d observations, want 3", name, tx, len(obs))
		}
		for _, o := range obs {
			id, _ := o["id"].(int)
			if got, want := ppPathOf(o), ppObsPath(id); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: observation %d of transmission %d (kind %d) shows %v, want %v", name, id, tx, tx%4, got, want)
			}
		}
	}
}

// ppNewest lists n transmission ids from the newest down, keeping those keep accepts.
func ppNewest(n int, keep func(tx int) bool) []int {
	var ids []int
	for tx := ppPackets; tx >= 1 && len(ids) < n; tx-- {
		if keep == nil || keep(tx) {
			ids = append(ids, tx)
		}
	}
	return ids
}

func TestPacketPagesReadResolvedPathsInBatches(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		reads, _ := countPathReads(t, s)
		page := ppNewest(ppPageSize, nil)

		// A page of 50: 13 packets with a stored path, 37 without one on
		// their longest observation. One batch reads the longest
		// observations, one the fallback. The same page a second time reads
		// the 37 again, because a missing path is never cached, and still
		// takes two statements: it took 87 and then 61 one by one.
		for _, name := range []string{"first request", "second request"} {
			var res *PacketResult
			got := reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize}) })
			if want := (ppRead{statements: 2, batched: 2}); got != want {
				t.Errorf("list page, %s: %+v, want %+v", name, got, want)
			}
			if res.Total != ppPackets {
				t.Errorf("list page, %s: total %d, want %d", name, res.Total, ppPackets)
			}
			checkPacketPage(t, "list page, "+name, res.Packets, page, false)
		}

		// The next page down has not been read yet.
		var res *PacketResult
		got := reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize, Offset: ppPageSize}) })
		if want := (ppRead{statements: 2, batched: 2}); got != want {
			t.Errorf("second page: %+v, want %+v", got, want)
		}
		checkPacketPage(t, "second page", res.Packets, ppNewest(2*ppPageSize, nil)[ppPageSize:], false)

		// Stored paths stay cached: a page of packets that all have one reads
		// them once and then nothing.
		two := 2
		stored := ppNewest(ppPageSize, func(tx int) bool { return tx%4 == ppStored })
		s2 := loadPacketPageStore(t, db)
		reads2, _ := countPathReads(t, s2)
		for i, want := range []ppRead{{statements: 1, batched: 1}, {}} {
			got := reads2(func() { res = s2.QueryPackets(PacketQuery{Limit: ppPageSize, Type: &two}) })
			if got != want {
				t.Errorf("page of stored paths, request %d: %+v, want %+v", i+1, got, want)
			}
			checkPacketPage(t, "page of stored paths", res.Packets, stored, false)
		}

		// With the observations expanded (the ungrouped packets page, live
		// replay) the 150 observations take one more statement, not 150.
		s3 := loadPacketPageStore(t, db)
		reads3, _ := countPathReads(t, s3)
		for _, name := range []string{"first request", "second request"} {
			got := reads3(func() { res = s3.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true}) })
			if want := (ppRead{statements: 3, batched: 3}); got != want {
				t.Errorf("expanded page, %s: %+v, want %+v", name, got, want)
			}
			checkPacketPage(t, "expanded page, "+name, res.Packets, page, true)
		}
		// Oldest first, as live replay asks for it.
		got = reads3(func() {
			res = s3.QueryPackets(PacketQuery{Limit: ppPageSize, Order: "ASC", ExpandObservations: true})
		})
		if got.single != 0 || got.batched > 3 {
			t.Errorf("expanded page, oldest first: %+v, want no single read and at most 3 batches", got)
		}
		var oldest []int
		for tx := 1; tx <= ppPageSize; tx++ {
			oldest = append(oldest, tx)
		}
		checkPacketPage(t, "expanded page, oldest first", res.Packets, oldest, true)
	})
}

// The other callers that build packet maps for several transmissions at once.
func TestNodePacketListsReadResolvedPathsInBatches(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		reads, _ := countPathReads(t, s)

		var res *PacketResult
		got := reads(func() { res = s.QueryMultiNodePackets([]string{ppNode}, ppPageSize, 0, "DESC", "", "") })
		if got.single != 0 || got.batched != 2 {
			t.Errorf("packets of a node: %+v, want no single read and 2 batches", got)
		}
		checkPacketPage(t, "packets of a node", res.Packets, ppNewest(ppPageSize, nil), false)

		// Node health shows the newest 20 packets.
		s2 := loadPacketPageStore(t, db)
		reads2, _ := countPathReads(t, s2)
		var health map[string]interface{}
		got = reads2(func() {
			var err error
			if health, err = s2.GetNodeHealth(ppNode); err != nil {
				t.Fatal(err)
			}
		})
		if got.single != 0 || got.batched != 2 {
			t.Errorf("node health: %+v, want no single read and 2 batches", got)
		}
		recent, _ := health["recentPackets"].([]map[string]interface{})
		checkPacketPage(t, "node health", recent, ppNewest(20, nil), false)
	})
}

// Packet detail: the packet's canonical path and each observation's own.
func TestPacketDetailReadsResolvedPathsInBatches(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		for _, tx := range []int{ppPackets - ppStored, ppPackets - 4 + ppSibling, ppPackets - 4 + ppNone, ppPackets - 4 + ppEmpty} {
			s := loadPacketPageStore(t, db)
			reads, _ := countPathReads(t, s)
			name := fmt.Sprintf("transmission %d (kind %d)", tx, tx%4)
			var byID, byHash map[string]interface{}
			got := reads(func() { byID = s.GetTransmissionByID(tx) })
			// One or two batches for the packet, at most one for its observations.
			if got.single != 0 || got.statements > 3 {
				t.Errorf("%s by id: %+v, want no single read and at most 3 statements", name, got)
			}
			got = reads(func() { byHash = s.GetPacketByHash(fmt.Sprintf("pphash%010d", tx)) })
			if got.single != 0 || got.statements > 3 {
				t.Errorf("%s by hash: %+v, want no single read and at most 3 statements", name, got)
			}
			checkPacketPage(t, name+" by id", []map[string]interface{}{byID}, []int{tx}, true)
			checkPacketPage(t, name+" by hash", []map[string]interface{}{byHash}, []int{tx}, true)

			// One observation by its id, and the hash's enriched observations.
			a, b, c := ppObsIDs(tx)
			for _, id := range []int{a, b, c} {
				var m map[string]interface{}
				got = reads(func() { m = s.GetPacketByID(id) })
				if got.statements > 1 {
					t.Errorf("%s, observation %d: %+v, want at most 1 statement", name, id, got)
				}
				if p, want := ppPathOf(m), ppObsPath(id); !reflect.DeepEqual(p, want) {
					t.Errorf("%s, observation %d shows %v, want %v", name, id, p, want)
				}
			}
			var enriched []map[string]interface{}
			got = reads(func() { enriched = s.GetObservationsForHash(fmt.Sprintf("pphash%010d", tx)) })
			if got.single != 0 || got.statements > 1 {
				t.Errorf("%s, enriched observations: %+v, want no single read and at most 1 statement", name, got)
			}
			if len(enriched) != 3 {
				t.Fatalf("%s: %d enriched observations, want 3", name, len(enriched))
			}
			for _, o := range enriched {
				id, _ := o["id"].(int)
				if p, want := ppPathOf(o), ppObsPath(id); !reflect.DeepEqual(p, want) {
					t.Errorf("%s, enriched observation %d shows %v, want %v", name, id, p, want)
				}
			}
		}
	})
}

// A path that is stored after a page was served shows on the next request:
// only stored paths are cached. Once it shows, it is cached like any other.
func TestPacketPageShowsPathResolvedLater(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		exec := seedWith(t, seed)
		seedPacketPages(t, exec)
		s := loadPacketPageStore(t, db)
		reads, _ := countPathReads(t, s)

		const tx = ppPackets - 4 + ppNone // nothing stored
		a, b, _ := ppObsIDs(tx)
		five := 5
		show := func() (path []string, obs map[int][]string) {
			t.Helper()
			// Payload type 5: the three kinds without a path on the longest observation.
			res := s.QueryPackets(PacketQuery{Limit: 3, Type: &five, ExpandObservations: true})
			for _, p := range res.Packets {
				if p["id"] == tx {
					obs = make(map[int][]string)
					for _, o := range p["observations"].([]map[string]interface{}) {
						obs[o["id"].(int)] = ppPathOf(o)
					}
					return ppPathOf(p), obs
				}
			}
			t.Fatalf("transmission %d is not on the page", tx)
			return nil, nil
		}

		if path, obs := show(); path != nil || obs[a] != nil || obs[b] != nil {
			t.Fatalf("before: packet shows %v, observations %v; want none", path, obs)
		}
		// A shorter observation resolves first: the packet falls back to it.
		exec(`UPDATE observations SET resolved_path = '["late-b1","late-b2"]' WHERE id = ?`, b)
		want := []string{"late-b1", "late-b2"}
		if path, obs := show(); !reflect.DeepEqual(path, want) || !reflect.DeepEqual(obs[b], want) || obs[a] != nil {
			t.Fatalf("after the shorter observation resolved: packet shows %v, observations %v", path, obs)
		}
		// Then the longest one: the packet shows that path from now on.
		exec(`UPDATE observations SET resolved_path = '["late-a1",null,"late-a3"]' WHERE id = ?`, a)
		wantA := []string{"late-a1", "", "late-a3"}
		for i := 0; i < 2; i++ {
			if path, obs := show(); !reflect.DeepEqual(path, wantA) || !reflect.DeepEqual(obs[a], wantA) || !reflect.DeepEqual(obs[b], want) {
				t.Fatalf("after the longest observation resolved (request %d): packet shows %v, observations %v", i+1, path, obs)
			}
		}
		// It is cached now: asked for alone, the packet needs no statement.
		var m map[string]interface{}
		got := reads(func() { m = s.GetTransmissionByID(tx) })
		if !reflect.DeepEqual(ppPathOf(m), wantA) {
			t.Errorf("packet detail shows %v, want %v", ppPathOf(m), wantA)
		}
		if got.single != 0 || got.statements > 1 { // its third observation still has no path
			t.Errorf("packet detail once cached: %+v, want at most the one batch for the unresolved observation", got)
		}
	})
}

// The batched reads return what the one-by-one lookups they replace return:
// bestResolvedPath for a packet and fetchResolvedPathForObs for an observation.
func TestPacketPageMatchesOneByOneLookups(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		batched := loadPacketPageStore(t, db)
		oneByOne := loadPacketPageStore(t, db) // its own LRU

		// Twice: cold, then with whatever the first pass cached.
		for pass := 1; pass <= 2; pass++ {
			res := batched.QueryPackets(PacketQuery{Limit: ppPackets, ExpandObservations: true})
			if len(res.Packets) != ppPackets {
				t.Fatalf("pass %d: %d packets, want %d", pass, len(res.Packets), ppPackets)
			}
			withPath := 0
			for _, p := range res.Packets {
				txID := p["id"].(int)
				oneByOne.mu.RLock()
				snapshot := snapshotRPObs(oneByOne.byTxID[txID])
				oneByOne.mu.RUnlock()
				want := oneByOne.bestResolvedPath(txID, snapshot)
				if got, _ := p["resolved_path"].([]*string); !reflect.DeepEqual(got, want) {
					t.Errorf("pass %d: transmission %d shows %v, bestResolvedPath %v", pass, txID, derefAll(got), derefAll(want))
				}
				if want != nil {
					withPath++
				}
				for _, o := range p["observations"].([]map[string]interface{}) {
					obsID := o["id"].(int)
					want := oneByOne.fetchResolvedPathForObs(obsID)
					if got, _ := o["resolved_path"].([]*string); !reflect.DeepEqual(got, want) {
						t.Errorf("pass %d: observation %d shows %v, fetchResolvedPathForObs %v", pass, obsID, derefAll(got), derefAll(want))
					}
				}
			}
			if withPath != ppPackets*3/4 {
				t.Fatalf("pass %d: %d packets with a path, want %d", pass, withPath, ppPackets*3/4)
			}
		}

		// Both leave the same paths in the LRU.
		lru := func(s *PacketStore) map[int][]string {
			s.lruMu.RLock()
			defer s.lruMu.RUnlock()
			out := make(map[int][]string, len(s.apiResolvedPathLRU))
			for id, rp := range s.apiResolvedPathLRU {
				out[id] = derefAll(rp)
			}
			return out
		}
		if got, want := lru(batched), lru(oneByOne); !reflect.DeepEqual(got, want) || len(want) == 0 {
			t.Errorf("the LRU after batched reads holds %d paths, after one-by-one lookups %d; they differ or are empty", len(got), len(want))
		}
	})
}

// isResolvedPathBatch matches the two batch reads.
func isResolvedPathBatch(query string) bool { return strings.Contains(query, " IN (") }

// ppFailedTwice is in the log line of a batch that failed twice.
const ppFailedTwice = "resolved_path lookups failed twice"

// A batch that fails is read once more: a pooled connection that died since
// its last use fails the one statement sent on it. The page is complete then.
func TestResolvedPathBatchIsReadAgainOnce(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		reads, counter := countPathReads(t, s)

		counter.failNext(1, isResolvedPathBatch)
		var res *PacketResult
		var got ppRead
		logged := captureLog(func() {
			got = reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true}) })
		})
		// The batch that failed, the same batch again, the fallback, the observations.
		if want := (ppRead{statements: 4, batched: 4}); got != want {
			t.Errorf("page whose first batch failed once: %+v, want %+v", got, want)
		}
		checkPacketPage(t, "page whose first batch failed once", res.Packets, ppNewest(ppPageSize, nil), true)
		if strings.Contains(logged, ppFailedTwice) {
			t.Errorf("a batch that worked the second time was logged: %s", logged)
		}
	})
}

// A batch that fails twice is given up: its packets are served without a
// resolved path, as when there is no database, in two statements. Reading
// them row by row instead sent one or two statements per row that failed for
// the same reason, 250 for this page and 20,000 for a page of 10,000 packets.
func TestResolvedPathBatchThatFailsTwiceIsLeftOut(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		reads, counter := countPathReads(t, s)
		page := ppNewest(ppPageSize, nil)
		withoutPaths := func(name string, packets []map[string]interface{}) {
			t.Helper()
			if len(packets) != ppPageSize {
				t.Fatalf("%s: %d packets, want %d", name, len(packets), ppPageSize)
			}
			for i, p := range packets {
				if p["id"] != page[i] {
					t.Fatalf("%s: packet %d is transmission %v, want %d", name, i, p["id"], page[i])
				}
				if _, has := p["resolved_path"]; has {
					t.Errorf("%s: transmission %v has a resolved path", name, p["id"])
				}
				obs, _ := p["observations"].([]map[string]interface{})
				for _, o := range obs {
					if _, has := o["resolved_path"]; has {
						t.Errorf("%s: observation %v has a resolved path", name, o["id"])
					}
				}
			}
		}

		counter.failWhere(isResolvedPathBatch)
		var res *PacketResult
		var got ppRead
		logged := captureLog(func() {
			got = reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true}) })
		})
		// Two attempts for the packets, two for their observations.
		if want := (ppRead{statements: 4, batched: 4}); got != want {
			t.Errorf("expanded page while every batch fails: %+v, want %+v", got, want)
		}
		withoutPaths("expanded page while every batch fails", res.Packets)
		if obs, _ := res.Packets[0]["observations"].([]map[string]interface{}); len(obs) != 3 {
			t.Fatalf("the packets lost their observations: %d, want 3", len(obs))
		}
		wantLine := "[store] a batch of 50 resolved_path lookups failed twice, those packets are served without resolved_path: " +
			errInjectedStatementFailure.Error() + "\n"
		if strings.Count(logged, ppFailedTwice) != 1 || !strings.HasSuffix(logged, wantLine) {
			t.Errorf("log of a request with two failed batches:\n%swant one line ending in:\n%s", logged, wantLine)
		}

		got = reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize}) })
		if want := (ppRead{statements: 2, batched: 2}); got != want {
			t.Errorf("list page while every batch fails: %+v, want %+v", got, want)
		}
		withoutPaths("list page while every batch fails", res.Packets)
		s.lruMu.RLock()
		cached := len(s.apiResolvedPathLRU)
		s.lruMu.RUnlock()
		if cached != 0 {
			t.Errorf("%d paths cached from batches that failed", cached)
		}

		// The database answers again: the next request has every path.
		counter.failWhere(nil)
		logged = captureLog(func() {
			got = reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true}) })
		})
		if want := (ppRead{statements: 3, batched: 3}); got != want {
			t.Errorf("after the failure: %+v, want %+v", got, want)
		}
		checkPacketPage(t, "page after the failure", res.Packets, page, true)
		if strings.Contains(logged, ppFailedTwice) {
			t.Errorf("a working request logged a failure: %s", logged)
		}
	})
}

// Only the batch that failed is left out; the batches after it are read.
func TestOnlyTheResolvedPathBatchThatFailedIsLeftOut(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		// One transmission with 600 observations, each with its own stored
		// path: two batches.
		const tx, hash, firstObs, observations = 9001, "ppmanyobs0009001", 20001, resolvedPathBatchSize + 100
		exec := seedWith(t, seed)
		base := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		exec(`INSERT INTO observers (idx, id, name, last_seen, first_seen) VALUES (1, ?, 'Obs-1', ?, ?)`,
			fmt.Sprintf("%064d", 1), base.Format(time.RFC3339), base.Format(time.RFC3339))
		exec(`INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json, last_seen)
			VALUES (?, '11AABB', ?, ?, 1, 5, 1, '{"type":"GRP_TXT"}', ?)`, tx, hash, base.Format("2006-01-02T15:04:05.000Z"), base.Unix()+60)
		for k := 0; k < observations; k++ {
			exec(`INSERT INTO observations (id, transmission_id, observer_idx, direction, snr, rssi, path_json, timestamp, resolved_path)
				VALUES (?, ?, 1, 'rx', 5.5, -90.0, ?, ?, ?)`,
				firstObs+k, tx, fmt.Sprintf(`["A1B2","%04X"]`, k), base.Unix()+int64(k), fmt.Sprintf(`["many%d"]`, firstObs+k))
		}
		s := loadPacketPageStore(t, db)
		reads, counter := countPathReads(t, s)

		counter.failNext(2, isResolvedPathBatch)
		var obs []map[string]interface{}
		got := reads(func() { obs = s.GetObservationsForHash(hash) })
		// The first batch twice, then the second.
		if want := (ppRead{statements: 3, batched: 3}); got != want {
			t.Errorf("two batches, the first failing twice: %+v, want %+v", got, want)
		}
		if len(obs) != observations {
			t.Fatalf("%d observations, want %d", len(obs), observations)
		}
		for i, o := range obs {
			var want []string
			if i >= resolvedPathBatchSize {
				want = []string{fmt.Sprintf("many%d", o["id"])}
			}
			if got := ppPathOf(o); !reflect.DeepEqual(got, want) {
				t.Fatalf("observation %d (%v) shows %v, want %v", i, o["id"], got, want)
			}
		}

		// The next request reads the 500 that are missing, in one statement.
		got = reads(func() { obs = s.GetObservationsForHash(hash) })
		if want := (ppRead{statements: 1, batched: 1}); got != want {
			t.Errorf("the request after: %+v, want %+v", got, want)
		}
		for i, o := range obs {
			if got, want := ppPathOf(o), []string{fmt.Sprintf("many%d", o["id"])}; !reflect.DeepEqual(got, want) {
				t.Fatalf("the request after: observation %d (%v) shows %v, want %v", i, o["id"], got, want)
			}
		}
	})
}

// A read that breaks off while its rows come in has failed like one that
// never started: what it had read so far is not a batch. The fallback picks
// the longest observation with a stored path among all of a transmission's,
// so half a result could show another path than the full one.
func TestResolvedPathBatchThatBreaksOffIsReadAgain(t *testing.T) {
	isFallback := func(query string) bool { return strings.Contains(query, "transmission_id IN (") }
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		page := ppNewest(ppPageSize, nil)

		// Once: the fallback is read again and the page is complete.
		s := loadPacketPageStore(t, db)
		reads, counter := countPathReads(t, s)
		counter.breakRowsNext(1, 5, isFallback)
		var res *PacketResult
		got := reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize}) })
		// The longest observations, the fallback that broke off, the fallback again.
		if want := (ppRead{statements: 3, batched: 3}); got != want {
			t.Errorf("page whose fallback read broke off once: %+v, want %+v", got, want)
		}
		checkPacketPage(t, "page whose fallback read broke off once", res.Packets, page, false)

		// Twice: the packets that needed the fallback have no path, and the
		// rows that did arrive are not used. The others keep theirs.
		s = loadPacketPageStore(t, db)
		reads, counter = countPathReads(t, s)
		counter.breakRowsNext(2, 5, isFallback)
		logged := captureLog(func() {
			got = reads(func() { res = s.QueryPackets(PacketQuery{Limit: ppPageSize}) })
		})
		if want := (ppRead{statements: 3, batched: 3}); got != want {
			t.Errorf("page whose fallback read broke off twice: %+v, want %+v", got, want)
		}
		for i, p := range res.Packets {
			tx := page[i]
			var want []string
			if tx%4 == ppStored {
				want = ppPathA(tx)
			}
			if p["id"] != tx || !reflect.DeepEqual(ppPathOf(p), want) {
				t.Errorf("transmission %v (kind %d) shows %v, want %v", p["id"], tx%4, ppPathOf(p), want)
			}
		}
		if strings.Count(logged, ppFailedTwice) != 1 {
			t.Errorf("log of the page whose fallback read broke off twice:\n%s", logged)
		}
		s.lruMu.RLock()
		for id := range s.apiResolvedPathLRU {
			if tx := (id + 2) / 3; tx%4 == ppSibling || id != 3*tx-2 {
				t.Errorf("observation %d of transmission %d (kind %d) was cached from a read that broke off", id, tx, tx%4)
			}
		}
		s.lruMu.RUnlock()
	})
}

// While the database fails, every packet page fails there: the line is
// written once a minute, not once per request.
func TestResolvedPathBatchFailureIsLoggedOnceAMinute(t *testing.T) {
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		_, counter := countPathReads(t, s)
		request := func() string {
			return captureLog(func() { s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true}) })
		}

		counter.failWhere(isResolvedPathBatch)
		if logged := request(); strings.Count(logged, ppFailedTwice) != 1 {
			t.Fatalf("the first failing request logged:\n%s", logged)
		}
		for i := 2; i <= 4; i++ {
			if logged := request(); strings.Contains(logged, ppFailedTwice) {
				t.Fatalf("failing request %d within the same minute logged:\n%s", i, logged)
			}
		}
		// A minute later.
		s.resolvedPathReadLogged.Store(time.Now().Add(-resolvedPathReadLogEvery - time.Second).UnixNano())
		if logged := request(); strings.Count(logged, ppFailedTwice) != 1 {
			t.Fatalf("a failing request a minute later logged:\n%s", logged)
		}
		if logged := request(); strings.Contains(logged, ppFailedTwice) {
			t.Fatalf("the request right after that one logged:\n%s", logged)
		}
	})
}

// A Postgres that refuses the server's connections, as during an outage: a
// page takes two attempts per batch and comes back without resolved paths,
// and the log line names neither the password nor the DSN.
func TestPacketPageWhilePostgresRefusesConnections(t *testing.T) {
	seed := pgSchemaSeed(t)
	role, password, dsn := pgTestRole(t, seed, pgReadOnlyGrants...)
	seedPacketPages(t, seedWith(t, seed))
	d, err := OpenPostgresDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := loadPacketPageStore(t, d)
	var batched int
	s.cacheLoadHook = func(kind string) {
		if kind == "resolvedPathBatch" {
			batched++
		}
	}
	page := ppNewest(ppPageSize, nil)
	res := s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true})
	checkPacketPage(t, "before the outage", res.Packets, page, true)

	// The role may not log in any more and its sessions are ended.
	outage := func(on bool) {
		t.Helper()
		login := "LOGIN"
		if on {
			login = "NOLOGIN"
		}
		if _, err := seed.Exec(`ALTER ROLE ` + role + ` ` + login); err != nil {
			t.Fatal(err)
		}
		if !on {
			return
		}
		if _, err := seed.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = ?`, role); err != nil {
			t.Fatal(err)
		}
	}
	outage(true)
	t.Cleanup(func() { seed.Exec(`ALTER ROLE ` + role + ` LOGIN`) })
	clearResolvedPathLRU(s)
	batched = 0
	logged := captureLog(func() {
		res = s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true})
	})
	if batched != 4 {
		t.Errorf("%d batch reads during the outage, want 4: two attempts for the packets, two for the observations", batched)
	}
	if len(res.Packets) != ppPageSize {
		t.Fatalf("%d packets during the outage, want %d", len(res.Packets), ppPageSize)
	}
	for _, p := range res.Packets {
		if _, has := p["resolved_path"]; has {
			t.Errorf("transmission %v has a resolved path during the outage", p["id"])
		}
	}
	if strings.Count(logged, ppFailedTwice) != 1 {
		t.Errorf("log during the outage:\n%s", logged)
	}
	if strings.Contains(logged, password) || strings.Contains(logged, dsn) || strings.Contains(logged, "postgres://") {
		t.Errorf("the log line names the password or the DSN:\n%s", logged)
	}

	// Postgres takes the role back. The pool still holds connections from
	// before the outage: the driver pings one that sat idle for more than a
	// second before it is used, and the pool replaces it. The next request
	// has every path again.
	outage(false)
	time.Sleep(1100 * time.Millisecond)
	batched = 0
	res = s.QueryPackets(PacketQuery{Limit: ppPageSize, ExpandObservations: true})
	checkPacketPage(t, "after the outage", res.Packets, page, true)
	if batched != 3 {
		t.Errorf("%d batch reads after the outage, want 3", batched)
	}
}

// A batch pads its IN list to one of ten lengths. On Postgres every length is
// another statement text, and the driver prepares and keeps one statement per
// text on every pooled connection: with a text per page size, one backend
// held 45 MB of plans for the two batch queries alone.
func TestResolvedPathBatchesUseTenListLengths(t *testing.T) {
	ids := make([]int, resolvedPathBatchSize)
	for i := range ids {
		ids[i] = 1000 + i
	}
	lengths := map[int]bool{}
	for n := 1; n <= resolvedPathBatchSize; n++ {
		args := batchIDArgs(ids[:n])
		if len(args) < n || len(args) >= 2*n && n > 1 || len(args) > resolvedPathBatchSize {
			t.Fatalf("%d ids are padded to %d arguments", n, len(args))
		}
		for i, a := range args {
			if want := ids[min(i, n-1)]; a != any(want) {
				t.Fatalf("%d ids: argument %d is %v, want %d", n, i, a, want)
			}
		}
		lengths[len(args)] = true
	}
	if len(lengths) != 10 {
		t.Errorf("IN lists of %d different lengths, want 10: %v", len(lengths), lengths)
	}

	// Pages of every size from 1 to 120 packets, on both backends: the same
	// paths as ever, from a handful of statement texts.
	eachBackend(t, func(t *testing.T, db *DB, seed *sql.DB) {
		seedPacketPages(t, seedWith(t, seed))
		s := loadPacketPageStore(t, db)
		counter := countStatements(t, s.db)
		for size := 1; size <= ppPackets; size++ {
			res := s.QueryPackets(PacketQuery{Limit: size, ExpandObservations: size%2 == 0})
			checkPacketPage(t, fmt.Sprintf("page of %d", size), res.Packets, ppNewest(size, nil), size%2 == 0)
		}
		texts := counter.takeTexts()
		// By observation id: 1 to 512 ids in ten lengths, of which these
		// pages reach nine. By transmission id: eight lengths up to 128.
		if len(texts) > 17 {
			t.Errorf("%d statement texts for %d page sizes, want at most 17", len(texts), ppPackets)
		}
		for text := range texts {
			if !strings.Contains(text, " IN (") {
				t.Errorf("a page ran a statement that is not a batch: %s", text)
			}
		}
	})
}

// The same pages from SQLite and from Postgres are equal.
func TestPacketPagesSameOnBothBackends(t *testing.T) {
	d := newDualTestDB(t)
	seedPacketPages(t, func(query string, args ...any) { d.exec(t, query, args...) })
	stores := map[*DB]*PacketStore{d.sqlite: loadPacketPageStore(t, d.sqlite), d.pg: loadPacketPageStore(t, d.pg)}

	type pages struct {
		List, Expanded, Node, Health []map[string]interface{}
		Detail                       map[string]interface{}
		Enriched                     []map[string]interface{}
	}
	got := requireSame(t, d, "packet pages", func(db *DB) (pages, error) {
		s := stores[db]
		health, err := s.GetNodeHealth(ppNode)
		if err != nil {
			return pages{}, err
		}
		recent, _ := health["recentPackets"].([]map[string]interface{})
		const hash = "pphash0000000117" // kind ppSibling
		return pages{
			List:     s.QueryPackets(PacketQuery{Limit: ppPageSize}).Packets,
			Expanded: s.QueryPackets(PacketQuery{Limit: ppPageSize, Offset: ppPageSize, ExpandObservations: true}).Packets,
			Node:     s.QueryMultiNodePackets([]string{ppNode}, ppPageSize, 0, "ASC", "", "").Packets,
			Health:   recent,
			Detail:   s.GetPacketByHash(hash),
			Enriched: s.GetObservationsForHash(hash),
		}, nil
	})
	checkPacketPage(t, "list", got.List, ppNewest(ppPageSize, nil), false)
	checkPacketPage(t, "expanded", got.Expanded, ppNewest(2*ppPageSize, nil)[ppPageSize:], true)
	checkPacketPage(t, "health", got.Health, ppNewest(20, nil), false)
	checkPacketPage(t, "detail", []map[string]interface{}{got.Detail}, []int{117}, true)
	if len(got.Node) != ppPageSize || len(got.Enriched) != 3 {
		t.Fatalf("%d node packets and %d enriched observations, want %d and 3", len(got.Node), len(got.Enriched), ppPageSize)
	}
}

// BenchmarkPacketPagePaths times one page of 50 packets, 37 of them without
// a stored path on their longest observation, and reports the statements it
// takes. Run it on Postgres with CORESCOPE_TEST_PG_DSN set.
func BenchmarkPacketPagePaths(b *testing.B) {
	backends := []struct {
		name string
		open func(testing.TB) (*DB, *sql.DB)
	}{{"sqlite", newSQLiteEndStateDB}, {"postgres", newPostgresTestDB}}
	for _, be := range backends {
		for _, expand := range []bool{false, true} {
			name := be.name + "/list"
			if expand {
				name = be.name + "/expanded"
			}
			b.Run(name, func(b *testing.B) {
				db, seed := be.open(b)
				seedPacketPages(b, seedWith(b, seed))
				s := loadPacketPageStore(b, db)
				counter := countStatements(b, s.db)
				q := PacketQuery{Limit: ppPageSize, ExpandObservations: expand}
				s.QueryPackets(q) // the stored paths are cached from here on
				counter.take()
				b.ReportAllocs()
				for b.Loop() {
					s.QueryPackets(q)
				}
				b.ReportMetric(float64(counter.take())/float64(b.N), "statements/op")
			})
		}
	}
}
