package dbschema

import (
	"context"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
)

func TestObservationDirectionIndexUpgrade(t *testing.T) {
	db := observationsDB(t)
	if _, err := db.Exec(`CREATE UNIQUE INDEX idx_observations_dedup ON observations(transmission_id,observer_idx,COALESCE(path_json,''));
		INSERT INTO observations(id,transmission_id,observer_idx,path_json,direction,raw_hex,timestamp)
		VALUES (7,1,2,'[]','tx','old',123)`); err != nil {
		t.Fatal(err)
	}
	// Deny the new index after the old index was dropped. The next start
	// must see the committed old key and original row, and retry the swap.
	blockCreate := func(block bool) {
		t.Helper()
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.Raw(func(driver any) error {
			driver.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, _, _, _ string) int {
				if block && op == sqlite3.SQLITE_CREATE_INDEX {
					return sqlite3.SQLITE_DENY
				}
				return sqlite3.SQLITE_OK
			})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	const insert = `INSERT INTO observations(transmission_id,observer_idx,path_json,direction) VALUES(1,2,'[]',?)`
	blockCreate(true)
	if err := ensureObservationsDedupIndex(db, t.Logf); err == nil {
		t.Fatal("upgrade succeeded with CREATE INDEX denied")
	}
	blockCreate(false)
	if _, err := db.Exec(insert, "rx"); !isConstraintViolation(err) {
		t.Fatalf("rollback lost original unique index: %v", err)
	}
	if err := ensureObservationsDedupIndex(db, t.Logf); err != nil {
		t.Fatal(err)
	}
	var before, after int
	if err := db.QueryRow("PRAGMA schema_version").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := ensureObservationsDedupIndex(db, t.Logf); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("PRAGMA schema_version").Scan(&after); err != nil || before != after {
		t.Fatalf("repeated startup changed the schema: %d -> %d, %v", before, after, err)
	}
	if _, err := db.Exec(insert, "rx"); err != nil {
		t.Fatalf("upgraded index rejected opposite direction: %v", err)
	}
	for _, replay := range []any{"rx", nil, "", "tx"} {
		if _, err := db.Exec(insert, replay); !isConstraintViolation(err) {
			t.Errorf("unexpected same-direction replay result for %v: %v", replay, err)
		}
	}
	var originals int
	if err := db.QueryRow(`SELECT count(*) FROM observations WHERE id=7 AND direction='tx' AND raw_hex='old' AND timestamp=123`).Scan(&originals); err != nil || originals != 1 {
		t.Fatalf("old observation changed: count=%d error=%v", originals, err)
	}
}

func TestObservationDirectionRepairKeepsBothDirections(t *testing.T) {
	db := observationsDB(t)
	if _, err := db.Exec(`INSERT INTO observations(id,transmission_id,observer_idx,path_json,direction,raw_hex,snr) VALUES
		(1,5,3,'[]','tx','tx-frame',NULL),(2,5,3,'[]','rx','early-rx',NULL),
		(3,5,3,'[]',NULL,'late-rx',-7),(4,5,NULL,'[]','tx','anonymous',NULL),(5,5,NULL,'[]','tx','anonymous',NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := ensureObservationsDedupIndex(db, t.Logf); err != nil {
		t.Fatal(err)
	}
	var present, correct int
	if err := db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(
		(id=1 AND raw_hex='tx-frame' AND snr IS NULL) OR
		(id=2 AND raw_hex='late-rx' AND snr=-7 AND direction='rx') OR
		(id IN (4,5) AND observer_idx IS NULL AND raw_hex='anonymous')),0) FROM observations`).Scan(&present, &correct); err != nil {
		t.Fatal(err)
	}
	if present != 4 || correct != 4 {
		t.Errorf("repair kept %d rows, %d with the expected evidence; want IDs 1,2,4,5", present, correct)
	}
}
