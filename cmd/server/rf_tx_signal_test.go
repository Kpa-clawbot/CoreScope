package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// A transmitter's report counts as traffic, but its readings are not
// reception samples. Reports predating direction metadata still qualify.
func TestAnalyticsRFExcludesTXSignals(t *testing.T) {
	const first, last = "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"
	report := func(id, direction string, snr, rssi float64) *StoreObs {
		return &StoreObs{ObserverID: id, Direction: direction, SNR: &snr, RSSI: &rssi}
	}
	mixed := rtxTx(1, RouteFlood, PayloadADVERT, first,
		report("a", "tx", 10, -30), report("b", "rx", -8, -100), report("c", "", -4, -90))
	txOnly := rtxTx(2, RouteFlood, PayloadGRP_TXT, last, report("a", "tx", 12, -20))
	mixed.RawHex, txOnly.RawHex = "0102", "030405"
	s := rtxStore(mixed, txOnly)
	s.byTxID = map[int]*StoreTx{1: mixed, 2: txOnly}
	s.byObserver = make(map[string][]*StoreObs)
	for _, tx := range s.packets {
		for _, obs := range tx.Observations {
			s.byObserver[obs.ObserverID] = append(s.byObserver[obs.ObserverID], obs)
		}
	}
	s.regionObsCache = map[string]map[string]bool{"REG": {"a": true, "b": true, "c": true}}
	s.regionObsCacheTime = time.Now()

	for name, region := range map[string]string{"global": "", "regional": "REG"} {
		t.Run(name, func(t *testing.T) {
			got := rfSignalResult(t, s, region)
			if got.TotalAllPackets != 4 || got.TotalTransmissions != 2 || got.TimeSpanHours != 1 {
				t.Errorf("want 4 reports and 2 hashes spanning 1 hour, got %d, %d, %v", got.TotalAllPackets, got.TotalTransmissions, got.TimeSpanHours)
			}
			wantHours := []HourlyCount{{Hour: first[:13], Count: 1}, {Hour: last[:13], Count: 1}}
			if !slices.Equal(got.PacketsPerHour, wantHours) || len(got.PayloadTypes) != 2 || got.MaxPacketSize != 3 {
				t.Errorf("traffic must include both hashes: hours=%v types=%v maxSize=%d", got.PacketsPerHour, got.PayloadTypes, got.MaxPacketSize)
			}
			if got.TotalPackets != 2 || got.SNR.Avg != -6 || got.RSSI.Avg != -95 {
				t.Errorf("want 2 samples averaging -6/-95, got %d at %v/%v", got.TotalPackets, got.SNR.Avg, got.RSSI.Avg)
			}
			if got.SnrValues.Min != -8 || got.SnrValues.Max != -4 || got.RssiValues.Min != -100 || got.RssiValues.Max != -90 {
				t.Errorf("unexpected histogram ranges: SNR %v..%v RSSI %v..%v", got.SnrValues.Min, got.SnrValues.Max, got.RssiValues.Min, got.RssiValues.Max)
			}
			wantType := PayloadTypeSignal{Name: "ADVERT", Count: 2, Avg: -6, Min: -8, Max: -4}
			if !slices.Equal(got.SnrByType, []PayloadTypeSignal{wantType}) {
				t.Errorf("snrByType = %v, want only %v", got.SnrByType, wantType)
			}
			wantTime := SignalOverTimeEntry{Hour: first[:13], Count: 2, AvgSnr: -6}
			if !slices.Equal(got.SignalOverTime, []SignalOverTimeEntry{wantTime}) {
				t.Errorf("signalOverTime = %v, want only %v", got.SignalOverTime, wantTime)
			}
			points := got.ScatterData
			if len(points) != 2 || !slices.Contains(points, ScatterPoint{SNR: -8, RSSI: -100}) || !slices.Contains(points, ScatterPoint{SNR: -4, RSSI: -90}) {
				t.Errorf("scatterData = %v, want RX and unmarked reports", points)
			}
		})
	}
}

func TestAnalyticsRFLegacyExcludesTXSignals(t *testing.T) {
	legacy := func(hash, direction string, snr, rssi float64) *StoreTx {
		return &StoreTx{Hash: hash, Direction: direction, SNR: &snr, RSSI: &rssi, FirstSeen: "2026-01-01T10:00:00Z"}
	}
	s := rtxStore(legacy("a", "tx", 10, -30), legacy("b", "rx", -8, -100), legacy("c", "", -4, -90))
	got := rfSignalResult(t, s, "")
	if got.TotalAllPackets != 3 || got.TotalTransmissions != 3 || len(got.PacketsPerHour) != 1 || got.PacketsPerHour[0].Count != 3 {
		t.Errorf("want 3 legacy reports and hashes in one hour, got %d, %d, %v", got.TotalAllPackets, got.TotalTransmissions, got.PacketsPerHour)
	}
	if got.TotalPackets != 2 || got.SNR.Avg != -6 || got.RSSI.Avg != -95 {
		t.Errorf("want 2 legacy samples averaging -6/-95, got %d at %v/%v", got.TotalPackets, got.SNR.Avg, got.RSSI.Avg)
	}
}

func rfSignalResult(t *testing.T, s *PacketStore, region string) RFAnalyticsResponse {
	t.Helper()
	if s.rfCache == nil {
		s.rfCache = make(map[string]*cachedResult)
	}
	data, err := json.Marshal(s.GetAnalyticsRF(region, ""))
	if err != nil {
		t.Fatal(err)
	}
	var got RFAnalyticsResponse
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}
