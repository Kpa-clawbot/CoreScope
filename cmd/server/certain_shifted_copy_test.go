package main

import (
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// A shifted copy (#2569): a flood RESPONSE heard clean through hop AB, then a
// copy whose path byte over-claims one hop, so the payload's first byte (40,
// chC's unique prefix) reads as a second hop. What is left still decodes, so
// decodeFailed cannot tell; only the clean copy proves the frame corrupted.
func TestShiftedCopyIsNoEvidence(t *testing.T) {
	const payload = "40" + "0102030405060708090A0B0C0D0E0F"
	at := time.Date(2026, 11, 11, 5, 45, 23, 0, time.UTC)
	pt := 1 // RESPONSE
	mk := func(id int, raw string, seen time.Time) *StoreTx {
		return &StoreTx{ID: id, RawHex: raw, PayloadType: &pt, FirstSeen: seen.Format(time.RFC3339)}
	}
	for _, c := range []struct {
		name      string
		withClean bool
	}{
		{"clean copy seen first", true},
		{"no clean copy: nothing proves it", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, pm := chStore(), chPM()
			s.shiftedCopies = packetpath.NewShiftedCopies(16)
			if c.withClean {
				clean := mk(1, "0501AB"+payload, at)
				s.markShiftedCopy(clean)
				if clean.noEvidence() {
					t.Fatal("clean copy marked")
				}
			}
			tx := mk(2, "0502AB"+payload, at.Add(15*time.Second))
			s.markShiftedCopy(tx)
			if tx.shiftedCopy != c.withClean {
				t.Fatalf("shiftedCopy = %v", tx.shiftedCopy)
			}
			obs := &StoreObs{PathJSON: `["AB","40"]`}
			obs.relayHopHexLen = observedRelayHopHexLen(tx.RawHex, obs.PathJSON)
			tx.Observations = []*StoreObs{obs}
			s.indexResolvedPathHops(tx, []string{chC}, map[string]bool{}, pm, obs)
			evidence := !c.withClean
			if heard := s.certainHeard[chC] != ""; heard != evidence {
				t.Errorf("fake hop heard = %v; want %v", heard, evidence)
			}
			if got := certainFor(tx, chC, pm); got != evidence {
				t.Errorf("certainFor = %v; want %v", got, evidence)
			}
			if !evidence {
				assertCertainRelay(t, s, chC, "")
			}
		})
	}
}
