package main

import (
	"testing"
	"time"
)

// A frame the decoder rejected is corrupted, and so is its path: a flipped
// path-length byte (seen live: 0x36 instead of 0x06) turns the advert's key
// and signature into "hops", leaving a payload "too short for advert". Hops
// that happen to match a unique prefix must not make that node heard.
func TestUndecodableFrameIsNoEvidence(t *testing.T) {
	at := time.Date(2026, 11, 28, 12, 16, 34, 0, time.UTC)
	for _, c := range []struct {
		name, decoded string
		evidence      bool
	}{
		{"too short advert", `{"type":"ADVERT","raw":"a674","error":"too short for advert"}`, false},
		{"too short group text", `{"type":"GRP_TXT","error":"too short"}`, false},
		{"escaped error key", `{"type":"ADVERT","error":"too short for advert"}`, false},
		{"decoded advert", `{"type":"ADVERT","pubKey":"` + chA + `"}`, true},
		{"empty error is no failure", `{"type":"GRP_TXT","error":""}`, true},
		{"error inside message text", `{"type":"GRP_TXT","text":"\"error\" here"}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, pm := chStore(), chPM()
			tx := chTx(1, 1, PayloadADVERT, 1, at)
			obs := chObservation(tx, chC)
			tx.DecodedJSON = c.decoded
			if got := tx.decodeFailed(); got == c.evidence {
				t.Fatalf("decodeFailed = %v", got)
			}
			s.indexResolvedPathHops(tx, []string{chC}, map[string]bool{}, pm, obs)
			if heard := s.certainHeard[chC] != ""; heard != c.evidence {
				t.Errorf("relay hop heard = %v; want %v", heard, c.evidence)
			}
			if got := certainFor(tx, chC, pm); got != c.evidence {
				t.Errorf("certainFor = %v; want %v", got, c.evidence)
			}
			if !c.evidence {
				assertCertainRelay(t, s, chC, "")
			}
		})
	}
}
