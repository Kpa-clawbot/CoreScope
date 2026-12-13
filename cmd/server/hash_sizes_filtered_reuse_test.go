package main

import (
	"io"
	"os"
	"path/filepath"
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

	res := store.computeAnalyticsHashSizesWithCapability("SJC", "")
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
	if got := store.unfilteredHashSizes(); got == nil {
		t.Fatal("unfilteredHashSizes = nil without a recomputer, want a computed result")
	}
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
			store.computeAnalyticsHashSizesWithCapability(region, "")
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		rc := newAnalyticsRecomputer("hash-sizes", time.Hour, func() interface{} {
			return store.computeAnalyticsHashSizesWithCapability("", "")
		})
		rc.Start()
		defer rc.Stop()
		store.analyticsRecomputerMu.Lock()
		store.recompHashSizes = rc
		store.analyticsRecomputerMu.Unlock()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			store.computeAnalyticsHashSizesWithCapability(region, "")
		}
	})
}
