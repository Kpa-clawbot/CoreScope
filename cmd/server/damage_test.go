package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
)

func TestDamageEvidence(t *testing.T) {
	for _, tc := range []struct {
		decoded string
		reject  bool
	}{
		{`{"damaged":"length"}`, true},
		{`{"damag\u0065d":"length"}`, true},
		{`{"damaged":"tail"}`, false}, // the path is real
		{`{"text":"damaged"}`, false},
		{`{"text":"hello"}`, false},
	} {
		tx := &StoreTx{DecodedJSON: tc.decoded}
		if tx.noEvidence() != tc.reject {
			t.Errorf("wrong evidence decision for %s", tc.decoded)
		}
	}
}

func TestDamagePerfCounters(t *testing.T) {
	path := t.TempDir() + "/stats.json"
	t.Setenv("CORESCOPE_INGESTOR_STATS", path)
	if err := os.WriteFile(path, []byte(`{"damagedLength":3,"damagedTail":4}`), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	(&Server{}).handlePerfWriteSources(w, httptest.NewRequest("GET", "/api/perf/write-sources", nil))
	var got struct{ DamagedLength, DamagedTail int }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DamagedLength != 3 || got.DamagedTail != 4 {
		t.Fatalf("wrong damage counters: %s", w.Body)
	}
}
