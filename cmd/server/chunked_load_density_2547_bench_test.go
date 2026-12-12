package main

import (
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkMemoryCapWindow_2547 is the perf proof for #2547: the cost of the
// one startup query that sizes the memory-capped window, on 100K transmissions
// with 20 observations each (2M observation rows) and the production
// observation indexes, against the OFFSET query it replaces.
//
//	go test -run '^$' -bench MemoryCapWindow_2547 -benchtime 20x .
func BenchmarkMemoryCapWindow_2547(b *testing.B) {
	const numTx, fanOut, maxMemoryMB = 100000, 20, 512
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	createFanOutDB(b, dbPath, numTx, func(int) int { return fanOut }, true)
	db, err := OpenDB(dbPath)
	if err != nil {
		b.Fatalf("OpenDB: %v", err)
	}
	defer db.conn.Close()
	store := NewPacketStore(db, &PacketStoreConfig{})
	budget := int64(maxMemoryMB) * 1048576
	maxPackets := budget / estimateStoreTxBytesTypical(10)

	b.Run("window", func(b *testing.B) {
		var w capWindow
		for i := 0; i < b.N; i++ {
			if w, err = store.memoryCapWindow(nil, maxPackets, budget); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(w.txs), "tx-admitted")
		b.ReportMetric(float64(w.obs), "obs-admitted")
	})
	b.Run("legacy-offset", func(b *testing.B) {
		q := fmt.Sprintf("SELECT t2.id FROM transmissions t2 ORDER BY t2.id DESC LIMIT 1 OFFSET %d", maxPackets-1)
		for i := 0; i < b.N; i++ {
			var id int64
			if err := db.conn.QueryRow(q).Scan(&id); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(maxPackets), "tx-admitted")
		b.ReportMetric(float64(maxPackets*fanOut), "obs-admitted")
	})
}
