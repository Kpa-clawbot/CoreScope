package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"
)

// RF Health takes a comma list of regions, like the other region filters.
func TestMetricsSummaryMultiRegion(t *testing.T) {
	srv, router := setupTestServer(t)
	now := time.Now().UTC()
	if _, err := srv.db.conn.Exec(`INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count)
		VALUES ('obs3', 'Observer Three', 'LAX', ?, '2026-01-01T00:00:00Z', 1)`, now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	for _, obs := range []string{"obs1", "obs2", "obs3"} {
		if _, err := srv.db.conn.Exec(`INSERT INTO observer_metrics (observer_id, timestamp, noise_floor) VALUES (?, ?, ?)`,
			obs, now.Add(-time.Hour).Format(time.RFC3339), -110.0); err != nil {
			t.Fatal(err)
		}
	}
	get := func(region string) []string {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/observers/metrics/summary?window=24h&region="+region, nil))
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var resp MetricsSummaryResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, o := range resp.Observers {
			ids[o.ObserverID] = true
		}
		var out []string
		for _, id := range []string{"obs1", "obs2", "obs3"} {
			if ids[id] {
				out = append(out, id)
			}
		}
		return out
	}
	if got := fmt.Sprint(get("SJC,SFO")); got != "[obs1 obs2]" {
		t.Errorf("region=SJC,SFO -> %s, want [obs1 obs2]", got)
	}
	if got := fmt.Sprint(get("sjc")); got != "[obs1]" {
		t.Errorf("region=sjc -> %s, want [obs1]", got)
	}
	if got := fmt.Sprint(get("All")); got != "[obs1 obs2 obs3]" {
		t.Errorf("region=All -> %s, want all three", got)
	}
}
