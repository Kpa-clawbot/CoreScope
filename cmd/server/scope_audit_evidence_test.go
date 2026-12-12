package main

import (
	"reflect"
	"testing"
	"time"
)

// A verdict needs evidence. "Declared but not observed" is a finding only when
// the window holds traffic for the region (at least scopeAuditMinEvidencePackets
// transmissions carried it) and for the repeater (at least that many packets
// credited to it). Otherwise the region is reported in noEvidence, which the
// page shows as neither observed nor missing.

func recentISO() string { return time.Now().UTC().Add(-time.Minute).Format(time.RFC3339) }

// seedN seeds n flood transmissions forwarded by hop.
func seedN(t *testing.T, srv *Server, hop string, seed scopeSeed, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		seedTransmissionRouteAt(t, srv.store, hop, seed, RouteFlood, recentISO())
	}
}

func TestHandleScopeAuditRegionNobodyCarriedIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be,bx", 0)
	seedN(t, srv, pk[:4], scopeMatched("#be"), 2)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if len(row.NotObserved) != 0 {
		t.Errorf("notObserved = %v, want [] - nobody carried bx in the window, so its absence here proves nothing", row.NotObserved)
	}
	if !reflect.DeepEqual(row.NoEvidence, []string{"bx"}) {
		t.Errorf("noEvidence = %v, want [bx]", row.NoEvidence)
	}
	if row.AttributedPackets != 2 {
		t.Errorf("attributedPackets = %d, want 2", row.AttributedPackets)
	}
}

// The region half needs two transmissions: one is not evidence, two are.
func TestHandleScopeAuditRegionOnOneTransmissionIsNoEvidence(t *testing.T) {
	for _, tc := range []struct {
		carried     int
		notObserved []string
		noEvidence  []string
	}{{1, []string{}, []string{"bx"}}, {2, []string{"bx"}, []string{}}} {
		srv, router := setupScopeAuditServer(t)
		pk := testFullPubkeyA
		insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be,bx", 0)
		seedN(t, srv, pk[:4], scopeMatched("#be"), 2)
		seedN(t, srv, "ffff", scopeMatched("#bx"), tc.carried)

		row := getScopeAudit(t, router, "").Repeaters[0]
		if !reflect.DeepEqual(row.NotObserved, tc.notObserved) || !reflect.DeepEqual(row.NoEvidence, tc.noEvidence) {
			t.Errorf("bx carried by %d transmission(s): notObserved = %v, noEvidence = %v, want %v and %v",
				tc.carried, row.NotObserved, row.NoEvidence, tc.notObserved, tc.noEvidence)
		}
	}
}

// One transmission is one piece of region evidence however many hop rows the
// scan returns for it.
func TestHandleScopeAuditRegionCountsTransmissionsNotHops(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be,bx", 0)
	seedN(t, srv, pk[:4], scopeMatched("#be"), 2)
	seedTransmissionPathAt(t, srv.store, []string{"ffff", "eeee", "dddd"}, scopeMatched("#bx"), RouteFlood, recentISO())

	row := getScopeAudit(t, router, "").Repeaters[0]
	if !reflect.DeepEqual(row.NoEvidence, []string{"bx"}) {
		t.Errorf("noEvidence = %v, notObserved = %v, want bx as noEvidence: one transmission over three hops", row.NoEvidence, row.NotObserved)
	}
}

// The row half needs two credited packets.
func TestHandleScopeAuditRepeaterOnOnePacketIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be", 0)
	seedN(t, srv, pk[:4], scopeUnscoped(), 1)
	seedN(t, srv, "ffff", scopeMatched("#be"), 2)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if row.AttributedPackets != 1 {
		t.Fatalf("attributedPackets = %d, want 1", row.AttributedPackets)
	}
	if len(row.NotObserved) != 0 || !reflect.DeepEqual(row.NoEvidence, []string{"be"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [] and [be] - one credited packet is not evidence about the repeater", row.NotObserved, row.NoEvidence)
	}
}

func TestHandleScopeAuditQuietRepeaterIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	insertDeclared(t, srv, testFullPubkeyA, time.Now().UTC().Format(time.RFC3339), "be", 0)
	seedN(t, srv, "ffff", scopeMatched("#be"), 2) // be had traffic, carried by somebody else

	row := getScopeAudit(t, router, "").Repeaters[0]
	if row.AttributedPackets != 0 {
		t.Fatalf("attributedPackets = %d, want 0", row.AttributedPackets)
	}
	if len(row.NotObserved) != 0 || !reflect.DeepEqual(row.NoEvidence, []string{"be"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [] and [be] - a repeater credited with no packet says nothing about any region", row.NotObserved, row.NoEvidence)
	}
}

// Unmatched packets are credited to the repeater: they make it active even
// though they name no region.
func TestHandleScopeAuditUnmatchedPacketsCountAsRepeaterEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be", 0)
	seedN(t, srv, pk[:4], scopeUnmatched(), 2)
	seedN(t, srv, "ffff", scopeMatched("#be"), 2)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if row.AttributedPackets != 2 {
		t.Errorf("attributedPackets = %d, want 2 (both unmatched packets)", row.AttributedPackets)
	}
	if !reflect.DeepEqual(row.NotObserved, []string{"be"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want notObserved [be]", row.NotObserved, row.NoEvidence)
	}
}

