package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

func unmarshalResolvedPathLocal(s string) []*string {
	if s == "" {
		return nil
	}
	var out []*string
	if json.Unmarshal([]byte(s), &out) != nil {
		return nil
	}
	return out
}

// TestResolvePathPureFunction is a unit test for the pure resolvePath
// helper. Asserts:
//   - unique-prefix hops resolve to the full pubkey
//   - ambiguous-prefix hops resolve to nil
//   - unknown-prefix hops resolve to nil
//   - return slice length equals input hop count
//
// Regression gate for #1547 (resolved_path stopped being written).
func TestResolvePathPureFunction(t *testing.T) {
	idx := prefixIndex{
		// "aa" → exactly one pubkey
		"aa":         {"aaaaaaaaaa"},
		"aaaaaaaaaa": {"aaaaaaaaaa"},
		// "bb" → exactly one pubkey
		"bb":         {"bbbbbbbbbb"},
		"bbbbbbbbbb": {"bbbbbbbbbb"},
		// "cc" → ambiguous (2 candidates)
		"cc":         {"cccccccccc", "ccdddddddd"},
		"cccccccccc": {"cccccccccc"},
	}

	got := resolvePath([]string{"aa", "cc", "ff", "bb"}, idx)
	if len(got) != 4 {
		t.Fatalf("expected len 4, got %d", len(got))
	}
	if got[0] == nil || *got[0] != "aaaaaaaaaa" {
		t.Errorf("hop[0] aa: want aaaaaaaaaa, got %v", deref(got[0]))
	}
	if got[1] != nil {
		t.Errorf("hop[1] cc: want nil (ambiguous), got %v", deref(got[1]))
	}
	if got[2] != nil {
		t.Errorf("hop[2] ff: want nil (unknown), got %v", deref(got[2]))
	}
	if got[3] == nil || *got[3] != "bbbbbbbbbb" {
		t.Errorf("hop[3] bb: want bbbbbbbbbb, got %v", deref(got[3]))
	}
}

// TestResolvePathEmptyHops asserts empty/no-path produces nil.
func TestResolvePathEmptyHops(t *testing.T) {
	if got := resolvePath(nil, prefixIndex{}); got != nil {
		t.Errorf("nil hops: want nil, got %v", got)
	}
	if got := resolvePath([]string{}, prefixIndex{}); got != nil {
		t.Errorf("empty hops: want nil, got %v", got)
	}
}

// TestMarshalResolvedPathRoundtrip asserts the JSON shape matches the
// server's marshal/unmarshal contract: `[]*string` with nulls for
// unresolved hops.
func TestMarshalResolvedPathRoundtrip(t *testing.T) {
	a := "aaaaaaaaaa"
	b := "bbbbbbbbbb"
	in := []*string{&a, nil, &b}
	s := marshalResolvedPath(in)
	want := `["aaaaaaaaaa",null,"bbbbbbbbbb"]`
	if s != want {
		t.Errorf("marshal: want %s, got %s", want, s)
	}
}

