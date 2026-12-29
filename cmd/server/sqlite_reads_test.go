package main

import (
	"database/sql"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbschema"
)

// Every pooled connection must have the read pragmas and stay read-only.
func TestOpenDBReadPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	rw, err := sql.Open("sqlite3", dbschema.WriterDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Exec(`CREATE TABLE transmissions (id INTEGER PRIMARY KEY, hash TEXT);
		CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, observer_idx INTEGER, timestamp INTEGER);
		CREATE TABLE observers (id TEXT, inactive INTEGER);
		CREATE TABLE nodes (public_key TEXT, name TEXT, role TEXT, last_seen TEXT)`); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var conns []*sql.Conn
	for i := 0; i < db.conn.Stats().MaxOpenConnections; i++ {
		c, err := db.conn.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		for pragma, want := range map[string]string{"cache_size": "-16384", "mmap_size": "67108864", "temp_store": "2"} {
			var got string
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("connection %d: %s = %q (%v), want %q", i, pragma, got, err, want)
			}
		}
		if _, err := c.ExecContext(t.Context(), `DELETE FROM nodes`); err == nil {
			t.Errorf("connection %d accepted a write", i)
		}
	}
	for _, c := range conns {
		c.Close()
	}
}

// channelPageDB holds n messages in one channel. A report repeated after its
// first observation has raised last_seen above the latest observation.
func channelPageDB(t testing.TB, n int, rng *rand.Rand) *DB {
	t.Helper()
	conn, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "ch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...interface{}) {
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE transmissions (id INTEGER PRIMARY KEY, channel_hash TEXT, payload_type INTEGER, last_seen INTEGER NOT NULL DEFAULT 0)`)
	exec(`CREATE TABLE observations (id INTEGER PRIMARY KEY, transmission_id INTEGER, timestamp INTEGER)`)
	for i := 1; i <= n; i++ {
		latest := 0
		for o := rng.Intn(6); o > 0; o-- { // a message may have none left
			ts := 1000 + i/3 + rng.Intn(20) // many ties
			exec(`INSERT INTO observations (transmission_id, timestamp) VALUES (?, ?)`, i, ts)
			latest = max(latest, ts)
		}
		lastSeen := max(latest, 1000+i/3)
		if rng.Intn(4) == 0 {
			lastSeen += rng.Intn(200)
		}
		exec(`INSERT INTO transmissions VALUES (?, '#c', 5, ?)`, i, lastSeen)
	}
	exec(`CREATE INDEX idx_observations_tx_ts ON observations(transmission_id, timestamp)`)
	exec(`CREATE INDEX ` + dbschema.ChannelLastSeenIndex + ` ON transmissions(channel_hash, last_seen DESC, id DESC) WHERE payload_type = 5`)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return &DB{conn: conn, isV3: true, hasLastSeen: true}
}

// The walk by last_seen must select exactly the page that ordering by the
// latest observation selects, also where the two differ.
func TestNewestChannelTxIDsMatchesFullOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 20; round++ {
		db := channelPageDB(t, 1+rng.Intn(300), rng)
		full := &DB{conn: db.conn, isV3: true} // hasLastSeen=false: ordered in SQL
		for _, page := range [][2]int{{1, 0}, {50, 0}, {50, 50}, {7, 123}, {50, 10000}} {
			for _, filter := range []string{"", " AND t.id % ? = 0"} {
				var args []interface{}
				if filter != "" {
					args = []interface{}{3}
				}
				want, err := full.newestChannelTxIDs("#c", filter, args, page[0], page[1])
				if err != nil {
					t.Fatal(err)
				}
				got, err := db.newestChannelTxIDs("#c", filter, args, page[0], page[1])
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("round %d limit %d offset %d filter %q:\n got %v\nwant %v", round, page[0], page[1], filter, got, want)
				}
			}
		}
	}
}

// Until the ingestor has backfilled last_seen, it says nothing.
func TestNewestChannelTxIDsBeforeBackfill(t *testing.T) {
	db := channelPageDB(t, 60, rand.New(rand.NewSource(2)))
	want, err := db.newestChannelTxIDs("#c", "", nil, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.conn.Exec(`UPDATE transmissions SET last_seen = 0 WHERE id = ?`, want[0]); err != nil {
		t.Fatal(err)
	}
	got, err := db.newestChannelTxIDs("#c", "", nil, 10, 0)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v (%v), want %v", got, err, want)
	}
}

func BenchmarkNewestChannelTxIDs(b *testing.B) {
	db := channelPageDB(b, 20000, rand.New(rand.NewSource(3)))
	for name, d := range map[string]*DB{"ordered-in-sql": {conn: db.conn, isV3: true}, "by-last-seen": db} {
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if ids, err := d.newestChannelTxIDs("#c", "", nil, 100, 0); err != nil || len(ids) != 100 {
					b.Fatal(len(ids), err)
				}
			}
		})
	}
}

func TestRoleCounts(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	now, old := time.Now().UTC().Format(time.RFC3339), "2020-01-01T00:00:00Z"
	for i, n := range []struct{ role, seen interface{} }{
		{"repeater", now}, {"repeater", now}, {"repeater", old}, {"companion", old}, {"room", now}, {"gateway", now}, {nil, now},
	} {
		if _, err := db.conn.Exec(`INSERT INTO nodes (public_key, role, last_seen) VALUES (?, ?, ?)`, fmt.Sprint(i), n.role, n.seen); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := db.GetRoleCounts(), (map[string]int{"repeaters": 2, "rooms": 1, "companions": 0, "sensors": 0}); !reflect.DeepEqual(got, want) {
		t.Errorf("active: %v, want %v", got, want)
	}
	if got, want := db.GetAllRoleCounts(), (map[string]int{"repeaters": 3, "rooms": 1, "companions": 1, "sensors": 0}); !reflect.DeepEqual(got, want) {
		t.Errorf("all: %v, want %v", got, want)
	}
}

// The ingestor may add the columns after the server started.
func TestOptionalObserverColsSeeLateMigration(t *testing.T) {
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	db := &DB{conn: conn}
	exec := func(q string) {
		t.Helper()
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE observers (id TEXT, can_relay INTEGER)`)
	if got, want := db.optionalObserverCols(), (observerOptionalCols{canRelay: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got, want := db.optionalObserverCols().selectClauses(), "COALESCE(can_relay, 1), 0, NULL"; got != want {
		t.Fatalf("clauses %q, want %q", got, want)
	}
	exec(`ALTER TABLE observers ADD COLUMN can_relay_seen INTEGER`)
	exec(`ALTER TABLE observers ADD COLUMN role TEXT`)
	all := observerOptionalCols{true, true, true}
	if got := db.optionalObserverCols(); got != all {
		t.Fatalf("after the migration: %+v", got)
	}
	conn.Close() // a further probe would fail
	if got := db.optionalObserverCols(); got != all {
		t.Fatalf("not remembered: %+v", got)
	}
}

func TestRadioTableExistsRemembersOnlyPresence(t *testing.T) {
	conn, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if radioTableExists(conn, "observer_radios") {
		t.Fatal("found a table that does not exist")
	}
	if _, err := conn.Exec(`CREATE TABLE observer_radios (id INTEGER); CREATE TABLE observation_radios (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if !radioTableExists(conn, "observer_radios") {
		t.Fatal("a table created later is not seen")
	}
	conn.Close() // a further probe would fail
	if !radioTableExists(conn, "observation_radios") {
		t.Error("presence not remembered")
	}
}
