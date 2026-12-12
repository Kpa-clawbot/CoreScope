package main

import (
	"fmt"
	"testing"
	"time"
)

// clockSkewNode builds a node whose i-th advert (one a minute) carries a
// timestamp offset(i) seconds from when it was observed, and returns its
// clock-skew result.
func clockSkewNode(t *testing.T, name string, n int, offset func(i int) int64) *NodeClockSkew {
	t.Helper()
	ps := NewPacketStore(nil, nil)
	pt := 4
	pk := "MAG-" + name
	base := int64(1700000000)
	var txs []*StoreTx
	for i := 0; i < n; i++ {
		obsTS := base + int64(i)*60
		txs = append(txs, &StoreTx{
			Hash:        fmt.Sprintf("mag-%s-%03d", name, i),
			PayloadType: &pt,
			DecodedJSON: `{"payload":{"timestamp":` + formatInt64(obsTS+offset(i)) + `},"pubKey":"` + pk + `"}`,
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
	return r
}

// A node whose every recent advert is more than an hour off has a clock that
// is set but wrong, or never set. The typical size of the offset says which
// (classifySkew): hours to days critical, over 30 days absurd, over a year
// no_clock. Before, every such node was no_clock.
func TestClockSkewSeverityByMagnitudeWhenNoGoodSample(t *testing.T) {
	const h, d = int64(3600), int64(86400)
	steady := func(off int64) func(int) int64 { return func(int) int64 { return off } }
	cases := []struct {
		name   string
		n      int // adverts; 10 when 0
		offset func(i int) int64
		want   SkewSeverity
	}{
		{"3 hours behind", 0, steady(-3 * h), SkewCritical},
		{"2 days ahead", 0, steady(2 * d), SkewCritical},
		{"100 days behind", 0, steady(-100 * d), SkewAbsurd},
		{"400 days behind", 0, steady(-400 * d), SkewNoClock},
		// Opposite signs must not cancel to a healthy 0.
		// Four adverts: an even window, whose signed median would be 0.
		{"jumping between +3 h and -3 h", 4, func(i int) int64 {
			if i%2 == 0 {
				return 3 * h
			}
			return -3 * h
		}, SkewCritical},
		// Graded on the recent window (the last 5 adverts), by its median size.
		{"recent: three 3 hours off, two 400 days off", 0, func(i int) int64 {
			if i >= 5 && i%2 == 1 {
				return -3 * h
			}
			return -400 * d
		}, SkewCritical},
		{"recent: three 400 days off, two 3 hours off", 0, func(i int) int64 {
			if i >= 5 && i%2 == 1 {
				return -400 * d
			}
			return -3 * h
		}, SkewNoClock},
		// The newest advert is in the minority: graded on the window, not on it.
		{"recent: four 3 hours off, then one 400 days off", 0, func(i int) int64 {
			if i == 9 {
				return -400 * d
			}
			return -3 * h
		}, SkewCritical},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := c.n
			if n == 0 {
				n = 10
			}
			if r := clockSkewNode(t, c.name, n, c.offset); r.Severity != c.want {
				t.Errorf("severity = %v, want %v", r.Severity, c.want)
			}
		})
	}
}

// A clock that is set wrong but runs steadily keeps its drift: 3 h behind,
// losing 1 s every 2 adverts (one a minute, 2 h of them) is 720 s a day.
// computeDrift needs at least an hour of samples.
func TestClockSkewWrongButSteadyClockKeepsDrift(t *testing.T) {
	r := clockSkewNode(t, "drifting", 120, func(i int) int64 { return -3*3600 - int64(i)/2 })
	if r.Severity != SkewCritical {
		t.Fatalf("severity = %v, want critical", r.Severity)
	}
	if r.DriftPerDaySec > -600 || r.DriftPerDaySec < -850 {
		t.Errorf("drift = %v s/day, want about -720", r.DriftPerDaySec)
	}
}
