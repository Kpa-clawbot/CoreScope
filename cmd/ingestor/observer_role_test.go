package main

import (
	"database/sql"
	"strings"
	"testing"
)

// Observer firmware names the firmware hosting the observer in the /status
// field `role` (repeater, room_server or companion); older firmware omits it
// (#2733).

func observerRole(t *testing.T, s *Store, id string) sql.NullString {
	t.Helper()
	var role sql.NullString
	if err := s.db.QueryRow(`SELECT role FROM observers WHERE id = ?`, id).Scan(&role); err != nil {
		t.Fatal(err)
	}
	return role
}

func sendStatus(s *Store, id, payload string, retained bool) {
	handleMessage(s, "test", MQTTSource{Name: "test"},
		&mockMessage{topic: "meshcore/LAX/" + id + "/status", payload: []byte(payload), retained: retained},
		nil, nil, &Config{})
}

func TestStatusRoleIsStored(t *testing.T) {
	for _, role := range []string{"repeater", "room_server", "companion"} {
		t.Run(role, func(t *testing.T) {
			s := newTestStore(t)
			sendStatus(s, "obs-role", `{"origin":"obs-role","role":"`+role+`"}`, false)
			if got := observerRole(t, s, "obs-role"); got.String != role {
				t.Errorf("role = %v, want %q", got, role)
			}
		})
	}
}

func TestStatusRoleFollowsLastReport(t *testing.T) {
	s := newTestStore(t)
	step := func(payload string, want sql.NullString) {
		t.Helper()
		sendStatus(s, "obs-role", payload, false)
		if got := observerRole(t, s, "obs-role"); got != want {
			t.Fatalf("after %s: role = %v, want %v", payload, got, want)
		}
	}
	companion := sql.NullString{String: "companion", Valid: true}

	step(`{"origin":"obs-role","model":"L1"}`, sql.NullString{})
	step(`{"origin":"obs-role","role":"companion"}`, companion)
	step(`{"origin":"obs-role","model":"L1"}`, companion)
	step(`{"origin":"obs-role","role":""}`, companion)
	step(`{"origin":"obs-role","role":7}`, companion)
	step(`{"origin":"obs-role","role":"\u0001\u0002"}`, companion)
	step(`{"origin":"obs-role","role":" \t "}`, companion)
	step(`{"origin":"obs-role","role":"repeater"}`, sql.NullString{String: "repeater", Valid: true})
}

// The firmware sends lower case; anything else is folded to it so a role
// matches its label and sorts with its peers.
func TestStatusRoleIsNormalised(t *testing.T) {
	s := newTestStore(t)
	sendStatus(s, "obs-role", `{"origin":"obs-role","role":" Room_Server\t"}`, false)
	if got := observerRole(t, s, "obs-role"); got.String != "room_server" {
		t.Errorf("role = %q, want room_server", got.String)
	}
}

func TestRetainedStatusUpdatesRoleOnly(t *testing.T) {
	s := newTestStore(t)
	before := seedObserver(t, s, "obs-role", 60)

	sendStatus(s, "obs-role", `{"origin":"obs-role","role":"companion"}`, true)
	if got := observerRole(t, s, "obs-role"); got.String != "companion" {
		t.Errorf("role = %v, want companion", got)
	}
	if got := observerLastSeen(t, s, "obs-role"); got != before {
		t.Errorf("last_seen = %s, want %s", got, before)
	}

	sendStatus(s, "obs-role", `{"origin":"obs-role","model":"L1"}`, true)
	if got := observerRole(t, s, "obs-role"); got.String != "companion" {
		t.Errorf("role after a retained status without one = %v, want companion", got)
	}

	sendStatus(s, "obs-unknown", `{"origin":"obs-unknown","role":"companion"}`, true)
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM observers WHERE id = 'obs-unknown'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("retained status created %d observer rows, want 0", n)
	}
}

// Relay capability comes from `repeat` alone: a companion that sent no
// `repeat` stays unknown, and a role never overrides an explicit value.
func TestStatusRoleLeavesRelayCapabilityAlone(t *testing.T) {
	s := newTestStore(t)
	check := func(payload string, wantRelay, wantSeen int) {
		t.Helper()
		sendStatus(s, "obs-role", payload, false)
		var relay, seen int
		if err := s.db.QueryRow(`SELECT can_relay, can_relay_seen FROM observers WHERE id = 'obs-role'`).Scan(&relay, &seen); err != nil {
			t.Fatal(err)
		}
		if relay != wantRelay || seen != wantSeen {
			t.Errorf("after %s: can_relay=%d seen=%d, want %d and %d", payload, relay, seen, wantRelay, wantSeen)
		}
	}
	check(`{"origin":"obs-role","role":"companion"}`, 1, 0)
	check(`{"origin":"obs-role","repeat":"off"}`, 0, 1)
	check(`{"origin":"obs-role","role":"repeater"}`, 0, 1)
}

func TestStatusRoleIsClamped(t *testing.T) {
	s := newTestStore(t)
	sendStatus(s, "obs-role", `{"origin":"obs-role","role":"`+strings.Repeat("x", maxObserverTextLen+50)+`"}`, false)
	if got := observerRole(t, s, "obs-role"); len(got.String) == 0 || len(got.String) > maxObserverTextLen {
		t.Errorf("role length = %d, want 1..%d", len(got.String), maxObserverTextLen)
	}
}
