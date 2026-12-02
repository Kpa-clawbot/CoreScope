package main

// Regression for #2501: with packetStore.maxMemoryMB set, the chunked
// startup load walks transmissions id-ASC and stops at the cap. Without a
// lower bound it kept the OLDEST rows that fit, leaving a gap between the
// cap edge and the id the poller resumes from. It must keep the NEWEST.

import (
	"path/filepath"
	"testing"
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
