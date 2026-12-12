package main

import (
	"testing"
	"time"
)

// A noise floor of 0 is the firmware's value before its first calibration
// (RadioLibWrappers.cpp), not a reading: the server reads it as no value.
func TestNoiseFloorZeroIsNoReading(t *testing.T) {
	db := setupTestDB(t)
	seedTestData(t, db)

	now := time.Now().UTC().Truncate(time.Hour)
	at := func(m int) string { return now.Add(time.Duration(m-120) * time.Minute).Format(time.RFC3339) }
	ins := func(obs, ts string, nf float64) {
		if _, err := db.conn.Exec("INSERT INTO observer_metrics (observer_id, timestamp, noise_floor) VALUES (?, ?, ?)", obs, ts, nf); err != nil {
			t.Fatal(err)
		}
	}
	// obs1: two readings, then a restart reports 0 as the newest sample.
	ins("obs1", at(0), -112)
	ins("obs1", at(5), -108)
	ins("obs1", at(10), 0)
	// obs2: one reading.
	ins("obs2", at(0), -115)
	if _, err := db.conn.Exec("UPDATE observers SET noise_floor = 0 WHERE id = 'obs1'"); err != nil {
		t.Fatal(err)
	}

	since := now.Add(-24 * time.Hour).Format(time.RFC3339)
	summary, err := db.GetMetricsSummary(since, now)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]MetricsSummaryRow{}
	for _, s := range summary {
		byID[s.ObserverID] = s
	}
	o1 := byID["obs1"]
	if o1.MaxNF == nil || *o1.MaxNF != -108 {
		t.Errorf("obs1 max NF = %v, want -108 (0 is no reading)", o1.MaxNF)
	}
	if o1.AvgNF == nil || *o1.AvgNF != -110 {
		t.Errorf("obs1 avg NF = %v, want -110", o1.AvgNF)
	}
	if o1.CurrentNF != nil {
		t.Errorf("obs1 current NF = %v, want none (newest sample is 0)", *o1.CurrentNF)
	}
	if len(o1.Sparkline) != 3 || o1.Sparkline[2] != nil {
		t.Errorf("obs1 sparkline = %v, want 3 points with the last empty", o1.Sparkline)
	}
	// Sorted by max NF: obs1 (-108) before obs2 (-115); with 0 counted it
	// still is, so check the value, not only the order.
	if summary[0].ObserverID != "obs1" {
		t.Errorf("first row = %s, want obs1", summary[0].ObserverID)
	}

	raw, _, err := db.GetObserverMetrics("obs1", since, "", "5m", 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 3 || raw[2].NoiseFloor != nil {
		t.Errorf("5m series: want 3 samples with the last noise floor empty, got %+v", raw)
	}
	hourly, _, err := db.GetObserverMetrics("obs1", since, "", "1h", 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(hourly) != 1 || hourly[0].NoiseFloor == nil || *hourly[0].NoiseFloor != -108 {
		t.Errorf("1h bucket noise floor: want the last reading -108, got %+v", hourly)
	}

	obs, err := db.GetObserverByID("obs1")
	if err != nil {
		t.Fatal(err)
	}
	if obs.NoiseFloor != nil {
		t.Errorf("observer noise_floor = %v, want none", *obs.NoiseFloor)
	}
	list, err := db.GetObservers()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range list {
		if o.ID == "obs1" {
			found = true
			if o.NoiseFloor != nil {
				t.Errorf("observers list noise_floor = %v, want none", *o.NoiseFloor)
			}
		}
	}
	if !found {
		t.Fatal("obs1 missing from the observers list")
	}
}
