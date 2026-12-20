package main

import (
	"testing"
	"time"
)

// An observer's TX copy is forwarding evidence on both backends (#2742): the
// forwarder scan must count a hop seen only in a TX copy, must not count a
// packet twice when the same hop is in its TX and RX copies, and must keep a
// legacy NULL direction. TestScopeAudit_ForwardingCountsObserverTX pins the
// numbers on SQLite; this pins Postgres to the same answer.
func TestPgScopeAuditForwardingCountsObserverTX(t *testing.T) {
	d := newDualTestDB(t)
	d.exec(t, `INSERT INTO observers (idx, id, name, iata, last_seen, first_seen) VALUES
		(1, 'obs-sfo', 'San Francisco', 'SFO', ?, ?), (2, 'obs-bru', 'Brussels', 'BRU', ?, ?)`,
		pgsISO(0), pgsISO(-time.Hour), pgsISO(0), pgsISO(-time.Hour))

	hopA, hopB := `["A1B2"]`, `["E5F6"]`
	for _, tx := range []struct {
		id    int
		scope string
	}{{1, "#be"}, {2, "#de"}, {3, "#be"}} {
		d.exec(t, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, code1, code2, scope_name)
			VALUES (?, 'AA', ?, ?, 1, 5, 1, '1234', '00', ?)`,
			tx.id, "scopetx"+string(rune('0'+tx.id)), pgsISO(time.Duration(tx.id)*time.Minute), tx.scope)
	}
	for _, o := range []struct {
		id, tx, observer int
		direction        interface{}
		path             string
	}{
		{1, 1, 1, "tx", hopA}, // SFO transmitted #be ...
		{2, 1, 2, "rx", hopA}, // ... and BRU heard it: one packet, not two
		{3, 2, 1, "tx", hopB}, // #de exists only as SFO's TX copy
		{4, 3, 1, nil, hopA},  // legacy row recorded before direction
	} {
		d.exec(t, `INSERT INTO observations (id, transmission_id, observer_idx, direction, path_json, timestamp)
			VALUES (?, ?, ?, ?, ?, ?)`, o.id, o.tx, o.observer, o.direction, o.path, pgsEpoch(time.Duration(o.id)*time.Minute))
	}

	targets := []string{pgsNodeA, pgsNodeC} // prefixes A1B2 and E5F6
	since := pgsISO(-time.Hour)
	for _, tc := range []struct {
		regions        []string
		wantBE, wantDE int
	}{
		{nil, 2, 1},
		{[]string{"SFO"}, 2, 1},
		{[]string{"BRU"}, 1, 0},
	} {
		type result struct {
			Aggs     map[string]*scopeAuditTargetAgg
			Evidence map[string]int
		}
		got := requireSame(t, d, "ScopeAuditForwardingHeardIn", func(db *DB) (result, error) {
			aggs, evidence, err := NewPacketStore(db, &PacketStoreConfig{}).ScopeAuditForwardingHeardIn(since, targets, tc.regions)
			return result{aggs, evidence}, err
		})
		var gotBE, gotDE int64
		if a := got.Aggs[pgsNodeA]; a != nil && a.scopes["be"] != nil {
			gotBE = a.scopes["be"].Packets
		}
		if c := got.Aggs[pgsNodeC]; c != nil && c.scopes["de"] != nil {
			gotDE = c.scopes["de"].Packets
		}
		if gotBE != int64(tc.wantBE) || got.Evidence["be"] != tc.wantBE {
			t.Errorf("regions=%v: #be packets %d evidence %d, want %d", tc.regions, gotBE, got.Evidence["be"], tc.wantBE)
		}
		if gotDE != int64(tc.wantDE) || got.Evidence["de"] != tc.wantDE {
			t.Errorf("regions=%v: #de packets %d evidence %d, want %d (the TX-only copy)", tc.regions, gotDE, got.Evidence["de"], tc.wantDE)
		}
	}
}
