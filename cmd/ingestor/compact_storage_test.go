package main

import (
	"database/sql"
	"testing"

	"github.com/meshcore-analyzer/packetpath"
)

type storedObs struct{ raw, resolved sql.NullString }

func storedObservations(t *testing.T, s *Store) []storedObs {
	t.Helper()
	rows, err := s.db.Query(`SELECT raw_hex, resolved_path FROM observations ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []storedObs
	for rows.Next() {
		var o storedObs
		if err := rows.Scan(&o.raw, &o.resolved); err != nil {
			t.Fatal(err)
		}
		out = append(out, o)
	}
	return out
}

// Two observers hear one advert over different paths, the second through a
// repeater whose prefix is unique.
func ingestAdvertTwice(t *testing.T, s *Store) (first, second string) {
	t.Helper()
	const relay = "ab11223344556677889900aabbccddeeff00112233445566778899aabbccddee"
	if err := s.UpsertNode(relay, "Relay", "repeater", nil, nil, "2026-07-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	s.pathTrust = *trustAllPrefixes() // the path below has a 1-byte hop
	if err := s.RefreshPrefixIndex(); err != nil {
		t.Fatal(err)
	}
	const payload = "00112233445566778899AABBCCDDEEFF"
	first, second = "1100"+payload, "1101AB"+payload
	for _, p := range []*PacketData{
		{RawHex: first, PathJSON: "[]", ObserverID: "obs1"},
		{RawHex: second, PathJSON: `["AB"]`, ObserverID: "obs2"},
	} {
		if err := s.UpsertObserver(p.ObserverID, p.ObserverID, "SYD", nil); err != nil {
			t.Fatal(err)
		}
		p.Hash, p.Timestamp, p.RouteType, p.PayloadType = "advert", "2026-07-10T12:00:00Z", 1, 4
		if _, err := s.InsertTransmission(p); err != nil {
			t.Fatal(err)
		}
	}
	return first, second
}

func TestCompactStorageOffByDefault(t *testing.T) {
	s := newTestStore(t)
	first, second := ingestAdvertTwice(t, s)
	got := storedObservations(t, s)
	if len(got) != 2 || got[0].raw.String != first || got[1].raw.String != second || !got[1].resolved.Valid {
		t.Errorf("stored %+v, want both whole frames and the resolved path", got)
	}
}

func TestCompactStorageStoresHeaderAndPath(t *testing.T) {
	s := newTestStore(t)
	s.compactStorage = true
	first, second := ingestAdvertTwice(t, s)

	var packet string
	if err := s.db.QueryRow(`SELECT raw_hex FROM transmissions`).Scan(&packet); err != nil {
		t.Fatal(err)
	}
	if packet != first {
		t.Fatalf("the transmission must keep its whole frame, got %q", packet)
	}
	got := storedObservations(t, s)
	if len(got) != 2 || got[0].raw.String != "+1100" || got[1].raw.String != "+1101AB" {
		t.Fatalf("stored %+v, want marked header and path only", got)
	}
	for i, want := range []string{first, second} {
		if got[i].resolved.Valid {
			t.Errorf("observation %d: resolved_path %q, want NULL", i, got[i].resolved.String)
		}
		if frame := packetpath.ReconstructRawHex(got[i].raw.String, packet); frame != want {
			t.Errorf("observation %d: frame %q, want %q", i, frame, want)
		}
	}
	// What the ingestor reads the whole frame and the resolved path for does
	// not depend on what it stores.
	var evidence int
	var lastSeen string
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM advert_route_evidence), (SELECT last_seen FROM nodes)`).Scan(&evidence, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if evidence != 1 || lastSeen != "2026-07-10T12:00:00Z" {
		t.Errorf("advert evidence rows %d, relay last_seen %s", evidence, lastSeen)
	}
}

// A frame that the transmission could not complete again is stored whole.
func TestCompactStorageKeepsWhatItCannotRestore(t *testing.T) {
	for name, frames := range map[string][2]string{
		"transmission without a frame": {"", "1501AADEADBEEF"},
		"different payload":            {"1500DEADBEEF", "1501AADEADBEFF"},
		"other letter case":            {"1500DEADBEEF", "1501aadeadbeef"},
		"unparsable":                   {"1500DEADBEEF", "15C1AABBCCDDEE"},
		"truncated header-only":        {"1240ab", "1240"},
	} {
		s := newTestStore(t)
		s.compactStorage = true
		for i, frame := range frames {
			if _, err := s.InsertTransmission(&PacketData{Hash: "h", Timestamp: "2026-07-10T12:00:00Z", RawHex: frame, PathJSON: []string{"[]", `["AA"]`}[i], PayloadType: 5, RouteType: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if got := storedObservations(t, s); len(got) != 2 || got[1].raw.String != frames[1] {
			t.Errorf("%s: stored %+v, want the second frame whole and unmarked", name, got)
		}
	}
	// A truncated header-only first observation is also kept unmarked.
	s := newTestStore(t)
	s.compactStorage = true
	if _, err := s.InsertTransmission(&PacketData{Hash: "trunc", Timestamp: "2026-07-10T12:00:00Z", RawHex: "1240", PathJSON: "[]", PayloadType: 4, RouteType: 2}); err != nil {
		t.Fatal(err)
	}
	if got := storedObservations(t, s); len(got) != 1 || got[0].raw.String != "1240" {
		t.Errorf("truncated first observation: stored %+v, want unmarked 1240", got)
	}
}
