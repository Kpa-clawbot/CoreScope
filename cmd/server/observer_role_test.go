package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// The list and the detail endpoint carry the role an observer reported in its
// /status, and null when it never reported one (#2733).
func TestObserverRole(t *testing.T) {
	srv, router := setupTestServer(t)
	conn := srv.store.db.conn
	now := time.Now().UTC().Format(time.RFC3339)
	for _, id := range []string{"role-companion", "role-none"} {
		if _, err := conn.Exec(`INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count)
			VALUES (?, ?, 'SJC', ?, '2026-01-01T00:00:00Z', 1)`, id, id, now); err != nil {
			t.Fatal(err)
		}
	}

	get := func(path string, into any) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s = %d: %s", path, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, want any) {
		t.Helper()
		rows, err := srv.db.GetObservers()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, o := range rows {
			if o.ID == id {
				found = true
				if (o.Role == nil) != (want == nil) || (o.Role != nil && *o.Role != want) {
					t.Errorf("GetObservers role of %s = %v, want %v", id, o.Role, want)
				}
			}
		}
		if !found {
			t.Fatalf("%s missing from GetObservers", id)
		}
		var detail map[string]any
		get("/api/observers/"+id, &detail)
		if got, ok := detail["role"]; !ok || got != want {
			t.Errorf("detail role of %s = %v (present=%v), want %v", id, got, ok, want)
		}
	}

	// A database the ingestor has not migrated yet.
	check("role-companion", nil)

	if _, err := conn.Exec(`ALTER TABLE observers ADD COLUMN role TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE observers SET role = 'companion' WHERE id = 'role-companion'`); err != nil {
		t.Fatal(err)
	}
	check("role-companion", "companion")
	check("role-none", nil)

	var list struct {
		Observers []map[string]any `json:"observers"`
	}
	get("/api/observers", &list)
	seen := map[string]any{}
	for _, o := range list.Observers {
		if role, ok := o["role"]; ok {
			seen[o["id"].(string)] = role
		}
	}
	if role, ok := seen["role-companion"]; !ok || role != "companion" {
		t.Errorf("list role = %v (present=%v), want companion", role, ok)
	}
	if role, ok := seen["role-none"]; !ok || role != nil {
		t.Errorf("list role = %v (present=%v), want null", role, ok)
	}
}
