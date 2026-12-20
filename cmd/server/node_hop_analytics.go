package main

import (
	"strings"
	"time"
)

// Per-node hop count statistics (issue #1812).
//
// A repeater decides whether to forward a flood with
// isFloodHopLimitExceeded (firmware src/helpers/RoutingPolicy.h:15-21),
// comparing getPathHashCount() (src/Packet.h:80, path_len & 63) against
// flood.max, flood.max.unscoped (ROUTE_TYPE_FLOOD only) and flood.max.advert
// (PAYLOAD_TYPE_ADVERT only). Mesh::routeRecvPacket (src/Mesh.cpp:344-350)
// runs that check with n hashes in the path and then writes its own hash at
// index n. So the node's zero-based index in an observed flood path is the hop
// count its flood.max check saw. Firmware refs: meshcore-dev/MeshCore 0679dbef.
//
// Hash rules the attribution relies on:
//   - A node forwards a given flood once (wasSeen/markSeen before
//     routeRecvPacket, e.g. src/Mesh.cpp:265-285 for adverts), so it sits at
//     one index in every observation that contains it. A prefix match at two
//     different indices means another node shares the prefix.
//   - All hops of one packet share one hash size (src/Packet.h:79), so every
//     match in a packet is the same prefix string.
//   - An originator marks its own flood seen before sending
//     (Mesh::sendFlood, src/Mesh.cpp:651 and :680), so it never appears in
//     that path.
//   - DIRECT paths are the remaining route and shrink at every hop
//     (removeSelfFromPath, src/Mesh.cpp:334-341); the flood.max limits only
//     apply to floods (examples/simple_repeater/MyMesh.cpp:436-437). DIRECT
//     packets carry no hop count for this purpose and are skipped.

var (
	hopTagsUnscoped       = []string{"flood", "unscoped"}
	hopTagsScoped         = []string{"flood", "scoped"}
	hopTagsUnscopedAdvert = []string{"flood", "unscoped", "advert"}
	hopTagsScopedAdvert   = []string{"flood", "scoped", "advert"}
)

// nextPathHop returns the hop string starting after offset pos of a path_json
// array and the offset after it, or ok=false when no hop is left. path_json
// is a JSON array of hex hop strings, which carry no escapes, so hops are read
// between quotes without unmarshalling and without allocating: the scan runs
// under s.mu.RLock for every observation in the window.
func nextPathHop(p string, pos int) (hop string, next int, ok bool) {
	open := strings.IndexByte(p[pos:], '"')
	if open < 0 {
		return "", pos, false
	}
	start := pos + open + 1
	n := strings.IndexByte(p[start:], '"')
	if n < 0 {
		return "", pos, false
	}
	return p[start : start+n], start + n + 1, true
}

