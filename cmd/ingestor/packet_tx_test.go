package main

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbschema"
)

func packetForTest(i int, observer string) *PacketData {
	return &PacketData{
		RawHex:      fmt.Sprintf("1502AABB%08X", i),
		Hash:        fmt.Sprintf("packet-tx-%d", i),
		Timestamp:   time.Unix(1_790_000_000+int64(i), 0).UTC().Format(time.RFC3339),
		ObserverID:  observer,
		RouteType:   1,
		PayloadType: 5,
		PathJSON:    `["AA","BB"]`,
		DecodedJSON: `{"type":"GRP_TXT"}`,
	}
}

// walCommits counts the commits in a WAL file: a frame that ends a transaction
// carries the database size, every other frame 0. The WAL must not have been
// restarted since the first call, or frames of the previous run count too.
func walCommits(t *testing.T, dbPath string) int {
	t.Helper()
	wal, err := os.ReadFile(dbPath + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if len(wal) < 32 {
		return 0
	}
	pageSize := int(binary.BigEndian.Uint32(wal[8:]))
	salt := string(wal[16:24])
	n := 0
	for off := 32; off+24+pageSize <= len(wal); off += 24 + pageSize {
		if string(wal[off+8:off+16]) == salt && binary.BigEndian.Uint32(wal[off+4:]) != 0 {
			n++
		}
	}
	return n
}

// Under synchronous=FULL every commit is an fsync, so the number of commits per
// packet is what limits the ingest rate on a slow disk.
func TestInsertTransmissionCommitsOnce(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertObserver("obs1", "Obs", "SYD", nil); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"new", "duplicate"} {
		before := walCommits(t, s.path)
		data := packetForTest(1, "obs1")
		if i == 1 { // the same packet over another path, later
			data.PathJSON, data.RawHex = `["CC"]`, "1501CC00000001"
			data.Timestamp = time.Unix(1_790_000_100, 0).UTC().Format(time.RFC3339)
		}
		isNew, err := s.InsertTransmission(data)
		if err != nil || isNew != (i == 0) {
			t.Fatalf("%s: isNew=%v err=%v", name, isNew, err)
		}
		if got := walCommits(t, s.path) - before; got != 1 {
			t.Errorf("%s packet: %d commits, want 1", name, got)
		}
	}
	var lastSeen, obs int64
	if err := s.db.QueryRow(`SELECT last_seen, (SELECT COUNT(*) FROM observations) FROM transmissions`).Scan(&lastSeen, &obs); err != nil {
		t.Fatal(err)
	}
	if lastSeen != 1_790_000_100 || obs != 2 {
		t.Errorf("last_seen=%d observations=%d, want 1790000100 and 2", lastSeen, obs)
	}
}

