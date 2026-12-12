package main

import (
	"fmt"
	"testing"
	"time"
)

// A node whose every recent advert is more than an hour off has a clock that
// is set but wrong, or never set. The size of the offset says which
// (classifySkew): hours to days critical, over 30 days absurd, over a year
// no_clock. Before, every such node was no_clock.
func TestClockSkewSeverityByMagnitudeWhenNoGoodSample(t *testing.T) {
	cases := []struct {
		name   string
		offset int64 // advert timestamp minus observed time, seconds
		want   SkewSeverity
	}{
		{"3 hours behind", -3 * 3600, SkewCritical},
		{"2 days ahead", 2 * 86400, SkewCritical},
		{"100 days behind", -100 * 86400, SkewAbsurd},
		{"400 days behind", -400 * 86400, SkewNoClock},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ps := NewPacketStore(nil, nil)
			pt := 4
			pk := "MAG" + fmt.Sprint(c.offset)
			base := int64(1700000000)
			var txs []*StoreTx
			for i := 0; i < 10; i++ {
				obsTS := base + int64(i)*60
				txs = append(txs, &StoreTx{
					Hash:        fmt.Sprintf("mag-%d-%02d", c.offset, i),
					PayloadType: &pt,
					DecodedJSON: `{"payload":{"timestamp":` + formatInt64(obsTS+c.offset) + `},"pubKey":"` + pk + `"}`,
					Observations: []*StoreObs{
						{ObserverID: "obs1", Timestamp: time.Unix(obsTS, 0).UTC().Format(time.RFC3339)},
					},
				})
			}
			ps.mu.Lock()
			ps.byNode[pk] = txs
			ps.byPayloadType[4] = append(ps.byPayloadType[4], txs...)
			ps.clockSkew.computeInterval = 0
			ps.mu.Unlock()

			r := ps.GetNodeClockSkew(pk)
			if r == nil {
				t.Fatal("nil result")
			}
			if r.Severity != c.want {
				t.Errorf("severity = %v, want %v", r.Severity, c.want)
			}
		})
	}
}
