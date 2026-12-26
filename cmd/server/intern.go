package main

import (
	"math"
	"strings"
	"sync"
	"time"
)

// internMax bounds the intern table. Observer IDs, names, IATA codes and
// directions number in the hundreds on a busy instance, so the cap is only a
// guard against an unexpected flood of distinct values.
const internMax = 1 << 16

var (
	internMu    sync.RWMutex
	internTable = make(map[string]string)
)

// internStr returns the canonical copy of s, so a store of hundreds of
// thousands of observations keeps one copy of each string that repeats
// across them (observer IDs, names, IATA codes, directions) rather than the
// one each row scan allocates.
//
// The table holds its copies for the life of the process: they are few, and
// a strongly held copy is what makes the sharing survive garbage collections
// (unique.Make holds its copies weakly, so a value interned again after a GC
// came back as a new copy). Past internMax entries a string is returned as
// it came: nothing is shared, nothing breaks. A hit takes only the read lock
// and does not allocate.
func internStr(s string) string {
	if s == "" {
		return ""
	}
	internMu.RLock()
	c, ok := internTable[s]
	internMu.RUnlock()
	if ok {
		return c
	}
	internMu.Lock()
	defer internMu.Unlock()
	if c, ok := internTable[s]; ok {
		return c
	}
	if len(internTable) >= internMax {
		return s
	}
	c = strings.Clone(s) // do not pin a larger buffer s may be a slice of
	internTable[c] = c
	return c
}

// internPathMax bounds the path_json intern table and internPathMaxLen the
// paths it takes. Paths of a few hops repeat across most observations, long
// ones are nearly unique.
const (
	internPathMax    = 1 << 16
	internPathMaxLen = 96
)

var (
	internPathMu    sync.RWMutex
	internPathTable = make(map[string]string)
)

// internPath is internStr for path_json. Which paths are in use changes with
// the mesh, so a full table starts over: strings already shared stay shared,
// and new paths are shared again.
func internPath(s string) string {
	if s == "" || len(s) > internPathMaxLen {
		return s
	}
	internPathMu.RLock()
	c, ok := internPathTable[s]
	internPathMu.RUnlock()
	if ok {
		return c
	}
	internPathMu.Lock()
	defer internPathMu.Unlock()
	if c, ok := internPathTable[s]; ok {
		return c
	}
	if len(internPathTable) >= internPathMax {
		internPathTable = make(map[string]string)
	}
	c = strings.Clone(s)
	internPathTable[c] = c
	return c
}

// The values radios and packet headers use most, once. A store of a million
// observations otherwise allocates an 8-byte object (16 with its size class)
// for each SNR, RSSI and score. Nothing writes through these pointers.
var (
	snrPool  [241]float64 // -30 to +30 dB in quarter dB
	rssiPool [181]float64 // -160 to +20 dBm
	intPool  [272]int     // -16 to 255
)

func init() {
	for i := range snrPool {
		snrPool[i] = float64(i-120) / 4
	}
	for i := range rssiPool {
		rssiPool[i] = float64(i - 160)
	}
	for i := range intPool {
		intPool[i] = i - 16
	}
}

func sharedSNR(v float64) *float64 {
	if q := v * 4; q >= -120 && q <= 120 && q == math.Trunc(q) {
		return &snrPool[int(q)+120]
	}
	return &v
}

func sharedRSSI(v float64) *float64 {
	if v >= -160 && v <= 20 && v == math.Trunc(v) {
		return &rssiPool[int(v)+160]
	}
	return &v
}

func sharedInt(v int) *int {
	if i := v + 16; i >= 0 && i < len(intPool) {
		return &intPool[i]
	}
	return &v
}

// obsTimes turns observations.timestamp as SQLite returns it into
// StoreObs.Timestamp and tsUnixNano. A packet's observations fall into a few
// seconds, so the strings are shared through a small cache. Not for
// concurrent use; the zero value is ready.
type obsTimes struct {
	bySecond map[int64]string
}

const (
	obsTimesMax = 4096
	// maxObsEpoch is where the year stops having four digits.
	maxObsEpoch = 253402300800
)

// parse returns the timestamp in the format the loaders always stored,
// "2006-01-02T15:04:05.000Z", and its UTC nanoseconds, 0 when ParsedTime has
// to work them out. The v3 schema stores Unix seconds, v2 text.
func (c *obsTimes) parse(raw interface{}) (string, int64) {
	switch v := raw.(type) {
	case int64:
		if v < 0 || v >= maxObsEpoch {
			return "", 0
		}
		s, ok := c.bySecond[v]
		if !ok {
			if c.bySecond == nil || len(c.bySecond) >= obsTimesMax {
				c.bySecond = make(map[int64]string)
			}
			s = time.Unix(v, 0).UTC().Format("2006-01-02T15:04:05.000Z")
			c.bySecond[v] = s
		}
		if v > math.MaxInt64/int64(time.Second) {
			return s, 0
		}
		return s, v * int64(time.Second)
	case float64: // a REAL that found its way into the INTEGER column
		if v < 0 || v >= maxObsEpoch {
			return "", 0
		}
		return time.UnixMilli(int64(math.Round(v * 1000))).UTC().Format("2006-01-02T15:04:05.000Z"), 0
	case string:
		return normalizeTimestamp(v), 0
	case []byte:
		return normalizeTimestamp(string(v)), 0
	}
	return "", 0
}
