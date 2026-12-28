package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDamageLength(t *testing.T) {
	check := func(pt, n int, want bool) {
		t.Helper()
		raw := fmt.Sprintf("%02X01AB", pt<<2|1) + strings.Repeat("AA", n)
		d, err := DecodePacket(raw, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		p := BuildPacketData(&MQTTPacketMessage{Raw: raw}, d, "obs", "", nil)
		if got := strings.Contains(p.DecodedJSON, `"damaged":"length"`); got != want {
			t.Errorf("type %d, length %d: got %s, want damaged=%v", pt, n, p.DecodedJSON, want)
		}
		if want && pathHopsTransmitted(p) {
			t.Errorf("type %d, length %d: counted payload bytes as relays", pt, n)
		}
	}
	for pt, minLen := range map[int]int{0: 20, 1: 20, 2: 20, 5: 19, 6: 19, 7: 51, 8: 20} {
		check(pt, minLen-16, true)
		check(pt, minLen-1, true)
		check(pt, minLen, false)
		check(pt, minLen+1, true)
		check(pt, minLen+16, false)
	}
	for _, pt := range []int{12, 13, 14} {
		check(pt, 20, true)
	}
	for _, pt := range []int{3, 4, 9, 10, 11, 15} {
		check(pt, 5, false)
	}
}

func TestDamageIngest(t *testing.T) {
	s := newTestStore(t)
	// A flood RESPONSE. Changing only the route or hearing it twice is fine.
	body := strings.Repeat("11", 18)
	first := "0501AB" + body + "1234"
	original := ComputeContentHash(first)
	send := func(raw, kind, of string) {
		t.Helper()
		m := &mockMessage{topic: "meshcore/AAA/obs/packets", payload: []byte(`{"raw":"` + raw + `"}`)}
		handleMessage(s, "test", MQTTSource{}, m, nil, nil, &Config{})
		var stored string
		if err := s.db.QueryRow("SELECT decoded_json FROM transmissions WHERE hash=?", ComputeContentHash(raw)).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		var got struct{ Damaged, DamagedOf string }
		if err := json.Unmarshal([]byte(stored), &got); err != nil {
			t.Fatal(err)
		}
		if got.Damaged != kind || got.DamagedOf != of {
			t.Errorf("%s: stored %s, want %q of %q", raw, stored, kind, of)
		}
	}
	send(first, "", "")
	send("0500"+body+"1234", "", "")
	send("0500"+body+"12FF", "tail", original)
	send("0500"+body+"12FF", "tail", original)
	send("0500"+body+"FFFF", "tail", original)
	send("0900"+body+"FFFF", "", "") // same bytes but TXT_MSG
	send("0500"+body+"12", "length", "")
	send("0500"+body+"12", "length", "")

	// Perf counts distinct inserted transmissions, not observations.
	path := t.TempDir() + "/stats.json"
	t.Setenv("CORESCOPE_INGESTOR_STATS", path)
	t.Cleanup(StartStatsFileWriter(s, 10*time.Millisecond))
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if b, err := os.ReadFile(path); err == nil {
			var snap struct{ DamagedLength, DamagedTail int }
			if err := json.Unmarshal(b, &snap); err != nil {
				t.Fatal(err)
			}
			if snap.DamagedLength != 1 || snap.DamagedTail != 2 {
				t.Fatalf("wrong damage totals: %+v", snap)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stats file never published")
}

func TestDamageSurvivesChannelBackfill(t *testing.T) {
	s := newTestStore(t)
	key := deriveHashtagChannelKey("#test")
	raw := grpTxtFrame(t, key, "Test: hello")
	hb, _ := channelKeyHashByte(key)
	id := insertTx(t, s, raw, 5, fmt.Sprintf("enc_%02X", hb),
		`{"type":"GRP_TXT","damaged":"tail","damagedOf":"0011223344556677"}`, nil)
	b := newTestBackfiller(s, map[string]string{"#test": key}, nil)
	if err := b.runKind(context.Background(), keyBackfillKindChannel); err != nil {
		t.Fatal(err)
	}
	got := colOf(t, s, "decoded_json", id)
	if !strings.Contains(got, `"type":"CHAN"`) || !strings.Contains(got, `"damaged":"tail"`) || !strings.Contains(got, `"damagedOf":"0011223344556677"`) {
		t.Errorf("expected decrypted channel with original damage metadata, got %s", got)
	}
}

func TestDamageIgnoresObserverHexFormatting(t *testing.T) {
	s := newTestStore(t)
	body := strings.Repeat("11", 18)
	first := "0500" + body + "1234"
	for _, raw := range []string{"05 00 " + body + " 1234", first, "05 00 " + body + " 12FF"} {
		m := &mockMessage{topic: "meshcore/AAA/obs/packets", payload: []byte(`{"raw":"` + raw + `"}`)}
		handleMessage(s, "test", MQTTSource{}, m, nil, nil, &Config{})
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM transmissions").Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected two distinct transmissions, got %d, err=%v", count, err)
	}
	var stored string
	for _, suffix := range []string{"1234", "12FF"} {
		if err := s.db.QueryRow("SELECT decoded_json FROM transmissions WHERE hash=?", ComputeContentHash("0500"+body+suffix)).Scan(&stored); err != nil {
			t.Errorf("missing canonical transmission ending in %s: %v", suffix, err)
			continue
		}
		var got struct{ Damaged, DamagedOf string }
		if err := json.Unmarshal([]byte(stored), &got); err != nil {
			t.Fatal(err)
		}
		if suffix == "1234" && got.Damaged != "" {
			t.Errorf("formatting alone flagged as damage: %s", stored)
		}
		if suffix == "12FF" && (got.Damaged != "tail" || got.DamagedOf != ComputeContentHash(first)) {
			t.Errorf("tail copy missing canonical link: %s", stored)
		}
	}
}
