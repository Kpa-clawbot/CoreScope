package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// Issue #1598 / #1611 — the relay-aware last_seen touch.
//
// History: the server had touchRelayLastSeen (cmd/server/store.go), which
// called TouchNodeLastSeen → UPDATE nodes SET last_seen. Since #1283/#1289
// the server opens SQLite with mode=ro, so that UPDATE has failed with
// "attempt to write a readonly database" on every call, and the error was
// discarded at the call site. Net effect: nodes.last_seen has tracked
// ADVERT arrivals only, and relay participation has never refreshed it.
//
// The writer lives in the ingestor, which since #1547 already resolves hop
// prefixes to full pubkeys for observations.resolved_path. These tests pin
// the touch to that existing resolution point.

// helper: seed a node so the prefix index can resolve a hop to it.
func seedRelayNode(t *testing.T, s *Store, pubkey, name, lastSeen string) {
	t.Helper()
	if err := s.UpsertNode(pubkey, name, "repeater", nil, nil, lastSeen); err != nil {
		t.Fatalf("seed node %s: %v", name, err)
	}
}

func nodeLastSeen(t *testing.T, s *Store, pubkey string) string {
	t.Helper()
	var ls string
	if err := s.db.QueryRow(`SELECT COALESCE(last_seen,'') FROM nodes WHERE public_key=?`, pubkey).Scan(&ls); err != nil {
		t.Fatalf("read last_seen for %s: %v", pubkey, err)
	}
	return ls
}

