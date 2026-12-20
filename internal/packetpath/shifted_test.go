package packetpath

import (
	"fmt"
	"testing"
	"time"
)

// A live pair (#2569): a flood RESPONSE heard clean, then a copy whose path
// byte read 0x36 (54 one-byte hops) instead of 0x45, heard 15 s later through
// another route. 44 payload bytes became "hops"; the 20 left decode cleanly.
const (
	shiftedClean   = "0542796C78E4D1F9ACFAEE8BDBDF83D850F76525873E76D21C48FDC782471299FE794B6B27201D2AE231C7537D2E2FBFA27FB9FED4303903F62C37433EB5A9EF0CA636EE9A14F1EC8E63"
	shiftedCorrupt = "0536EE6C78E4974AAA856C74D1F9ACFAEE8BDBDF83D850F76525873E76D21C48FDC782471299FE794B6B27201D2AE231C7537D2E2FBFA27FB9FED4303903F62C37433EB5A9EF0CA636EE9A14F1EC8E63"
	// The same corrupted copy, its path byte repaired (5 two-byte hops).
	shiftedRepaired = "0545EE6C78E4974AAA856C74D1F9ACFAEE8BDBDF83D850F76525873E76D21C48FDC782471299FE794B6B27201D2AE231C7537D2E2FBFA27FB9FED4303903F62C37433EB5A9EF0CA636EE9A14F1EC8E63"
)

var shiftedAt = time.Date(2026, 11, 11, 5, 45, 23, 0, time.UTC)

func TestShiftedCopies_LivePair(t *testing.T) {
	c := NewShiftedCopies(16)
	if c.Observe(shiftedClean, shiftedAt) {
		t.Fatal("first copy reported shifted")
	}
	if !c.Observe(shiftedCorrupt, shiftedAt.Add(15*time.Second)) {
		t.Fatal("corrupted copy not reported")
	}
	// Every observer's copy of the corrupted frame is reported, and the
	// clean packet heard again (any path) is not.
	if !c.Observe(shiftedCorrupt, shiftedAt.Add(16*time.Second)) {
		t.Error("second copy of the corrupted frame not reported")
	}
	if c.Observe(shiftedClean, shiftedAt.Add(17*time.Second)) {
		t.Error("clean frame heard again reported shifted")
	}
	if c.Observe(shiftedRepaired, shiftedAt.Add(18*time.Second)) {
		t.Error("an honest longer route of the same packet reported shifted")
	}
}

func TestShiftedCopies_Bounds(t *testing.T) {
	t.Run("outside window", func(t *testing.T) {
		c := NewShiftedCopies(16)
		c.Observe(shiftedClean, shiftedAt)
		if c.Observe(shiftedCorrupt, shiftedAt.Add(ShiftedWindow+time.Second)) {
			t.Error("reported a copy outside the window")
		}
	})
	t.Run("order independent of time", func(t *testing.T) {
		// Backfill loads older history after newer: only the count bounds it.
		c := NewShiftedCopies(16)
		c.Observe(shiftedClean, shiftedAt.Add(-time.Hour))
		c.Observe(shiftedClean, shiftedAt)
		if !c.Observe(shiftedCorrupt, shiftedAt.Add(-time.Hour+5*time.Second)) {
			t.Error("missed a shifted copy loaded after newer frames")
		}
	})
	t.Run("evicted", func(t *testing.T) {
		c := NewShiftedCopies(2)
		c.Observe(shiftedClean, shiftedAt)
		c.Observe("1100"+"0102030405060708090A", shiftedAt)
		c.Observe("1100"+"1112131415161718191A", shiftedAt)
		if c.Observe(shiftedCorrupt, shiftedAt.Add(time.Second)) {
			t.Error("matched a frame that was evicted")
		}
		if n := len(c.byTail); n != 2 {
			t.Errorf("byTail holds %d keys; want 2", n)
		}
	})
	t.Run("other payload type", func(t *testing.T) {
		c := NewShiftedCopies(16)
		c.Observe(shiftedClean, shiftedAt)
		// Header 0x09: flood TXT_MSG instead of RESPONSE, same bytes.
		if c.Observe("09"+shiftedCorrupt[2:], shiftedAt.Add(time.Second)) {
			t.Error("matched across payload types")
		}
	})
	t.Run("trace and short and junk", func(t *testing.T) {
		c := NewShiftedCopies(16)
		for _, raw := range []string{"2604AABBCCDD0102030405060708", "1501AA01020304", "zz", "", "15", "15FF00"} {
			c.Observe(raw, shiftedAt)
			if c.Observe(raw, shiftedAt) {
				t.Errorf("%q reported shifted", raw)
			}
		}
		var nilC *ShiftedCopies
		if nilC.Observe(shiftedCorrupt, shiftedAt) {
			t.Error("nil detector reported shifted")
		}
	})
}

// Observe sits on the ingest path: one hex decode, one map lookup over the
// few distinct payloads sharing a tail, and one ring slot per new payload.
func BenchmarkShiftedCopies_Observe(b *testing.B) {
	c := NewShiftedCopies(4096)
	frames := make([]string, 8192)
	for i := range frames {
		// Distinct packets, each heard by one observer as 4 two-byte hops.
		frames[i] = fmt.Sprintf("1544%016X%040X", i, uint64(i)*0x9E3779B97F4A7C15)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Observe(frames[i%len(frames)], shiftedAt)
	}
}
