package main

import (
	"reflect"
	"testing"
	"time"
)

// A verdict needs evidence. "Declared but not observed" is a finding only when
// the window holds traffic for the region (somebody carried it) and for the
// repeater (it was credited with at least one packet). Otherwise the region is
// reported in noEvidence, which the page shows as neither green nor red.

func TestHandleScopeAuditRegionNobodyCarriedIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	pk := testFullPubkeyA
	insertDeclared(t, srv, pk, time.Now().UTC().Format(time.RFC3339), "be,bx", 0)
	recent := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	seedTransmissionRouteAt(t, srv.store, pk[:4], scopeMatched("#be"), RouteFlood, recent)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if len(row.NotObserved) != 0 {
		t.Errorf("notObserved = %v, want [] - nobody carried bx in the window, so its absence here proves nothing", row.NotObserved)
	}
	if !reflect.DeepEqual(row.NoEvidence, []string{"bx"}) {
		t.Errorf("noEvidence = %v, want [bx]", row.NoEvidence)
	}
	if row.AttributedPackets != 1 {
		t.Errorf("attributedPackets = %d, want 1", row.AttributedPackets)
	}
}

func TestHandleScopeAuditQuietRepeaterIsNoEvidence(t *testing.T) {
	srv, router := setupScopeAuditServer(t)
	quiet := testFullPubkeyA
	insertDeclared(t, srv, quiet, time.Now().UTC().Format(time.RFC3339), "be", 0)
	recent := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	// be had traffic in the window, carried by somebody else.
	seedTransmissionRouteAt(t, srv.store, "ffff", scopeMatched("#be"), RouteFlood, recent)

	row := getScopeAudit(t, router, "").Repeaters[0]
	if row.AttributedPackets != 0 {
		t.Fatalf("attributedPackets = %d, want 0", row.AttributedPackets)
	}
	if len(row.NotObserved) != 0 || !reflect.DeepEqual(row.NoEvidence, []string{"be"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [] and [be] - a repeater credited with no packet says nothing about any region", row.NotObserved, row.NoEvidence)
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
	recent := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	seedUnmatchedRawAt(t, srv.store, carrier[:4], realTransportFloodPacket, RouteTransportFlood, recent)
	seedUnmatchedRawAt(t, srv.store, carrier[:4], transportFloodPacketFor("fm-112", []byte{0x51, 0x52, 0x53, 0x54, 0x55}), RouteTransportFlood, recent)
	seedTransmissionRouteAt(t, srv.store, other[:4], scopeUnscoped(), RouteFlood, recent)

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
	seedHeard(t, srv, testFullPubkeyA[:4], scopeMatched("#de"), 2) // A active in Brussels
	seedHeard(t, srv, "ffff", scopeMatched("#be"), 1)              // be heard only in San Francisco
	seedHeard(t, srv, "eeee", scopeMatched("#fr"), 2)              // fr heard in Brussels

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
	recent := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	seedTransmissionRouteAt(t, srv.store, testFullPubkeyA[:4], scopeMatched("#be"), RouteFlood, recent)
	seedTransmissionRouteAt(t, srv.store, testFullPubkeyB[:4], scopeMatched("#fr"), RouteFlood, recent)

	a := transportRow(t, getScopeTransport(t, router, "").Repeaters, testFullPubkeyA)
	if !reflect.DeepEqual(a.NotObserved, []string{"fr"}) || !reflect.DeepEqual(a.NoEvidence, []string{"bx"}) {
		t.Errorf("notObserved = %v, noEvidence = %v, want [fr] and [bx]", a.NotObserved, a.NoEvidence)
	}
}
