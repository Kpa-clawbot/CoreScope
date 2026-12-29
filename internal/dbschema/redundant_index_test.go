package dbschema

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func hasIndex(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	ok, err := indexExists(db, name)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// Indexes from an older version go once another index covers them, and not
// before: idx_observations_observer_idx stays until the composite exists.
func TestApplyDropsCoveredIndexes(t *testing.T) {
	db := minimalDB(t)
	defer db.Close()
	for _, stmt := range []string{
		`CREATE INDEX idx_transmissions_hash ON transmissions(hash)`,
		`CREATE INDEX idx_observations_transmission_id ON observations(transmission_id)`,
		`CREATE INDEX idx_observations_observer_idx ON observations(observer_idx)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := Apply(db, t.Logf); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"idx_transmissions_hash":           false,
		"idx_observations_transmission_id": false,
		"idx_observations_tx_ts":           true,
		"idx_observations_observer_idx":    true,
	} {
		if got := hasIndex(t, db, name); got != want {
			t.Errorf("without the composite: %s present = %v, want %v", name, got, want)
		}
	}

	if _, err := db.Exec(`CREATE INDEX ` + ObserverTimestampIndex + ` ON observations(observer_idx, timestamp)`); err != nil {
		t.Fatal(err)
	}
	if err := Apply(db, t.Logf); err != nil {
		t.Fatal(err)
	}
	if hasIndex(t, db, "idx_observations_observer_idx") {
		t.Error("idx_observations_observer_idx kept next to the composite that covers it")
	}
}

// The ingestor looks up every packet by hash, so a table without a UNIQUE
// constraint on that column must keep, or get, the named index.
func TestHashIndexKeptWithoutUniqueConstraint(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, ddl := range []string{
		`CREATE TABLE transmissions (id INTEGER PRIMARY KEY, hash TEXT NOT NULL, payload_type INTEGER)`,
		`CREATE UNIQUE INDEX partial_hash ON transmissions(hash) WHERE payload_type = 5`,
		`CREATE UNIQUE INDEX wide ON transmissions(hash, payload_type)`,
		`CREATE UNIQUE INDEX expression_first ON transmissions(lower(hash), hash)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		if err := ensureHashIndex(db); err != nil {
			t.Fatal(err)
		}
		if !hasIndex(t, db, "idx_transmissions_hash") {
			t.Fatalf("no usable index on hash after %s", ddl)
		}
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX full_hash ON transmissions(hash)`); err != nil {
		t.Fatal(err)
	}
	if err := ensureHashIndex(db); err != nil {
		t.Fatal(err)
	}
	if hasIndex(t, db, "idx_transmissions_hash") {
		t.Error("idx_transmissions_hash kept next to a unique index on hash")
	}
}

func TestHashIndexKeepsNamedUniqueness(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE transmissions (hash TEXT NOT NULL)`,
		`CREATE UNIQUE INDEX idx_transmissions_hash ON transmissions(hash)`,
		`INSERT INTO transmissions VALUES ('same')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := ensureHashIndex(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO transmissions VALUES ('same')`); err == nil {
			t.Fatal("lost the unique hash constraint")
		}
	}
}