// The errors InsertTransmission calls non-fatal must stay so inside one
// transaction: the statement is undone, the rest of the packet is stored.
func TestInsertTransmissionKeepsPacketOnNonFatalError(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertObserver("obs1", "Obs", "SYD", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER no_obs BEFORE INSERT ON observations BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if isNew, err := s.InsertTransmission(packetForTest(1, "obs1")); err != nil || !isNew {
		t.Fatalf("isNew=%v err=%v, want the transmission stored", isNew, err)
	}
	var tx, seen int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM transmissions), (SELECT COUNT(*) FROM observers WHERE last_packet_at IS NOT NULL)`).Scan(&tx, &seen); err != nil {
		t.Fatal(err)
	}
	if tx != 1 || seen != 1 {
		t.Errorf("transmissions=%d observers with last_packet_at=%d, want 1 and 1", tx, seen)
	}
}

// A packet must wait out another process's write, as each statement did on its
// own: a deferred transaction that reads first fails at once instead.
func TestInsertTransmissionWaitsForOtherWriter(t *testing.T) {
	s := newTestStore(t)
	other, err := sql.Open("sqlite3", dbschema.WriterDSN(s.path))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	lock, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(`INSERT INTO nodes (public_key) VALUES ('other')`); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		lock.Commit()
	}()
	if isNew, err := s.InsertTransmission(packetForTest(1, "")); err != nil || !isNew {
		t.Fatalf("isNew=%v err=%v, want the packet stored once the lock is free", isNew, err)
	}
}

// Background scans must neither write nor need the writer connection.
func TestReaderDBIsSeparateAndReadOnly(t *testing.T) {
	s := newTestStore(t)
	if s.readerDB() == s.db {
		t.Fatal("file database without a separate read connection")
	}
	if _, err := s.readerDB().Exec(`DELETE FROM nodes`); err == nil {
		t.Error("the read connection accepted a write")
	}
	done := make(chan error, 1)
	if err := s.WriterTx("test", func(tx *sql.Tx) error {
		go func() {
			_, err := buildPrefixIndex(s.readerDB())
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			return fmt.Errorf("the scan waited for the writer")
		}
	}); err != nil {
		t.Fatal(err)
	}

	mem := &Store{db: s.db, readDB: openReader("file::memory:?cache=shared")}
	if mem.readerDB() != s.db {
		t.Error("an in-memory database must be read through its own connection")
	}
}

// The hourly checkpoint runs on the only write connection, so it must not wait
// for a reader (TRUNCATE did, for the whole 5 s busy timeout).
func TestCheckpointDoesNotWaitForReader(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.InsertTransmission(packetForTest(1, "")); err != nil {
		t.Fatal(err)
	}
	rows, err := s.readerDB().Query(`SELECT id FROM transmissions UNION ALL SELECT 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	rows.Next() // holds a snapshot
	if _, err := s.InsertTransmission(packetForTest(2, "")); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.Checkpoint()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Checkpoint took %s with a reader open", took)
	}
}

func TestCloseEmptiesWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "close.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertTransmission(packetForTest(1, "")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		t.Errorf("WAL still holds %d bytes after Close", fi.Size())
	}
}

// Every index the ingestor used to create next to one that covers it is gone,
// also after a second start, and the lookups they served still use an index.
func TestNoRedundantIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idx.db")
	for boot := 1; boot <= 2; boot++ {
		s, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		s.WaitForAsyncMigrations()
		for _, name := range []string{"idx_transmissions_hash", "idx_observations_transmission_id", "idx_observations_observer_idx"} {
			var n int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil || n != 0 {
				t.Errorf("boot %d: %s present=%d err=%v", boot, name, n, err)
			}
		}
		for query, index := range map[string]string{
			`SELECT id FROM transmissions WHERE hash = 'x'`:                                                                       "sqlite_autoindex_transmissions_1",
			`SELECT id FROM observations WHERE observer_idx = 1`:                                                                  dbschema.ObserverTimestampIndex,
			`SELECT id FROM observations WHERE transmission_id = 1`:                                                               "(transmission_id=?)",
			`SELECT id FROM transmissions WHERE channel_hash = 'x' AND payload_type = 5 ORDER BY last_seen DESC, id DESC LIMIT 1`: dbschema.ChannelLastSeenIndex,
		} {
			if plan := queryPlan(t, s.db, query); !strings.Contains(plan, index) || strings.Contains(plan, "TEMP B-TREE") {
				t.Errorf("boot %d: %s\nplan: %s\nwant %s", boot, query, plan, index)
			}
		}
		s.Close()
	}
}

func queryPlan(t *testing.T, db *sql.DB, query string) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN " + query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "; ")
	}
	return plan.String()
}

// BenchmarkInsertTransmission stores packets each heard by 8 observers, on a
// file database with the production DSN (WAL, synchronous=FULL). ns/op is per
// observation.
func BenchmarkInsertTransmission(b *testing.B) { benchmarkInsert(b, false) }

// BenchmarkInsertTransmissionCompact is the same with db.compactStorage.
func BenchmarkInsertTransmissionCompact(b *testing.B) { benchmarkInsert(b, true) }

func benchmarkInsert(b *testing.B, compact bool) {
	s := newTestStore(b)
	s.compactStorage = compact
	const observers = 8
	for o := 0; o < observers; o++ {
		if err := s.UpsertObserver(fmt.Sprintf("obs%d", o), "Obs", "SYD", nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.InsertTransmission(packetForTest(i/observers, fmt.Sprintf("obs%d", i%observers))); err != nil {
			b.Fatal(err)
		}
	}
}
