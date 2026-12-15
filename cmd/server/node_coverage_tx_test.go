package main

import "testing"

func TestNodeAnalyticsObserverCoverageSignal(t *testing.T) {
	report := func(direction string, snr, rssi float64) *StoreObs {
		return &StoreObs{ObserverID: "fixture", Direction: direction, SNR: &snr, RSSI: &rssi}
	}
	for _, tc := range []struct {
		name              string
		first, last       *StoreObs
		wantSNR, wantRSSI any
	}{
		{"rx-then-tx", report("rx", -8, -110), report("tx", 30, -10), -8.0, -110.0},
		{"tx-only", report("tx", 30, -10), report("tx", 20, -15), nil, nil},
		{"unmarked", report("", -12, -100), report("rx", -8, -110), -10.0, -105.0},
		{"tx-then-zero-rx", report("tx", 30, -10), report("rx", 0, -110), 0.0, -110.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps := setupCoverageStore(t, 2)
			ps.mu.Lock()
			for i, obs := range []*StoreObs{tc.first, tc.last} {
				p := ps.packets[i]
				p.Observations = []*StoreObs{obs}
				pickBestObservation(p)
			}
			first, last := ps.packets[0].FirstSeen, ps.packets[1].FirstSeen
			ps.mu.Unlock()

			a, err := ps.GetNodeAnalytics(coverageNodePK, 7)
			if err != nil || a == nil {
				t.Fatalf("GetNodeAnalytics failed: %v", err)
			}
			if len(a.ObserverCoverage) != 1 {
				t.Fatalf("observerCoverage = %+v, want one observer", a.ObserverCoverage)
			}
			got := a.ObserverCoverage[0]
			if got.ObserverID != "fixture" || got.PacketCount != 2 || got.FirstSeen != first || got.LastSeen != last {
				t.Errorf("coverage = %+v, want both fixture reports from %s to %s", got, first, last)
			}
			if got.AvgSnr != tc.wantSNR || got.AvgRssi != tc.wantRSSI {
				t.Errorf("avgSnr, avgRssi = %v, %v, want %v, %v", got.AvgSnr, got.AvgRssi, tc.wantSNR, tc.wantRSSI)
			}
		})
	}
}
