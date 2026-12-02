package main

// Regression for #2501: with packetStore.maxMemoryMB set, the chunked
// startup load walks transmissions id-ASC and stops at the cap. Without a
// lower bound it kept the OLDEST rows that fit, leaving a gap between the
// cap edge and the id the poller resumes from. It must keep the NEWEST.

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadChunked_MemoryCapKeepsNewestTransmissions_2501(t *testing.T) {
	const numTx = 2500
	dbPath := filepath.Join(t.TempDir(), "cap.db")
	createTestDBReverseTime(t, dbPath, numTx)
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	store := NewPacketStore(db, &PacketStoreConfig{})
	defer store.db.conn.Close()
	// 1 MB keeps maxPackets at its 1000..~1048 floor, well under numTx.
	store.maxMemoryMB = 1

	// Chunk size that does not divide the cap, so the stop is mid-walk.
	if err := store.LoadChunked(300); err != nil {
		t.Fatalf("LoadChunked: %v", err)
	}

	n := len(store.packets)
	if n < 1000 || n >= numTx {
		t.Fatalf("loaded %d transmissions, want the memory cap (1000..%d) to apply", n, numTx-1)
	}
	minID, maxID := int(^uint(0)>>1), 0
	for _, tx := range store.packets {
		if tx.ID < minID {
			minID = tx.ID
		}
		if tx.ID > maxID {
			maxID = tx.ID
		}
	}
	if maxID != numTx {
		t.Errorf("newest loaded id = %d, want %d (the poller resumes from the newest id; older ids loaded instead leave a gap)", maxID, numTx)
	}
	if want := numTx - n + 1; minID != want {
		t.Errorf("oldest loaded id = %d, want %d (newest %d contiguous ids)", minID, want, n)
	}
	if minID == 1 {
		t.Errorf("id 1 loaded: the cap kept the oldest rows")
	}
}

// With the cap biting and the newest rows kept, the store is complete from
// the newest excluded row onward, not just since the restart: coverageStart
// feeds the analytics window clamp (/api/analytics/rf?window=24h reported
// 0.4 hours, the time since restart).
func TestLoadChunked_MemoryCapCoverageReachesBackToLoadedData_2501(t *testing.T) {
	const numTx = 2500
	dbPath := filepath.Join(t.TempDir(), "cov.db")
	createTestDBReverseTime(t, dbPath, numTx)
	// Make ids and first_seen correlated: id N is (numTx-N) minutes old.
	raw, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for id := 1; id <= numTx; id++ {
		ts := now.Add(-time.Duration(numTx-id) * time.Minute).Format(time.RFC3339)
		if _, err := raw.Exec("UPDATE transmissions SET first_seen = ? WHERE id = ?", ts, id); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	store := NewPacketStore(db, &PacketStoreConfig{})
	defer store.db.conn.Close()
	store.maxMemoryMB = 1
	if err := store.LoadChunked(300); err != nil {
		t.Fatalf("LoadChunked: %v", err)
	}

	n := len(store.packets)
	if n < 1000 || n >= numTx {
		t.Fatalf("loaded %d transmissions, want the memory cap to apply", n)
	}
	excludedID := numTx - n // newest id left out
	wantEdge := now.Add(-time.Duration(numTx-excludedID) * time.Minute).Format(time.RFC3339)
	if store.loadCapEdge != wantEdge {
		t.Errorf("loadCapEdge = %q, want %q (first_seen of the newest excluded row)", store.loadCapEdge, wantEdge)
	}
	store.mu.RLock()
	start, _ := store.coverageStart(time.Now().UTC())
	store.mu.RUnlock()
	if limit := time.Now().UTC().Add(-time.Duration(n-10) * time.Minute); start.After(limit) {
		t.Errorf("coverageStart = %s, want it to reach back over the loaded data (<= %s), not just since the restart", start.Format(time.RFC3339), limit.Format(time.RFC3339))
	}
}