// 1-byte hops are never attributed, and they are no region evidence either.
func TestHandleScopeAuditRegionOnlyOnOneByteHopsIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be,bx", 0)
	seedN(t, srv, pk[:4], scopeMatched("#be"), 2)
	seedN(t, srv, "ff", scopeMatched("#bx"), 3)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if len(row.NotObserved) != 0 || !reflect.DeepEqual(row.NoEvidence, []string{"bx"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [] and [bx]", row.NotObserved, row.NoEvidence)
	}
}

// A region verified on one repeater's own unnameable traffic had traffic in
// the window, so another repeater that was active and did not carry it is a
// finding.
func TestHandleScopeAuditVerifiedRegionIsEvidenceForOtherRepeaters(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	carrier, other := testFullPubkeyA, testFullPubkeyB
	now := time.Now().UTC().Format(time.RFC3339)
	insertDeclared(t, srv, carrier, now, "fm-112", 0)
	insertDeclared(t, srv, other, now, "fm-112", 0)
	seedUnmatchedRawAt(t, srv.store, carrier[:4], realTransportFloodPacket, RouteTransportFlood, recentISO())
	seedUnmatchedRawAt(t, srv.store, carrier[:4], transportFloodPacketFor("fm-112", []byte{0x51, 0x52, 0x53, 0x54, 0x55}), RouteTransportFlood, recentISO())
	seedN(t, srv, other[:4], scopeUnscoped(), 2)

	got := getScopeAudit(t, router, "")
	if row := findScopeAuditRow(t, got.Repeaters, carrier); len(row.NotObserved)+len(row.NoEvidence) != 0 {
		t.Fatalf("carrier: notObserved = %v, noEvidence = %v, want fm-112 verified", row.NotObserved, row.NoEvidence)
	}
	row := findScopeAuditRow(t, got.Repeaters, other)
	if !reflect.DeepEqual(row.NotObserved, []string{"fm-112"}) {
		t.Errorf("other: notObserved = %v, noEvidence = %v, want notObserved [fm-112] - the carrier proved fm-112 had traffic", row.NotObserved, row.NoEvidence)
	}
}

// Region evidence follows the observer filter: under region=BRU only traffic
// heard in Brussels counts, so a region carried only where San Francisco heard
// it has no evidence there.
func TestScopeAudit_RegionFilterLimitsRegionEvidence(t *testing.T) {
	srv, router := setupScopeRegionServer(t)
	insertDeclared(t, srv, testFullPubkeyA, time.Now().UTC().Format(time.RFC3339), "be,fr", 0)
	for i := 0; i < 2; i++ {
		seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#de"), 2) // A active in Brussels
		seedHeard(t, srv, "ffff", scopeMatched("#be"), 1)              // be heard only in San Francisco
		seedHeard(t, srv, "eeee", scopeMatched("#fr"), 2)              // fr heard in Brussels
	}

	row := findScopeAuditRow(t, getScopeAudit(t, router, "?region=BRU").Repeaters, testFullPubkeyA)
	if !reflect.DeepEqual(row.NotObserved, []string{"fr"}) || !reflect.DeepEqual(row.NoEvidence, []string{"be"}) {
		t.Errorf("region=BRU: notObserved = %v, noEvidence = %v, want [fr] and [be]", row.NotObserved, row.NoEvidence)
	}
	all := findScopeAuditRow(t, getScopeAudit(t, router, "").Repeaters, testFullPubkeyA)
	if !reflect.DeepEqual(all.NotObserved, []string{"be", "fr"}) {
		t.Errorf("no region: notObserved = %v, want [be fr]", all.NotObserved)
	}
}

func TestScopeTransport_RegionNobodyCarriedIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	insertDeclared(t, srv, testFullPubkeyA, time.Now().UTC().Format(time.RFC3339), "be,bx,fr", 0)
	addRepeater(t, srv, testFullPubkeyA, "Alpha")
	addRepeater(t, srv, testFullPubkeyB, "Bravo")
	seedN(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 2)
	seedN(t, srv, testFullPubkeyB[:4], scopeMatched("#fr"), 2)

	a := transportRow(t, getScopeTransport(t, router, "").Repeaters, testFullPubkeyA)
	if !reflect.DeepEqual(a.NotObserved, []string{"fr"}) || !reflect.DeepEqual(a.NoEvidence, []string{"bx"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [fr] and [bx]", a.NotObserved, a.NoEvidence)
	}
}

// The transport row half needs two credited packets as well.
func TestScopeTransport_RepeaterOnOnePacketIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	insertDeclared(t, srv, testFullPubkeyA, time.Now().UTC().Format(time.RFC3339), "be,fr", 0)
	addRepeater(t, srv, testFullPubkeyA, "Alpha")
	addRepeater(t, srv, testFullPubkeyB, "Bravo")
	seedN(t, srv, testFullPubkeyA[:4], scopeMatched("#be"), 1)
	seedN(t, srv, testFullPubkeyB[:4], scopeMatched("#fr"), 2)

	a := transportRow(t, getScopeTransport(t, router, "").Repeaters, testFullPubkeyA)
	if len(a.NotObserved) != 0 || !reflect.DeepEqual(a.NoEvidence, []string{"fr"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [] and [fr]", a.NotObserved, a.NoEvidence)
	}
}
