package packetpath

import (
	"bytes"
	"encoding/hex"
	"sync"
	"time"
)

// Shifted-copy detection (#2569).
//
// A frame whose path-length byte was corrupted on the way to an observer
// keeps every later byte. When the byte over-claims hops, the first k bytes
// of the payload are read as hops and the decoded payload is the real one
// minus those k bytes. #2538 drops such a frame when what is left fails to
// decode, but most decode cleanly. Measured over 30 days on one instance:
// 101 provable cases, 87 decoded without error. Their payload bytes then
// credit every repeater whose unique prefix they happen to match.
//
// Such a frame can be proven corrupted when the clean copy was seen too:
// frame F is a shifted copy of frame G when F's payload is G's payload
// minus its first k > 0 bytes, and F's path ends with exactly those k
// bytes. Both payload types must match. A real path never ends in another
// packet's payload bytes followed by the rest of it, so the test has no
// false positives in practice. Measured, the corrupted copy arrived 1-50 s
// after the clean one in 108 of 110 cases, so a short window suffices.

// ShiftedMinPayload is the shortest payload compared. Shorter tails (ACK
// CRCs, 4 bytes) collide between unrelated packets.
const ShiftedMinPayload = 8

// ShiftedCapacity is how many distinct recent payloads a detector keeps:
// minutes of traffic on a busy instance (one with ~11k packets a day keeps
// ~9 hours), past ShiftedWindow. About 200 bytes each.
const ShiftedCapacity = 4096

// ShiftedWindow is how far apart in time two copies of one packet may be.
const ShiftedWindow = 2 * time.Minute

type shiftedKey struct {
	payloadType byte
	tail        [ShiftedMinPayload]byte
}

type shiftedFrame struct {
	key     shiftedKey
	path    []byte
	payload []byte
	at      time.Time
}

// ShiftedCopies remembers the most recent frames, at most capacity of them,
// and reports frames that are shifted copies of one of them. It is bounded
// by count, not by time, so backfill loading older history in any order
// works the same as live ingest. Safe for concurrent use.
type ShiftedCopies struct {
	mu     sync.Mutex
	ring   []*shiftedFrame
	next   int
	byTail map[shiftedKey][]*shiftedFrame
}

// NewShiftedCopies returns a detector remembering up to capacity frames.
func NewShiftedCopies(capacity int) *ShiftedCopies {
	if capacity < 1 {
		capacity = 1
	}
	return &ShiftedCopies{
		ring:   make([]*shiftedFrame, capacity),
		byTail: make(map[shiftedKey][]*shiftedFrame, capacity),
	}
}

// splitFrame returns a frame's payload type, path bytes and payload.
func splitFrame(rawHex string) (payloadType byte, path, payload []byte, ok bool) {
	buf, err := hex.DecodeString(rawHex)
	if err != nil || len(buf) < 2 {
		return 0, nil, nil, false
	}
	payloadType = buf[0] >> 2 & 0x0F
	offset := 1
	if IsTransportRoute(int(buf[0] & 0x03)) {
		offset += 4
	}
	if offset >= len(buf) {
		return 0, nil, nil, false
	}
	pathByte := buf[offset]
	offset++
	size := int(pathByte>>6) + 1
	end := offset + size*int(pathByte&0x3F)
	if size > 3 || end > len(buf) {
		return 0, nil, nil, false
	}
	return payloadType, buf[offset:end], buf[end:], true
}

// shiftedOf reports whether f is a shifted copy of g.
func shiftedOf(f, g *shiftedFrame) bool {
	k := len(g.payload) - len(f.payload)
	if k <= 0 || k > len(f.path) {
		return false
	}
	if d := f.at.Sub(g.at); d > ShiftedWindow || d < -ShiftedWindow {
		return false
	}
	return bytes.Equal(g.payload[k:], f.payload) && bytes.Equal(f.path[len(f.path)-k:], g.payload[:k])
}

// Observe records the frame rawHex, heard at at, and reports whether it is a
// shifted copy of a frame already recorded. Each copy of a packet, from every
// observer, may be passed: a payload already recorded is not recorded again,
// so one key holds only the distinct payloads ending in its tail (the clean
// one and its shifted copies), and a lookup compares a handful of them.
// TRACE frames (path bytes are SNR values) and short payloads are never
// reported.
func (c *ShiftedCopies) Observe(rawHex string, at time.Time) bool {
	if c == nil {
		return false
	}
	pt, path, payload, ok := splitFrame(rawHex)
	if !ok || !PathBytesAreHops(pt) || len(payload) < ShiftedMinPayload {
		return false
	}
	f := &shiftedFrame{path: path, payload: payload, at: at}
	f.key.payloadType = pt
	copy(f.key.tail[:], payload[len(payload)-ShiftedMinPayload:])

	c.mu.Lock()
	defer c.mu.Unlock()
	shifted, seen := false, false
	for _, g := range c.byTail[f.key] {
		if bytes.Equal(g.payload, f.payload) {
			// Another observer's copy: only the payload is compared later.
			seen = true
		} else if shiftedOf(f, g) {
			shifted = true
		}
	}
	if !seen {
		c.remember(f)
	}
	return shifted
}

// remember adds f, evicting the oldest recorded frame when full.
func (c *ShiftedCopies) remember(f *shiftedFrame) {
	if old := c.ring[c.next]; old != nil {
		list := c.byTail[old.key]
		for i, g := range list {
			if g == old {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(c.byTail, old.key)
		} else {
			c.byTail[old.key] = list
		}
	}
	c.ring[c.next] = f
	c.next = (c.next + 1) % len(c.ring)
	c.byTail[f.key] = append(c.byTail[f.key], f)
}