// touchRelays runs touchRelayNodesLocked as InsertTransmission does: under
// writerMu, inside a transaction.
func touchRelays(t *testing.T, s *Store, pubkeys []string, rxTime string) {
	t.Helper()
	if err := s.WriterTx("test", func(tx *sql.Tx) error {
		s.touchRelayNodesLocked(tx, pubkeys, rxTime)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestTouchRelayNodes_AdvancesLastSeen is the core regression: a node that
// appears as a resolved relay hop must have its last_seen advanced, even
// though it sent no ADVERT of its own.
func TestTouchRelayNodes_AdvancesLastSeen(t *testing.T) {
	store := newTestStore(t)

	const relay = "aa11223344556677889900aabbccddeeff00112233445566778899aabbccddee"
	seedRelayNode(t, store, relay, "RelayOnly", "2026-07-01T00:00:00Z")

	rxTime := "2026-07-10T12:00:00Z"
	touchRelays(t, store, []string{relay}, rxTime)

	got := nodeLastSeen(t, store, relay)
	if got != rxTime {
		t.Errorf("last_seen = %q, want %q — relay participation did not refresh the node", got, rxTime)
	}
	if n := store.Stats.RelayTouches.Load(); n != 1 {
		t.Errorf("RelayTouches = %d, want 1", n)
	}
}

// TestTouchRelayNodes_NeverGoesBackwards guards the monotonic invariant.
// Out-of-order ingest (a late observation with an older rxTime) must not
// rewind a node's last_seen.
func TestTouchRelayNodes_NeverGoesBackwards(t *testing.T) {
	store := newTestStore(t)

	const relay = "bb11223344556677889900aabbccddeeff00112233445566778899aabbccddee"
	seedRelayNode(t, store, relay, "Backbone", "2026-07-10T12:00:00Z")

	touchRelays(t, store, []string{relay}, "2026-07-09T00:00:00Z")

	if got := nodeLastSeen(t, store, relay); got != "2026-07-10T12:00:00Z" {
		t.Errorf("last_seen went backwards: got %q, want 2026-07-10T12:00:00Z", got)
	}
}

// TestTouchRelayNodes_Debounces pins the write-amplification guard. The
// ingest path is hot; a backbone repeater appears in thousands of paths per
// hour and must not produce one UPDATE per observation.
func TestTouchRelayNodes_Debounces(t *testing.T) {
	store := newTestStore(t)

	const relay = "cc11223344556677889900aabbccddeeff00112233445566778899aabbccddee"
	seedRelayNode(t, store, relay, "Chatty", "2026-07-01T00:00:00Z")

	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	touchRelays(t, store, []string{relay}, base.Format(time.RFC3339))
	// Second hit two minutes later — inside the debounce window, no write.
	touchRelays(t, store, []string{relay}, base.Add(2*time.Minute).Format(time.RFC3339))

	if n := store.Stats.RelayTouches.Load(); n != 1 {
		t.Errorf("RelayTouches = %d, want 1 (second touch should be debounced)", n)
	}
	if got := nodeLastSeen(t, store, relay); got != base.Format(time.RFC3339) {
		t.Errorf("last_seen = %q, want %q", got, base.Format(time.RFC3339))
	}

	// Past the debounce window the write goes through again.
	later := base.Add(6 * time.Minute)
	touchRelays(t, store, []string{relay}, later.Format(time.RFC3339))
	if n := store.Stats.RelayTouches.Load(); n != 2 {
		t.Errorf("RelayTouches = %d, want 2 after debounce window elapsed", n)
	}
	if got := nodeLastSeen(t, store, relay); got != later.Format(time.RFC3339) {
		t.Errorf("last_seen = %q, want %q", got, later.Format(time.RFC3339))
	}
}

// TestTouchRelayNodes_IgnoresEmptyAndUnknown covers the unresolved-hop case:
// resolvePath yields nil for ambiguous or unknown prefixes, and
// unknown pubkeys must not create rows.
func TestTouchRelayNodes_IgnoresEmptyAndUnknown(t *testing.T) {
	store := newTestStore(t)

	touchRelays(t, store, nil, "2026-07-10T12:00:00Z")
	touchRelays(t, store, []string{}, "2026-07-10T12:00:00Z")
	touchRelays(t, store, []string{""}, "2026-07-10T12:00:00Z")
	touchRelays(t, store, []string{"ff99887766554433221100ffeeddccbbaa99887766554433221100ffeeddccbb"}, "2026-07-10T12:00:00Z")

	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("nodes count = %d, want 0 — touch must never insert rows", count)
	}
	if n := store.Stats.RelayTouches.Load(); n != 0 {
		t.Errorf("RelayTouches = %d, want 0", n)
	}
}

// TestTouchRelayNodes_MalformedTimestamp: rxTime that does not parse must be
// a no-op rather als writing a garbage timestamp into the node directory.
func TestTouchRelayNodes_MalformedTimestamp(t *testing.T) {
	store := newTestStore(t)

	const relay = "dd11223344556677889900aabbccddeeff00112233445566778899aabbccddee"
	seedRelayNode(t, store, relay, "Fine", "2026-07-01T00:00:00Z")

	touchRelays(t, store, []string{relay}, "not-a-timestamp")

	if got := nodeLastSeen(t, store, relay); got != "2026-07-01T00:00:00Z" {
		t.Errorf("last_seen = %q, want it unchanged on malformed rxTime", got)
	}
	if n := store.Stats.RelayTouches.Load(); n != 0 {
		t.Errorf("RelayTouches = %d, want 0", n)
	}
}

// TestInsertTransmission_TouchesOnlyFloodRelays: only a flood path lists
// relays that already transmitted. A direct route's path is the hops still
// to come and a TRACE's path_json is the route it was asked to take, so a
// trace to a node that is switched off must not mark it heard.
func TestInsertTransmission_TouchesOnlyFloodRelays(t *testing.T) {
	cases := []struct {
		name        string
		routeType   int
		payloadType int
		rawHex      string
		decodeError string
		wantTouch   bool
	}{
		{"flood TXT_MSG", 1, 2, "09414b60", "", true},
		{"undecodable flood ADVERT", 1, 4, "11414b60", "too short for advert", false},
		{"transport flood TXT_MSG", 0, 2, "0811223344414b60", "", true},
		{"direct TXT_MSG", 2, 2, "0a414b60", "", false},
		{"direct TRACE", 2, 9, "260032", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)

			const relay = "4b6091e5d29f53738c0dbe013cb4aeb738955447a92465d9445e18d4099d940e"
			const before = "2026-07-01T00:00:00Z"
			seedRelayNode(t, store, relay, "Switched off", before)
			if err := store.RefreshPrefixIndex(); err != nil {
				t.Fatal(err)
			}
			if err := store.UpsertObserver("fixture-observer", "Fixture observer", "", nil); err != nil {
				t.Fatal(err)
			}

			rxTime := "2026-07-10T12:00:00Z"
			data := &PacketData{
				Hash: "touch-" + tc.name, RouteType: tc.routeType, PayloadType: tc.payloadType,
				RawHex: tc.rawHex, PathJSON: `["4b60"]`, ObserverID: "fixture-observer", Timestamp: rxTime,
				DecodeError: tc.decodeError,
			}
			if _, err := store.InsertTransmission(data); err != nil {
				t.Fatal(err)
			}

			want := before
			if tc.wantTouch {
				want = rxTime
			}
			if got := nodeLastSeen(t, store, relay); got != want {
				t.Errorf("last_seen = %q, want %q", got, want)
			}
		})
	}
}

