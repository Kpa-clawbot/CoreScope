package main

import (
	"testing"

	"github.com/meshcore-analyzer/lora"
)

func TestParseRadioPreset(t *testing.T) {
	p, ok := parseRadioPreset("869.618,62.5,8,8")
	if !ok || p.FreqHz != 869.618e6 || p.BWkHz != 62.5 || p.SF != 8 || p.CR != 8 || p.Preamble != 32 {
		t.Fatalf("parseRadioPreset = %+v %v", p, ok)
	}
	for _, bad := range []string{"", "869.6,62.5,8", "869.6,62.5,8,4", "869.6,62.5,8,9", "869.6,62.5,13,5", "869.6,0,8,5", "x,62.5,8,5",
		// outside what firmware `set radio` accepts, or not finite
		"869.6,1500,8,5", "869.6,5,8,5", "100,62.5,8,5", "3000,62.5,8,5", "NaN,62.5,8,5", "869.6,Inf,8,5"} {
		if _, ok := parseRadioPreset(bad); ok {
			t.Errorf("parseRadioPreset(%q) accepted", bad)
		}
	}
}

func TestMostReportedPreset(t *testing.T) {
	// Three spellings of one setting count as one (canonicalRadio).
	p, ok := mostReportedPreset([]string{
		"869.618,62.5,8,8", "869.617981,62.5,8,8", "869.6179809,62.5,8,8",
		"869.6179809,62.5,8,5", "869.617981,62.5,8,5", "433.65,62.5,8,8", "garbage",
	})
	if !ok || p.CR != 8 || p.FreqHz != 869.618e6 {
		t.Fatalf("mostReportedPreset = %+v %v, want 869.618 MHz CR 8", p, ok)
	}
	if _, ok := mostReportedPreset([]string{"", "garbage"}); ok {
		t.Error("no usable radio must report ok=false")
	}
	// The vote is on bw/sf/cr: CR 8 on two frequencies (3 votes) beats CR 5
	// on one (2 votes), and takes the frequency most of its group reports.
	p, ok = mostReportedPreset([]string{
		"869.618,62.5,8,8", "869.618,62.5,8,8", "433.65,62.5,8,8",
		"869.618,62.5,8,5", "869.618,62.5,8,5",
	})
	if !ok || p.CR != 8 || p.FreqHz != 869.618e6 {
		t.Errorf("split frequencies = %+v %v, want CR 8 at 869.618 MHz", p, ok)
	}
	// A tie goes to the lowest bw/sf/cr, whatever the input order.
	a, _ := mostReportedPreset([]string{"869.618,62.5,8,8", "869.618,62.5,8,5"})
	b, _ := mostReportedPreset([]string{"869.618,62.5,8,5", "869.618,62.5,8,8"})
	if a != b || a.CR != 5 {
		t.Errorf("tie = %+v / %+v, want CR 5 both", a, b)
	}
}

func insertObserverRadio(t *testing.T, db *DB, id, radio string, inactive int) {
	t.Helper()
	if _, err := db.conn.Exec(`INSERT INTO observers (id, name, radio, inactive) VALUES (?, ?, ?, ?)`, id, id, radio, inactive); err != nil {
		t.Fatal(err)
	}
}

// Without a configured preset, the airtime share uses the setting most
// active observers report; a configured field still wins.
func TestResolveLoRaPresetFromObservers(t *testing.T) {
	db := setupTestDB(t)
	insertObserverRadio(t, db, "o1", "869.618,62.5,8,8", 0)
	insertObserverRadio(t, db, "o2", "869.617981,62.5,8,8", 0)
	insertObserverRadio(t, db, "o3", "869.618,62.5,8,5", 0)
	// Inactive observers do not vote.
	insertObserverRadio(t, db, "o4", "869.618,62.5,8,5", 1)
	insertObserverRadio(t, db, "o5", "869.618,62.5,8,5", 1)

	store := newRelayAirtimeShareTestStore([]*StoreTx{makeRelayAirtimeTx(1, PayloadADVERT, 100, 1, "ad01")})
	setRelayHops(store.packets[0], "01")
	store.db = db

	p, src := store.resolveLoRaPreset()
	if p.CR != 8 || p.SF != 8 || p.BWkHz != 62.5 || src != presetSourceObservers {
		t.Fatalf("observer preset = %+v (%s), want SF 8 / CR 8 from observers", p, src)
	}

	result := store.computeRelayAirtimeShare(TimeWindow{})
	pr := result["preset"].(presetResponse)
	if pr.CR != 8 || pr.Source != presetSourceObservers {
		t.Errorf("response preset = %+v, want cr 8 from observers", pr)
	}
	if got, want := result["total_score"].(int64), int64(lora.TimeOnAir(100, p)); got != want {
		t.Errorf("total_score = %d, want ToA at CR 8 = %d", got, want)
	}

	store.config = &Config{Analytics: &AnalyticsConfig{LoRaPreset: &LoRaPresetConfig{CR: 5}}}
	p, src = store.resolveLoRaPreset()
	if p.CR != 5 || p.FreqHz != 869.618e6 || src != presetSourceConfig {
		t.Errorf("configured cr = %+v (%s), want CR 5 from config, freq from observers", p, src)
	}

	// A configured freq alone is a caption: ToA still comes from observers.
	store.config = &Config{Analytics: &AnalyticsConfig{LoRaPreset: &LoRaPresetConfig{FreqHz: 868e6}}}
	p, src = store.resolveLoRaPreset()
	if p.FreqHz != 868e6 || p.CR != 8 || src != presetSourceObservers {
		t.Errorf("configured freq only = %+v (%s), want freq 868 MHz, CR 8, source observers", p, src)
	}

	store.config = nil
	store.db = setupTestDB(t)
	p, src = store.resolveLoRaPreset()
	if p != defaultLoRaPreset() || src != presetSourceDefault {
		t.Errorf("no reports = %+v (%s), want the default", p, src)
	}
}
