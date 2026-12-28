package main

import (
	"fmt"
	"testing"
	"time"
)

func TestDamageTailWindow(t *testing.T) {
	var idx tailIndex
	start := time.Unix(1, 0)
	check := func(seconds, key, suffix int, want string) {
		t.Helper()
		raw := fmt.Sprintf("0500%036x%04x", key, suffix)
		d, err := DecodePacket(raw, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		got := idx.original(d, ComputeContentHash(raw), start.Add(time.Duration(seconds)*time.Second))
		if got != want {
			t.Fatalf("at %ds, key %d, suffix %d: got %q, want %q", seconds, key, suffix, got, want)
		}
	}
	original := ComputeContentHash(fmt.Sprintf("0500%036x%04x", 0, 0))
	check(0, 0, 0, "")
	check(0, 1, 1, "") // the third-last byte differs
	check(29, 0, 0, "")
	check(30, 0, 1, original)
	check(31, 0, 2, "") // repeats and variants do not extend the window

	for n := 1; n < 4096; n++ {
		check(31, n, 0, "")
	}
	// Expired entries must not evict a newer entry for the same body.
	check(31, 0, 1, ComputeContentHash(fmt.Sprintf("0500%036x%04x", 0, 2)))
	check(31, 4096, 0, "")
	check(31, 0, 1, "")
	if len(idx.byBody) != 4096 {
		t.Errorf("index has %d entries, want 4096", len(idx.byBody))
	}
}

func TestDamageTailExclusions(t *testing.T) {
	var idx tailIndex
	now := time.Now()
	for _, raw := range []string{
		"0D0012345678", "0D0012345679", // ACK
		"3D0001020304", "3D0001020305", // RAW_CUSTOM
		"0500", "050001", "05000102", "05000103", // truncated RESPONSE
	} {
		d, err := DecodePacket(raw, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		if h := idx.original(d, ComputeContentHash(raw), now); h != "" {
			t.Fatalf("%s matched %s", raw, h)
		}
	}
	if n := len(idx.byBody); n != 0 {
		t.Errorf("indexed %d ineligible frames", n)
	}
}
