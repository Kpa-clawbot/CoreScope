package dbschema

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// An observers table that predates observers.role (#2733), already keyed on
// idx, gets the column as NULL. Its rows and keys stay as they are, and a
// second run changes nothing.
func TestEnsureObserverRoleColumnOnMigratedTable(t *testing.T) {
	db := writerDB(t, filepath.Join(t.TempDir(), "role.db"))
	ddl := strings.Replace(legacyObserversDDL, "id TEXT PRIMARY KEY,",
		"idx INTEGER PRIMARY KEY AUTOINCREMENT,\n\tid TEXT NOT NULL UNIQUE,", 1)
	ddl = strings.Replace(ddl, ",\n\trole TEXT", "", 1)
	if strings.Contains(ddl, "role") {
		t.Fatalf("fixture still has the role column:\n%s", ddl)
	}
	mustExec(t, db, ddl, idxShapedSeed)
	const old = `SELECT idx, id, name, packet_count, can_relay, can_relay_seen FROM observers ORDER BY idx`
	before := dumpRows(t, db, old)

	for run := 1; run <= 2; run++ {
		if err := ensureObserverRoleColumn(db, func(string, ...any) {}); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if got := dumpRows(t, db, old); !reflect.DeepEqual(got, before) {
			t.Fatalf("run %d changed rows:\nbefore=%v\nafter=%v", run, before, got)
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM observers WHERE role IS NULL`).Scan(&n); err != nil || n != 2 {
			t.Fatalf("run %d: %d rows with a NULL role (%v), want 2", run, n, err)
		}
	}
}
