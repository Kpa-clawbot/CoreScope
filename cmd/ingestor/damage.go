package main

import (
	"crypto/aes"
	"sync"
	"time"
)

const (
	damagedLength = "length"
	damagedTail   = "tail"
	tailWindow    = 30 * time.Second
	tailCapacity  = 4096
)

// Mesh.cpp writes these fields before the ciphertext. The prefix includes
// the two-byte MAC from Utils::encryptThenMAC. Zero means no length rule.
func encryptedPrefix(pt int) int {
	switch pt {
	case PayloadREQ, PayloadRESPONSE, PayloadTXT_MSG, PayloadPATH:
		return 4 // destination and source hashes, MAC
	case PayloadGRP_TXT, PayloadGRP_DATA:
		return 3 // channel hash, MAC
	case PayloadANON_REQ:
		return 35 // destination hash, sender public key, MAC
	}
	return 0
}

// A corrupted path length can move the start of the payload into the hop
// list even when the remaining bytes still decode. Utils::MACThenDecrypt
// requires at least one whole block. Packet.h leaves types 12-14 undefined.
func invalidPayloadLength(pt, size int) bool {
	if prefix := encryptedPrefix(pt); prefix != 0 {
		n := size - prefix
		return n <= 0 || n%aes.BlockSize != 0
	}
	return pt > PayloadCONTROL && pt < PayloadRAW_CUSTOM
}

type tailKey struct {
	pt   int
	body string // payload including MAC, except the last two bytes
}

type tailFrame struct {
	key  tailKey
	hash string
	at   time.Time
}

// A store's MQTT sources share the first copy seen for each body. A tail
// variant has a different hash but a real path. Arrival order is only a
// heuristic: a damaged copy can reach us before its intact counterpart.
type tailIndex struct {
	mu     sync.Mutex
	byBody map[tailKey]*tailFrame
	ring   []*tailFrame
	next   int
}

// original returns the first hash only for a different copy in the window.
// Neither repeats nor variants extend the window. Expire on lookup and
// recycle one slot per insertion, even after a long idle period.
func (idx *tailIndex) original(d *DecodedPacket, hash string, now time.Time) string {
	pt := d.Header.PayloadType
	if d.Payload.Damaged != "" || encryptedPrefix(pt) == 0 || len(d.payloadRaw) < 2 {
		return ""
	}
	key := tailKey{pt, string(d.payloadRaw[:len(d.payloadRaw)-2])}

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if first := idx.byBody[key]; first != nil && now.Sub(first.at) <= tailWindow {
		if first.hash == hash {
			return ""
		}
		return first.hash
	}
	if idx.byBody == nil {
		idx.byBody = make(map[tailKey]*tailFrame)
		idx.ring = make([]*tailFrame, tailCapacity)
	}
	// A key may have been renewed since this slot was last written.
	if old := idx.ring[idx.next]; old != nil && idx.byBody[old.key] == old {
		delete(idx.byBody, old.key)
	}
	frame := &tailFrame{key: key, hash: hash, at: now}
	idx.byBody[key] = frame
	idx.ring[idx.next] = frame
	idx.next = (idx.next + 1) % tailCapacity
	return ""
}
