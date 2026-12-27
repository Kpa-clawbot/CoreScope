package main

import (
	"testing"
	"time"
)

// observers.role (#2733) reads the same on both backends: the list and the
// detail return the stored role, and null for an observer that never
// reported one. TestObserverRole* pins the API on SQLite.
func TestPgObserverRoleReadsSame(t *testing.T) {
	d := newDualTestDB(t)
	d.exec(t, `INSERT INTO observers (idx, id, name, iata, last_seen, first_seen, role) VALUES
		(1, 'obs-comp', 'Companion', 'SFO', ?, ?, 'companion'),
		(2, 'obs-none', 'Old firmware', 'SFO', ?, ?, NULL)`,
		pgsISO(0), pgsISO(-time.Hour), pgsISO(-time.Minute), pgsISO(-time.Hour))

	type row struct {
		ID   string
		Role *string
	}
	list := requireSame(t, d, "GetObservers", func(db *DB) ([]row, error) {
		obs, err := db.GetObservers()
		var out []row
		for _, o := range obs {
			out = append(out, row{o.ID, o.Role})
		}
		return out, err
	})
	if len(list) != 2 || list[0].ID != "obs-comp" || list[0].Role == nil || *list[0].Role != "companion" || list[1].Role != nil {
		t.Fatalf("GetObservers roles = %+v, want obs-comp companion then obs-none null", list)
	}
	for _, id := range []string{"obs-comp", "obs-none"} {
		requireSame(t, d, "GetObserverByID "+id, func(db *DB) (row, error) {
			o, err := db.GetObserverByID(id)
			if err != nil {
				return row{}, err
			}
			return row{o.ID, o.Role}, nil
		})
	}
}
