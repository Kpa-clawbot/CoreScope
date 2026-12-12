package main

import (
	"fmt"
	"testing"
	"time"
)

// insertMetric writes one observer_metrics row with tx/rx counters and
// packets_recv/recv_errors.
func insertMetric(t *testing.T, db *DB, obs, ts string, tx, rx, recv, errs int) {
	t.Helper()
	_, err := db.conn.Exec(`INSERT INTO observer_metrics (observer_id, timestamp, tx_air_secs, rx_air_secs, packets_recv, recv_errors)
		VALUES (?, ?, ?, ?, ?, ?)`, obs, ts, tx, rx, recv, errs)
	if err != nil {
		t.Fatal(err)
	}
}

// The hour in progress must be the rate over the minutes it covers, not its
// busy seconds divided by a full hour.
func TestObserverMetricsPartialHourUsesCoveredTime(t *testing.T) {
	db := setupTestDB(t)
	base := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	tx, rx := 0, 0
	// 10:00..11:10 every 5 min: 3 s TX and 6 s RX per 5 min = 1% and 2%.
	for m := 0; m <= 70; m += 5 {
		insertMetric(t, db, "obs_p", base.Add(time.Duration(m)*time.Minute).Format(time.RFC3339), tx, rx, 0, 0)
		tx += 3
		rx += 6
	}
	m, _, err := db.GetObserverMetrics("obs_p", "", "", "1h", 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 {
		t.Fatalf("expected 2 hourly points, got %d", len(m))
	}
	for i, want := range []float64{1, 1} {
		if m[i].TxAirtimePct == nil || *m[i].TxAirtimePct != want {
			t.Errorf("point %d (%s) tx = %v, want %v", i, m[i].Timestamp, pctOrNil(m[i].TxAirtimePct), want)
		}
	}
	if last := m[1]; last.RxAirtimePct == nil || *last.RxAirtimePct != 2 {
		t.Errorf("partial hour rx = %v, want 2", pctOrNil(last.RxAirtimePct))
	}
}

// Two reboots inside one hour are two reboots, and the reboot after a short
// outage is found at 5m resolution as well as at 1h.
func TestObserverMetricsRebootsMatchAcrossResolutions(t *testing.T) {
	db := setupTestDB(t)
	rows := []struct {
		ts     string
		tx, rx int
	}{
		{"2026-04-05T10:00:00Z", 500, 900},
		{"2026-04-05T10:05:00Z", 510, 920},
		{"2026-04-05T10:10:00Z", 2, 4}, // reboot 1
		{"2026-04-05T10:15:00Z", 12, 24},
		{"2026-04-05T10:20:00Z", 22, 44},
		{"2026-04-05T10:25:00Z", 1, 2}, // reboot 2, same hour
		{"2026-04-05T10:30:00Z", 9, 20},
		{"2026-04-05T10:35:00Z", 19, 40},
		// outage of 50 minutes, the device restarts during it
		{"2026-04-05T11:25:00Z", 3, 5}, // reboot 3
		{"2026-04-05T11:30:00Z", 13, 25},
	}
	for _, r := range rows {
		insertMetric(t, db, "obs_r", r.ts, r.tx, r.rx, 0, 0)
	}
	want := []string{"2026-04-05T10:10:00Z", "2026-04-05T10:25:00Z", "2026-04-05T11:25:00Z"}
	for _, res := range []string{"5m", "1h"} {
		_, reboots, err := db.GetObserverMetrics("obs_r", "", "", res, 300)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(reboots) != fmt.Sprint(want) {
			t.Errorf("%s reboots = %v, want %v", res, reboots, want)
		}
	}
	m, _, err := db.GetObserverMetrics("obs_r", "", "", "1h", 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || !m[0].IsReboot || !m[1].IsReboot {
		t.Fatalf("both hourly points must be marked as reboot buckets: %+v", m)
	}
	// 11:00 bucket: only 11:25->11:30 carries a rate, 10 s TX in 300 s.
	if m[1].TxAirtimePct == nil || *m[1].TxAirtimePct != 3.33 {
		t.Errorf("11:00 tx = %v, want 3.33", pctOrNil(m[1].TxAirtimePct))
	}
}

// The receive error rate of an hourly point covers all its intervals.
func TestObserverMetricsHourlyErrorRate(t *testing.T) {
	db := setupTestDB(t)
	insertMetric(t, db, "obs_e", "2026-04-05T10:00:00Z", 0, 0, 100, 0)
	insertMetric(t, db, "obs_e", "2026-04-05T10:05:00Z", 0, 0, 190, 10)
	insertMetric(t, db, "obs_e", "2026-04-05T10:10:00Z", 0, 0, 290, 10)
	m, _, err := db.GetObserverMetrics("obs_e", "", "", "1h", 300)
	if err != nil {
		t.Fatal(err)
	}
	// 10 errors over 190 receptions + 10 errors = 5%.
	if len(m) != 1 || m[0].RecvErrorRate == nil || *m[0].RecvErrorRate != 5 {
		t.Fatalf("hourly error rate = %+v, want 5", m)
	}
}

// At 1h an interval longer than two buckets carries no rate; a shorter
// outage without a reboot is a rate over the time it covers.
func TestObserverMetricsHourlyGaps(t *testing.T) {
	db := setupTestDB(t)
	// 50-minute outage, no reboot: 30 s TX over 3000 s = 1%.
	insertMetric(t, db, "obs_g", "2026-04-05T10:00:00Z", 100, 100, 0, 0)
	insertMetric(t, db, "obs_g", "2026-04-05T10:50:00Z", 130, 160, 0, 0)
	// 2 h 10 min outage, counters still rising: no rate for that bucket.
	insertMetric(t, db, "obs_g", "2026-04-05T13:00:00Z", 900, 900, 0, 0)
	m, reboots, err := db.GetObserverMetrics("obs_g", "", "", "1h", 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(reboots) != 0 || len(m) != 2 {
		t.Fatalf("got %d points, reboots %v; want 2 points, no reboots", len(m), reboots)
	}
	if m[0].TxAirtimePct == nil || *m[0].TxAirtimePct != 1 || m[0].RxAirtimePct == nil || *m[0].RxAirtimePct != 2 {
		t.Errorf("10:00 tx/rx = %v/%v, want 1/2", pctOrNil(m[0].TxAirtimePct), pctOrNil(m[0].RxAirtimePct))
	}
	if m[1].TxAirtimePct != nil || m[1].RxAirtimePct != nil {
		t.Errorf("13:00 after a 2h10m gap: tx/rx = %v/%v, want nil", pctOrNil(m[1].TxAirtimePct), pctOrNil(m[1].RxAirtimePct))
	}
}

// 30 days of 5-minute samples at 1h resolution: the largest RF Health range.
func BenchmarkObserverMetricsHourly30d(b *testing.B) {
	db := setupTestDB(b)
	base := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	tx := 0
	for i := 0; i < 30*288; i++ {
		db.conn.Exec(`INSERT INTO observer_metrics (observer_id, timestamp, tx_air_secs, rx_air_secs, packets_recv, recv_errors)
			VALUES ('obs_b', ?, ?, ?, ?, ?)`, base.Add(time.Duration(i)*5*time.Minute).Format(time.RFC3339), tx, 2*tx, 10*i, i)
		tx += 3
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := db.GetObserverMetrics("obs_b", "", "", "1h", 300); err != nil {
			b.Fatal(err)
		}
	}
}
