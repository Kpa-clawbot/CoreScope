package main

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/meshcore-analyzer/packetpath"
)

// #2520: a TRACE route may list the same repeater more than once (A → B → A,
// out and back). The firmware allows it on purpose: Packet::calculatePacketHash
// mixes path_len into a TRACE hash ("TRACE packets can revisit same node on
// return path"), so the second visit is not a wasSeen duplicate. Every other
// packet's hash ignores the path, so a node forwards it once and the
// one-visit rule stays.

func traceRevisitIndex() (idx prefixIndex, A, B string) {
	A = "aa000000000000000000000000000000aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	B = "bb000000000000000000000000000000bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	return prefixIndex{"aa": {A}, "bb": {B}, A: {A}, B: {B}}, A, B
}

func TestResolvePathWithContext_TraceRevisitResolvesBothVisits(t *testing.T) {
	idx, A, B := traceRevisitIndex()
	got := resolvePathWithContext([]string{"aa", "bb", "aa"}, "", nil, idx, true)
	want := []string{A, B, A}
	for i := range want {
		if got[i] == nil || *got[i] != want[i] {
			t.Errorf("TRACE hop[%d]: want %s, got %v", i, want[i], deref(got[i]))
		}
	}
}

func TestResolvePathWithContext_NonTraceStillVisitsOnce(t *testing.T) {
	idx, A, B := traceRevisitIndex()
	got := resolvePathWithContext([]string{"aa", "bb", "aa"}, "", nil, idx, false)
	if got[0] == nil || *got[0] != A || got[1] == nil || *got[1] != B {
		t.Fatalf("hops 0,1: want %s,%s, got %v,%v", A, B, deref(got[0]), deref(got[1]))
	}
	if got[2] != nil {
		t.Errorf("non-TRACE hop[2]: a node forwards a packet once, want <nil>, got %s", *got[2])
	}
}

// A revisit with a colliding prefix still needs the neighbour graph: the
// previous hop anchors it exactly as for any other hop.
func TestResolvePathWithContext_TraceRevisitAnchorsOnPreviousHop(t *testing.T) {
	idx, _, B, _, D, _ := build5NodeAmbiguousIndex()
	g := NewNeighborGraph()
	g.AddEdge(D, B) // B is D's only 5c neighbour

	got := resolvePathWithContext([]string{"dd", "5c", "dd", "5c"}, "", g, idx, true)
	want := []string{D, B, D, B}
	for i := range want {
		if got[i] == nil || *got[i] != want[i] {
			t.Errorf("TRACE hop[%d]: want %s, got %v", i, want[i], deref(got[i]))
		}
	}

	flood := resolvePathWithContext([]string{"dd", "5c", "dd", "5c"}, "", g, idx, false)
	if flood[2] != nil || flood[3] != nil {
		t.Errorf("non-TRACE revisits stay unresolved, got %v,%v", deref(flood[2]), deref(flood[3]))
	}
}

// A radio does not hear its own transmission, so a node is never its own
// next hop, TRACE or not.
func TestResolvePathWithContext_TraceNeverRepeatsTheAdjacentHop(t *testing.T) {
	idx, A, _ := traceRevisitIndex()
	got := resolvePathWithContext([]string{"aa", "aa"}, "", nil, idx, true)
	if got[0] == nil || *got[0] != A {
		t.Fatalf("hop[0]: want %s, got %v", A, deref(got[0]))
	}
	if got[1] != nil {
		t.Errorf("hop[1]: A cannot relay to itself, want <nil>, got %s", *got[1])
	}
}

// End to end through InsertTransmission: a TRACE stores both visits in
// observations.resolved_path, a non-TRACE packet with the same path does not.
func TestInsertTransmissionTraceRevisitWritesBothVisits(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	if _, err := store.db.Exec(
		`INSERT INTO nodes (public_key, name) VALUES (?, ?), (?, ?)`,
		"aaaaaaaaaa", "rpt-a", "bbbbbbbbbb", "rpt-b",
	); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertObserver("obs-1", "observer-1", "", nil); err != nil {
		t.Fatalf("UpsertObserver: %v", err)
	}
	if err := store.RefreshPrefixIndex(); err != nil {
		t.Fatalf("RefreshPrefixIndex: %v", err)
	}

	stored := func(hash string, payloadType int) []*string {
		t.Helper()
		pkt := &PacketData{
			RawHex:      "deadbeef",
			Timestamp:   "2026-06-01T00:00:00Z",
			ObserverID:  "obs-1",
			Hash:        hash,
			RouteType:   packetpath.RouteDirect,
			PayloadType: payloadType,
			PathJSON:    `["aa","bb","aa"]`,
			DecodedJSON: "{}",
		}
		if _, err := store.InsertTransmission(pkt); err != nil {
			t.Fatalf("InsertTransmission %s: %v", hash, err)
		}
		var rp sql.NullString
		if err := store.db.QueryRow(
			`SELECT resolved_path FROM observations WHERE transmission_id = (SELECT id FROM transmissions WHERE hash = ?)`,
			hash,
		).Scan(&rp); err != nil {
			t.Fatalf("query %s: %v", hash, err)
		}
		got := unmarshalResolvedPathLocal(rp.String)
		if len(got) != 3 {
			t.Fatalf("%s resolved_path: want 3 hops, got %q", hash, rp.String)
		}
		return got
	}

	trace := stored("h-2520-trace", packetpath.PayloadTRACE)
	for i, want := range []string{"aaaaaaaaaa", "bbbbbbbbbb", "aaaaaaaaaa"} {
		if trace[i] == nil || *trace[i] != want {
			t.Errorf("TRACE resolved_path[%d]: want %s, got %v", i, want, deref(trace[i]))
		}
	}

	txtMsg := stored("h-2520-txt", 0x02)
	if txtMsg[2] != nil {
		t.Errorf("non-TRACE resolved_path[2]: want null, got %s", *txtMsg[2])
	}
}