// computeNodeHopPackets returns one entry per flood packet in txs, first seen
// after fromISO, that the node forwarded, and how many packets carry the node's
// prefix without being certainly its own.
//
// A packet counts when the node's prefix sits at exactly one index across all
// its observations and certainly names the node (certainHopNode). Everything
// else with the node's prefix is counted as ambiguous and left out. A frame
// that is no evidence (noEvidence) and a TRACE, whose path holds SNR values,
// are skipped. The answer depends only on the observed paths and
// the prefix map, so it is the same after a restart as after live ingest.
//
// Every observation is read, not an index: byPathHop only indexes the raw hops
// of each packet's longest path, which for a busy relay often runs through another
// branch of the flood (on a live 7-day sample it held 9,995 of the 23,081
// attributable packets of one repeater, skewed towards higher hop counts).
//
// txs must be deduplicated. Cost is linear in the observations of the flood
// packets in the window: a substring test per observation, and the hop scan only
// for observations that contain the node's first prefix byte.
func computeNodeHopPackets(pubkey string, txs []*StoreTx, fromISO string, pm *prefixMap) ([]NodeHopPacket, int) {
	lowerPK := strings.ToLower(pubkey)
	// Every hop hash of the node, whatever its size, starts with its first
	// pubkey byte, and path hops are written in upper case
	// (internal/packetpath/path.go:50; none of 1,495,712 live observations of
	// 7 days had a lower-case hex digit), so an observation without that byte
	// after an opening quote holds no hop of the node.
	quotedFirstByte := `"` + strings.ToUpper(lowerPK[:2])
	packets := make([]NodeHopPacket, 0)
	ambiguous := 0
	certain := map[string]bool{}

	for _, tx := range txs {
		if tx.RouteType == nil || (*tx.RouteType != RouteFlood && *tx.RouteType != RouteTransportFlood) || tx.FirstSeen <= fromISO {
			continue
		}
		if tx.PayloadType != nil && *tx.PayloadType == PayloadTRACE {
			continue
		}

		idx, prefix, conflict := -1, "", false
		for _, obs := range tx.Observations {
			// DIRECT copies can share a flood's hash but list planned hops.
			// Validated flood paths count on both RX and TX. Only legacy
			// receptions without a frame rely on the stored path alone.
			if obs.reception.kind != advertMissingFrame && obs.relayHopHexLen == 0 {
				continue
			}
			p := obs.PathJSON
			if !strings.Contains(p, quotedFirstByte) {
				continue
			}
			for i, pos := 0, 0; ; i++ {
				hop, next, ok := nextPathHop(p, pos)
				if !ok {
					break
				}
				pos = next
				if len(hop) == 0 || len(hop) > len(lowerPK) || !strings.EqualFold(hop, lowerPK[:len(hop)]) {
					continue
				}
				if idx < 0 {
					idx, prefix = i, lowerPK[:len(hop)]
				} else if i != idx {
					conflict = true
				}
			}
		}
		if idx < 0 || tx.noEvidence() {
			continue
		}
		if strings.Contains(tx.DecodedJSON, "ubKey") && strings.EqualFold(extractFromNode(tx), lowerPK) {
			continue
		}
		if conflict {
			ambiguous++
			continue
		}

		advert := tx.PayloadType != nil && *tx.PayloadType == PayloadADVERT
		sure, known := certain[prefix]
		if !known {
			n := certainHopNode(prefix, pm)
			sure = n != nil && strings.EqualFold(n.PublicKey, lowerPK)
			certain[prefix] = sure
		}
		if !sure {
			ambiguous++
			continue
		}

		tags := hopTagsUnscoped
		switch {
		case *tx.RouteType == RouteTransportFlood && advert:
			tags = hopTagsScopedAdvert
		case *tx.RouteType == RouteTransportFlood:
			tags = hopTagsScoped
		case advert:
			tags = hopTagsUnscopedAdvert
		}
		packets = append(packets, NodeHopPacket{Hash: tx.Hash, Timestamp: tx.FirstSeen, Hops: idx, Tags: tags})
	}
	return packets, ambiguous
}

// GetNodeHopAnalytics returns the hop count at this node for every flood packet
// it forwarded in the last days. Returns nil for an unknown node.
func (s *PacketStore) GetNodeHopAnalytics(pubkey string, days int) (*NodeHopAnalyticsResponse, error) {
	node, err := s.db.GetNodeByPubkey(pubkey)
	if err != nil || node == nil {
		return nil, err
	}

	// UTC, as in GetNodeAnalytics: fromISO is compared with UTC FirstSeen strings.
	now := time.Now().UTC()
	fromISO := now.Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)

	packets, ambiguous := func() ([]NodeHopPacket, int) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		_, pm := s.getCachedNodesAndPM()
		return computeNodeHopPackets(pubkey, s.packets, fromISO, pm)
	}()

	return &NodeHopAnalyticsResponse{
		TimeRange: TimeRangeResp{From: fromISO, To: now.Format(time.RFC3339), Days: days},
		Packets:   packets,
		Ambiguous: ambiguous,
	}, nil
}
