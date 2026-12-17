package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A region or area request needs the unfiltered adopters for its capability
// pass. With the steady-state recomputer running it reads them from the
// recomputer's snapshot instead of scanning every transmission again. The
// snapshot here names an adopter the store has never seen, so it can only
// reach the capability list through the snapshot.
func TestHashSizesFilteredReadsRecomputerSnapshot(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	store.Load()

	ghost := "ff00000000000000000000000000000000000000000000000000000000000001"
	rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() interface{} {
		return map[string]interface{}{
			"multiByteNodes": []map[string]interface{}{{"pubkey": ghost, "hashSize": 3}},
		}
	})
	rc.Start()
	defer rc.Stop()
	store.analyticsRecomputerMu.Lock()
	store.recompHashSizes = rc
	store.analyticsRecomputerMu.Unlock()

	res := store.computeAnalyticsHashSizesWithCapability("SJC", "", TimeWindow{})
	caps, _ := res["multiByteCapability"].([]MultiByteCapEntry)
	for _, c := range caps {
		if c.PublicKey == ghost {
			if c.MaxHashSize != 3 || c.Status != "confirmed" {
				t.Fatalf("snapshot adopter = %+v, want confirmed with hash size 3", c)
			}
			return
		}
	}
	t.Fatalf("snapshot adopter missing from the filtered capability list (%d entries): the filtered request scanned again instead of reading the snapshot", len(caps))
}

// Without a recomputer (tests, or before Start) the filtered request still
// gets the unfiltered adopters, by computing them.
func TestHashSizesFilteredWithoutRecomputerComputes(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	store.Load()
	got, fresh := store.unfilteredHashSizes()
	if !fresh {
		t.Fatal("unfilteredHashSizes reported a snapshot without a recomputer")
	}
	if _, ok := got["multiByteNodes"].([]map[string]interface{}); !ok {
		t.Fatalf("multiByteNodes = %T, want []map[string]interface{}", got["multiByteNodes"])
	}
}

// A filtered request that read the snapshot leaves the shared index alone:
// the recomputer may have published a newer one in between.
func TestHashSizesFilteredFromSnapshotKeepsSharedIndex(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	store.Load()

	rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() interface{} {
		return map[string]interface{}{"multiByteNodes": []map[string]interface{}{}}
	})
	rc.Start()
	defer rc.Stop()
	store.analyticsRecomputerMu.Lock()
	store.recompHashSizes = rc
	store.analyticsRecomputerMu.Unlock()

	marker := map[string]MultiByteCapEntry{"marker": {PublicKey: "marker"}}
	store.cacheMu.Lock()
	store.mbCapIndex = marker
	store.cacheMu.Unlock()

	store.computeAnalyticsHashSizesWithCapability("SJC", "", TimeWindow{})

	store.cacheMu.Lock()
	_, kept := store.mbCapIndex["marker"]
	store.cacheMu.Unlock()
	if !kept {
		t.Fatal("a filtered request from the snapshot replaced the shared capability index")
	}
}

// The snapshot map is shared with readers of the unfiltered endpoint, so a
// filtered request may only read it. Run with -race (the CI server shards do).
func TestHashSizesFilteredSnapshotIsOnlyRead(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	store := NewPacketStore(db, nil)
	store.Load()
	rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() interface{} {
		return store.computeAnalyticsHashSizesWithCapability("", "", TimeWindow{})
	})
	rc.Start()
	defer rc.Stop()
	store.analyticsRecomputerMu.Lock()
	store.recompHashSizes = rc
	store.analyticsRecomputerMu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			store.computeAnalyticsHashSizesWithCapability("SJC", "", TimeWindow{})
		}()
		go func() {
			defer wg.Done()
			if _, err := json.Marshal(store.GetAnalyticsHashSizes("", "")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// BenchmarkHashSizesFiltered measures one region-filtered hash-size compute,
// with and without the recomputer snapshot, on a migrated analyzer database
// named by CORESCOPE_BENCH_DB (for example the E2E fixture after
// corescope-migrate). Run: go test -run '^$' -bench HashSizesFiltered .
func BenchmarkHashSizesFiltered(b *testing.B) {
	src := os.Getenv("CORESCOPE_BENCH_DB")
	if src == "" {
		b.Skip("CORESCOPE_BENCH_DB not set")
	}
	dst := filepath.Join(b.TempDir(), "bench.db")
	in, err := os.Open(src)
	if err != nil {
		b.Fatal(err)
	}
	out, err := os.Create(dst)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		b.Fatal(err)
	}
	in.Close()
	out.Close()
	db, err := OpenDB(dst)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	store := NewPacketStore(db, nil)
	store.graph.Store(loadNeighborEdgesFromDB(db.conn))
	if err := store.Load(); err != nil {
		b.Fatal(err)
	}
	var region string
	if obs, err := db.GetObservers(); err == nil {
		for _, o := range obs {
			if o.IATA != nil && *o.IATA != "" {
				region = *o.IATA
				break
			}
		}
	}
	if region == "" {
		b.Skip("fixture has no observer region")
	}

	b.Run("scan-again", func(b *testing.B) {
		store.analyticsRecomputerMu.Lock()
		store.recompHashSizes = nil
		store.analyticsRecomputerMu.Unlock()
		for i := 0; i < b.N; i++ {
			store.computeAnalyticsHashSizesWithCapability(region, "", TimeWindow{})
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() interface{} {
			return store.computeAnalyticsHashSizesWithCapability("", "", TimeWindow{})
		})
		rc.Start()
		defer rc.Stop()
		store.analyticsRecomputerMu.Lock()
		store.recompHashSizes = rc
		store.analyticsRecomputerMu.Unlock()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			store.computeAnalyticsHashSizesWithCapability(region, "", TimeWindow{})
		}
	})
}
