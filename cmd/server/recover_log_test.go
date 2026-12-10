package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

// The background recomputers recover a compute panic so the goroutine keeps
// running. The panic must reach the log with its stack: a silent recover
// hides a lock left held by the panicking compute.
func TestBackgroundRecomputersLogRecoveredPanics(t *testing.T) {
	cases := []struct {
		prefix string
		run    func()
	}{
		{"[analytics-recompute] boom", func() {
			r := newAnalyticsRecomputer("boom", time.Hour, func() interface{} { panic("compute exploded") })
			r.runOnce()
		}},
		{"[bridge-recompute]", func() { recomputeBridgeScoresSafe(nil) }},
		{"[neighbor-recompute]", func() { (*PacketStore)(nil).refreshNeighborGraphFromSnapshot() }},
		{"[node-home-regions]", func() { (*PacketStore)(nil).recomputeNodeHomeRegionSets() }},
		{"[repeater-enrich-recompute]", func() { recomputeRepeaterEnrichmentSafe(nil, 24) }},
	}
	for _, tc := range cases {
		t.Run(tc.prefix, func(t *testing.T) {
			var buf bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&buf)
			defer log.SetOutput(prev)

			tc.run()

			out := buf.String()
			if !strings.Contains(out, tc.prefix+" panic recovered") {
				t.Fatalf("panic not logged with prefix %q, log was:\n%s", tc.prefix, out)
			}
			if !strings.Contains(out, "goroutine ") {
				t.Fatalf("panic logged without a stack, log was:\n%s", out)
			}
		})
	}
}