// TestInsertTransmissionWritesResolvedPath is the integration test that
// gates the regression introduced by PR #1289 (issue #1547).
//
// Setup: seed two nodes + one observer + invoke InsertTransmission with
// a PacketData whose PathJSON references one of the seeded nodes by
// unique 1-byte (2-hex) prefix.
//
// Assert: the inserted observations row has a non-NULL resolved_path
// whose JSON-decoded length equals the hop count, and the resolved
// element matches the seeded node's full pubkey.
func TestInsertTransmissionWritesResolvedPath(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ingest.db")

	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()
	store.pathTrust = *trustAllPrefixes() // 1-byte hop below; the default (2) would ignore it

	// Seed nodes with unique 1-byte prefixes.
	if _, err := store.db.Exec(
		`INSERT INTO nodes (public_key, name, role) VALUES (?, ?, 'repeater'), (?, ?, 'repeater')`,
		"aaaaaaaaaa", "from-node",
		"bbbbbbbbbb", "first-hop",
	); err != nil {
		t.Fatal(err)
	}

	// Seed one observer (needed so InsertTransmission resolves observer_idx).
	if err := store.UpsertObserver("obs-1", "observer-1", "", nil); err != nil {
		t.Fatalf("UpsertObserver: %v", err)
	}

	// Force the prefix index to be (re)built from the seeded nodes so
	// the InsertTransmission path has something to resolve against.
	if err := store.RefreshPrefixIndex(); err != nil {
		t.Fatalf("RefreshPrefixIndex: %v", err)
	}

	pkt := &PacketData{
		RawHex:      "deadbeef",
		Timestamp:   "2026-06-01T00:00:00Z",
		ObserverID:  "obs-1",
		Hash:        "h-1547",
		RouteType:   0,
		PayloadType: int(payloadADVERT),
		PathJSON:    `["bb"]`,
		DecodedJSON: "{}",
		FromPubkey:  "aaaaaaaaaa",
	}
	if _, err := store.InsertTransmission(pkt); err != nil {
		t.Fatalf("InsertTransmission: %v", err)
	}

	var rp sql.NullString
	if err := store.db.QueryRow(
		`SELECT resolved_path FROM observations WHERE transmission_id = (SELECT id FROM transmissions WHERE hash = ?)`,
		"h-1547",
	).Scan(&rp); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !rp.Valid || rp.String == "" {
		t.Fatalf("expected non-nil resolved_path, got NULL/empty (regression: #1547)")
	}
	got := unmarshalResolvedPathLocal(rp.String)
	if len(got) != 1 {
		t.Fatalf("resolved_path length: want 1, got %d (value=%s)", len(got), rp.String)
	}
	if got[0] == nil || *got[0] != "bbbbbbbbbb" {
		t.Errorf("resolved_path[0]: want bbbbbbbbbb, got %v (raw=%s)", deref(got[0]), rp.String)
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// ─── resolveCertainPath ───────────────────────────────────────────────────

const (
	certainA = "5cab000000000000000000000000000000aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	certainB = "5cab00000000000000000000000000000000bbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	certainD = "dd01000000000000000000000000000000dddddddddddddddddddddddddddddd"
	certainE = "ee01000000000000000000000000000000eeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// certainIndex: A and B share the 2-byte prefix 5cab, D and E are unique.
func certainIndex() prefixIndex {
	return prefixIndex{
		"5c": {certainA, certainB}, "5cab": {certainA, certainB},
		"dd": {certainD}, "dd01": {certainD}, "dd0100": {certainD},
		"ee": {certainE}, "ee01": {certainE},
	}
}

func TestResolveCertainPath(t *testing.T) {
	idx := certainIndex()
	cases := []struct {
		name    string
		hops    []string
		from    string
		payload byte
		trust   int
		want    []string // "" = nil
	}{
		{"unique multibyte hops", []string{"dd01", "ee01"}, "", 2, 0, []string{certainD, certainE}},
		{"upper-case wire hops", []string{"DD01", "EE01"}, "", 2, 0, []string{certainD, certainE}},
		{"shared prefix is not guessed", []string{"dd01", "5cab"}, "", 2, 0, []string{certainD, ""}},
		{"1-byte prefix is not evidence by default", []string{"dd", "ee"}, "", 2, 0, []string{"", ""}},
		{"unique 1-byte prefix at a 1-byte threshold", []string{"dd", "ee"}, "", 2, 1, []string{certainD, certainE}},
		{"shared 1-byte prefix", []string{"dd", "5c"}, "", 2, 1, []string{certainD, ""}},
		{"1-byte prefix below a 2-byte threshold", []string{"dd", "ee"}, "", 2, 2, []string{"", ""}},
		{"2-byte prefix at a 2-byte threshold", []string{"dd01", "ee01"}, "", 2, 2, []string{certainD, certainE}},
		{"a flood hop cannot be the originator", []string{"dd01", "ee01"}, certainD, 2, 0, []string{"", certainE}},
		{"a flood path visits a node once", []string{"dd01", "ee01", "dd01"}, "", 2, 0, []string{certainD, certainE, ""}},
		{"TRACE may revisit", []string{"dd01", "ee01", "dd01"}, "", packetpath.PayloadTRACE, 0, []string{certainD, certainE, certainD}},
		{"TRACE never names the adjacent hop twice", []string{"dd01", "dd0100"}, "", packetpath.PayloadTRACE, 0, []string{certainD, ""}},
		{"unknown prefix", []string{"ffff"}, "", 2, 0, []string{""}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveCertainPath(c.hops, c.from, idx, &packetpath.TrustConfig{MinHashBytesForMapping: c.trust}, c.payload)
			if len(got) != len(c.want) {
				t.Fatalf("len = %d, want %d", len(got), len(c.want))
			}
			for i, w := range c.want {
				g := ""
				if got[i] != nil {
					g = *got[i]
				}
				if g != w {
					t.Errorf("hop[%d] = %q, want %q", i, g, w)
				}
			}
		})
	}
}

// certainHopFixture is test-fixtures/certain-hops.json.
type certainHopFixture struct {
	Nodes     []struct{ Pubkey, Role string }
	Listeners []string
	Retired   []struct {
		Pubkey, Role string
		Days         int
	}
	Hops []struct {
		Hop, Names, Why string
		MinBytes        int
	}
}

// loadCertainHopFixture reads the fixture and writes its rows through exec.
func loadCertainHopFixture(t *testing.T, exec func(query string, args ...any)) certainHopFixture {
	t.Helper()
	raw, err := os.ReadFile("../../test-fixtures/certain-hops.json")
	if err != nil {
		t.Fatal(err)
	}
	var f certainHopFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.Nodes {
		exec(`INSERT INTO nodes (public_key, name, role) VALUES (?, 'n', ?)`, n.Pubkey, n.Role)
	}
	for _, id := range f.Listeners {
		exec(`INSERT INTO observers (id, name, can_relay) VALUES (?, 'l', 0)`, id)
	}
	for _, n := range f.Retired {
		exec(`INSERT INTO inactive_nodes (public_key, name, role, last_seen) VALUES (?, 'r', ?, ?)`,
			n.Pubkey, n.Role, time.Now().UTC().AddDate(0, 0, -n.Days).Format(time.RFC3339))
	}
	return f
}

// The index names the nodes the server names: cmd/server runs the same
// fixture against certainHopNode (TestCertainHopFixture).
func TestBuildPrefixIndexFollowsServerRule(t *testing.T) {
	store := newTestStore(t)
	f := loadCertainHopFixture(t, func(q string, args ...any) {
		if _, err := store.db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	})
	idx, err := buildPrefixIndex(store.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range f.Hops {
		got, _ := resolvePrefix(idx, h.Hop, &packetpath.TrustConfig{MinHashBytesForMapping: h.MinBytes})
		if want := strings.ToLower(h.Names); got != want {
			t.Errorf("hop %s names %q, want %q: %s", h.Hop, got, want, h.Why)
		}
	}
}

// The operator's threshold reaches the stored value: at 1 byte a unique
// 1-byte hop is named, at 2 bytes (and by default) it is stored as NULL.
func TestInsertTransmissionResolvedPathFollowsPathTrust(t *testing.T) {
	for minBytes, want := range map[int]string{0: "", 1: `["` + certainD + `"]`, 2: ""} {
		store := newTestStore(t)
		store.pathTrust = packetpath.TrustConfig{MinHashBytesForMapping: minBytes}
		seedRelayNode(t, store, certainD, "Fixture relay", "2026-07-01T00:00:00Z")
		if err := store.RefreshPrefixIndex(); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertObserver("fixture-observer", "Fixture observer", "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := store.InsertTransmission(&PacketData{
			Hash: "path-trust", RouteType: 1, PayloadType: 3, RawHex: "0d01dd11223344",
			PathJSON: `["dd"]`, ObserverID: "fixture-observer", Timestamp: "2026-07-10T12:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := store.db.QueryRow(`SELECT COALESCE(resolved_path, '') FROM observations`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("threshold %d: resolved_path = %q, want %q", minBytes, got, want)
		}
	}
}

// An unresolvable path marshals to "" so the UPSERT keeps an existing
// resolved_path (PR #1548).
func TestResolveCertainPathAllNilMarshalsEmpty(t *testing.T) {
	if s := marshalResolvedPath(resolveCertainPath([]string{"5cab", "ff"}, "", certainIndex(), nil, 2)); s != "" {
		t.Errorf("all-nil path marshalled to %q, want empty", s)
	}
	if got := resolveCertainPath(nil, "", certainIndex(), nil, 2); got != nil {
		t.Errorf("no hops: got %v, want nil", got)
	}
	if got := resolveCertainPath([]string{"dd01"}, "", nil, nil, 2); len(got) != 1 || got[0] != nil {
		t.Errorf("no index: got %v, want one nil hop", got)
	}
}

// TestMarshalResolvedPathAllNilReturnsEmpty is a regression gate for
// the data-loss clobber bug surfaced in PR #1548 review.
//
// When resolvePath fails to resolve ANY hop (every element nil),
// marshalResolvedPath previously emitted "[null,null,...]" — a
// non-empty string that bypassed nilIfEmpty and then OVERWROTE the
// existing resolved_path via the COALESCE(excluded, current) UPSERT
// on re-ingest. The fix returns "" so nilIfEmpty produces SQL NULL and
// the COALESCE preserves the existing good value.
func TestMarshalResolvedPathAllNilReturnsEmpty(t *testing.T) {
	cases := []struct {
		name string
		in   []*string
	}{
		{"one-nil", []*string{nil}},
		{"two-nils", []*string{nil, nil}},
		{"three-nils", []*string{nil, nil, nil}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := marshalResolvedPath(tc.in)
			if got != "" {
				t.Errorf("all-nil input must return \"\" (so nilIfEmpty → SQL NULL → COALESCE preserves existing); got %q", got)
			}
		})
	}

	// Mixed (at least one non-nil) MUST still marshal normally so we
	// don't lose partial resolutions.
	a := "aaaaaaaaaa"
	mixed := marshalResolvedPath([]*string{&a, nil})
	if mixed != `["aaaaaaaaaa",null]` {
		t.Errorf("partial resolution must still serialize; got %q", mixed)
	}
}

// TestInsertTransmissionDoesNotClobberResolvedPathOnAllNil is the
// integration-level regression test for the data-loss bug.
//
// Setup: insert a transmission whose first ingest resolves cleanly to
// a known pubkey. Then re-ingest the SAME transmission after the
// prefix index has been cleared (simulating an all-nil
// resolution path) and assert the previously stored
// resolved_path is PRESERVED (NOT overwritten to "[null]" or NULL).
//
// Pre-fix behavior: marshalResolvedPath emitted "[null]", nilIfEmpty
// kept it non-NULL, and COALESCE(excluded.resolved_path, resolved_path)
// clobbered the original "bbbbbbbbbb".
func TestInsertTransmissionDoesNotClobberResolvedPathOnAllNil(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ingest.db")

	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()
	store.pathTrust = *trustAllPrefixes() // 1-byte hop below; the default (2) would ignore it

	if _, err := store.db.Exec(
		`INSERT INTO nodes (public_key, name, role) VALUES (?, ?, 'repeater'), (?, ?, 'repeater')`,
		"aaaaaaaaaa", "from-node",
		"bbbbbbbbbb", "first-hop",
	); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertObserver("obs-1", "observer-1", "", nil); err != nil {
		t.Fatalf("UpsertObserver: %v", err)
	}
	if err := store.RefreshPrefixIndex(); err != nil {
		t.Fatalf("RefreshPrefixIndex: %v", err)
	}

	pkt := &PacketData{
		RawHex:      "deadbeef",
		Timestamp:   "2026-06-01T00:00:00Z",
		ObserverID:  "obs-1",
		Hash:        "h-clobber",
		RouteType:   0,
		PayloadType: int(payloadADVERT),
		PathJSON:    `["bb"]`,
		DecodedJSON: "{}",
		FromPubkey:  "aaaaaaaaaa",
	}
	if _, err := store.InsertTransmission(pkt); err != nil {
		t.Fatalf("first InsertTransmission: %v", err)
	}

	// Sanity: first write populated resolved_path.
	var first sql.NullString
	if err := store.db.QueryRow(
		`SELECT resolved_path FROM observations WHERE transmission_id = (SELECT id FROM transmissions WHERE hash = ?)`,
		"h-clobber",
	).Scan(&first); err != nil {
		t.Fatalf("first query: %v", err)
	}
	if !first.Valid || first.String == "" {
		t.Fatalf("precondition failed: first ingest left resolved_path NULL/empty; cannot test clobber")
	}
	wantPreserved := first.String

	// Now wipe the prefix index so re-ingest produces an all-nil
	// resolution — exactly the scenario where the bug clobbers data.
	store.prefixIdx.store(prefixIndex{})

	if _, err := store.InsertTransmission(pkt); err != nil {
		t.Fatalf("re-ingest InsertTransmission: %v", err)
	}

	var after sql.NullString
	if err := store.db.QueryRow(
		`SELECT resolved_path FROM observations WHERE transmission_id = (SELECT id FROM transmissions WHERE hash = ?)`,
		"h-clobber",
	).Scan(&after); err != nil {
		t.Fatalf("post-reingest query: %v", err)
	}
	if !after.Valid {
		t.Fatalf("data loss: resolved_path was NULL'd by re-ingest (was %q)", wantPreserved)
	}
	if after.String != wantPreserved {
		t.Errorf("data loss: resolved_path was clobbered by all-nil re-ingest\n  before: %s\n  after:  %s", wantPreserved, after.String)
	}
}