// A hop shared by two relays names neither of them: resolved_path stores
// null for it and neither relay's liveness is touched.
func TestInsertTransmission_CollidingHopNamesNobody(t *testing.T) {
	store := newTestStore(t)
	unique := "aa11" + strings.Repeat("11", 30)
	adjacent := "bb22" + strings.Repeat("22", 30)
	other := "bb22" + strings.Repeat("33", 30)
	const before = "2026-07-01T00:00:00Z"
	const rxTime = "2026-07-10T12:00:00Z"
	for _, pubkey := range []string{unique, adjacent, other} {
		seedRelayNode(t, store, pubkey, "Fixture relay", before)
	}
	if err := store.RefreshPrefixIndex(); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertObserver("fixture-observer", "Fixture observer", "", nil); err != nil {
		t.Fatal(err)
	}

	// FLOOD ACK: header 0x0d, two 2-byte hops (0x42), then the 4-byte ACK.
	data := &PacketData{
		Hash: "relay-certainty", RouteType: 1, PayloadType: 3,
		RawHex: "0d42aa11bb2211223344", PathJSON: `["aa11","bb22"]`,
		ObserverID: "fixture-observer", Timestamp: rxTime,
	}
	if _, err := store.InsertTransmission(data); err != nil {
		t.Fatal(err)
	}

	var stored string
	if err := store.db.QueryRow(`SELECT resolved_path FROM observations`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	resolved := unmarshalResolvedPathLocal(stored)
	if len(resolved) != 2 || deref(resolved[0]) != unique || resolved[1] != nil {
		t.Fatalf("resolved_path = %s, want the unique hop, then null for the shared prefix", stored)
	}
	if got := nodeLastSeen(t, store, unique); got != rxTime {
		t.Errorf("unique relay last_seen = %q, want %q", got, rxTime)
	}
	for _, pubkey := range []string{adjacent, other} {
		if got := nodeLastSeen(t, store, pubkey); got != before {
			t.Errorf("colliding relay %s last_seen = %q, want unchanged %q", pubkey, got, before)
		}
	}
	if got := store.Stats.RelayTouches.Load(); got != 1 {
		t.Errorf("RelayTouches = %d, want 1 (the unique hop only)", got)
	}
}

// The live frame behind the fix: a flood advert from SAO-VILASOFIA-CD6E whose
// path byte read 0x36 (54 one-byte hops) instead of 0x06. BuildPacketData
// must carry the decoder's verdict so its "hops" touch nobody.
func TestBuildPacketData_CarriesDecodeError(t *testing.T) {
	const raw = "11364549C95C19EFCD6E0CAC6E4DDC1B2DBCDAE199DB1AE41960D8A3F4E0FA18901BAB15C8EF86A3A631B56985D4F3F4F165982F20692F95A674130B20E628EA156C9488E2B1E2EA4E5A6B6F2EB7A401BCBD5671F43B40DD0BA3084F5F813D29A7DFDB7C3A232B26BC6C9D0D92ACFC96FED77C37FD53414F2D56494C41534F4649412D43443645"
	decoded, err := DecodePacket(raw, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	pd := BuildPacketData(&MQTTPacketMessage{Raw: raw}, decoded, "obs", "", nil)
	if pd.DecodeError != "too short for advert" {
		t.Fatalf("DecodeError = %q", pd.DecodeError)
	}
	if pathHopsTransmitted(pd) {
		t.Error("a corrupted frame's path counted as transmitted hops")
	}
}

// A shifted copy (#2569): the live RESPONSE pair from packetpath's tests. The
// corrupted copy's path byte read 0x36, so its hops D1 F9 AC … are the clean
// payload's first bytes, and it decodes without error. Once the clean copy is
// known, those "hops" must not refresh a relay whose prefix is D1.
func TestInsertTransmission_ShiftedCopyTouchesNoRelay(t *testing.T) {
	const (
		clean   = "0542796C78E4D1F9ACFAEE8BDBDF83D850F76525873E76D21C48FDC782471299FE794B6B27201D2AE231C7537D2E2FBFA27FB9FED4303903F62C37433EB5A9EF0CA636EE9A14F1EC8E63"
		corrupt = "0536EE6C78E4974AAA856C74D1F9ACFAEE8BDBDF83D850F76525873E76D21C48FDC782471299FE794B6B27201D2AE231C7537D2E2FBFA27FB9FED4303903F62C37433EB5A9EF0CA636EE9A14F1EC8E63"
		relay   = "d1aa91e5d29f53738c0dbe013cb4aeb738955447a92465d9445e18d4099d940e"
		before  = "2026-11-01T00:00:00Z"
	)
	pathJSON := func(raw string) string {
		hops, err := packetpath.DecodePathFromRawHex(raw)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(hops)
		return string(b)
	}
	for _, withClean := range []bool{true, false} {
		t.Run(fmt.Sprintf("clean copy seen %v", withClean), func(t *testing.T) {
			store := newTestStore(t)
			seedRelayNode(t, store, relay, "D1 relay", before)
			if err := store.RefreshPrefixIndex(); err != nil {
				t.Fatal(err)
			}
			if err := store.UpsertObserver("obs", "Observer", "", nil); err != nil {
				t.Fatal(err)
			}
			if withClean {
				if _, err := store.InsertTransmission(&PacketData{
					Hash: "clean", RouteType: 1, PayloadType: 1, RawHex: clean,
					PathJSON: pathJSON(clean), ObserverID: "obs", Timestamp: "2026-11-11T05:45:23Z",
				}); err != nil {
					t.Fatal(err)
				}
			}
			const rxTime = "2026-11-11T05:45:38Z"
			if _, err := store.InsertTransmission(&PacketData{
				Hash: "corrupt", RouteType: 1, PayloadType: 1, RawHex: corrupt,
				PathJSON: pathJSON(corrupt), ObserverID: "obs", Timestamp: rxTime,
			}); err != nil {
				t.Fatal(err)
			}
			want := before
			if !withClean {
				// Without the clean copy nothing proves the frame corrupted.
				want = rxTime
			}
			if got := nodeLastSeen(t, store, relay); got != want {
				t.Errorf("last_seen = %q, want %q", got, want)
			}
		})
	}
}
