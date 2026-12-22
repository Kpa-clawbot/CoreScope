package main

import (
	"database/sql"
	"testing"
)

// observers.role (#2733) on both backends: Postgres adds the column in
// pgschema migration 0007, and every observer write (UPDATE, the ON CONFLICT
// insert, the retained-status UPDATE) binds it through COALESCE, so a status
// without a usable role keeps the stored one.
func TestObserverRoleSequenceOnBothBackends(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		step := func(payload string, retained bool, want sql.NullString) {
			t.Helper()
			sendStatus(s, "obs-role", payload, retained)
			if got := observerRole(t, s, "obs-role"); got != want {
				t.Fatalf("after %s (retained=%v): role = %v, want %v", payload, retained, got, want)
			}
		}
		companion := sql.NullString{String: "companion", Valid: true}
		repeater := sql.NullString{String: "repeater", Valid: true}

		step(`{"origin":"obs-role","model":"L1"}`, false, sql.NullString{})
		step(`{"origin":"obs-role","role":"Companion "}`, false, companion)
		step(`{"origin":"obs-role","model":"L1"}`, false, companion)
		step(`{"origin":"obs-role","role":" \t "}`, false, companion)
		step(`{"origin":"obs-role","model":"L2"}`, true, companion)
		step(`{"origin":"obs-role","role":"repeater"}`, true, repeater)
		step(`{"origin":"obs-role","role":"companion"}`, false, companion)
	})
}
