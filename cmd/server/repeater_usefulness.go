package main

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// floodNonAdvertLocked counts the non-advert transmissions whose path lists
// relays that transmitted them: the denominator of every traffic share. Direct
// routes are left out because their relays are not in the received path.
// Cost: O(transmissions). Caller holds s.mu for reading.
func (s *PacketStore) floodNonAdvertLocked() int {
	n := 0
	for pt, list := range s.byPayloadType {
		if pt == payloadTypeAdvert {
			continue
		}
		for _, tx := range list {
			if tx.hopsTransmitted() {
				n++
			}
		}
	}
	return n
}

// GetRepeaterUsefulnessScore returns the 0..1 share of the non-advert flood
// transmissions in the store that this repeater certainly relayed (issue #672,
// Traffic axis). It is a lower bound: a hop that fits several nodes is credited
// to none of them, but its transmission still counts in the denominator.
//
// Returns 0 when there is no such traffic, the pubkey is empty, or the repeater
// is never certainly a relay hop.
func (s *PacketStore) GetRepeaterUsefulnessScore(pubkey string) float64 {
	if pubkey == "" {
		return 0
	}
	key := strings.ToLower(pubkey)

	s.mu.RLock()
	defer s.mu.RUnlock()

	totalNonAdvert := s.floodNonAdvertLocked()
	if totalNonAdvert == 0 {
		return 0
	}

	// Numerator: the distinct non-advert transmissions this repeater relayed.
	relayed, _ := countDistinctNonAdvert(s.byPathHop[key], nil)

	score := float64(relayed) / float64(totalNonAdvert)
	if score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

// countDistinctNonAdvert returns the number of distinct non-advert
// transmissions in list, a byPathHop bucket. The index holds a transmission
// once per key (#2108); counting distinct transmissions keeps traffic share
// a fraction of transmissions even if a bucket ever held duplicates, since
// the denominator counts each transmission once. ids is caller-owned
// scratch (may be nil), returned for reuse.
//
// Cost: O(len(list)) with no allocation once ids has grown. Buckets are
// appended in ingest order, so their IDs are usually strictly increasing,
// which already proves them distinct; only otherwise (background chunks
// load older transmissions after newer ones) are the IDs sorted,
// O(n log n) on a flat slice. A map per bucket was measured ~10x slower
// on the bulk pass (BenchmarkTrafficShareScoreMap_2108).
func countDistinctNonAdvert(list []*StoreTx, ids []int) (int, []int) {
	ids = ids[:0]
	ascending := true
	for _, tx := range list {
		if tx == nil || (tx.PayloadType != nil && *tx.PayloadType == payloadTypeAdvert) {
			continue
		}
		if n := len(ids); n > 0 && tx.ID <= ids[n-1] {
			ascending = false
		}
		ids = append(ids, tx.ID)
	}
	if ascending || len(ids) < 2 {
		return len(ids), ids
	}
	slices.Sort(ids)
	n := 1
	for i := 1; i < len(ids); i++ {
		if ids[i] != ids[i-1] {
			n++
		}
	}
	return n, ids
}

// RepeaterNodeStats bundles relay-activity and usefulness data for a single node.
type RepeaterNodeStats struct {
	Info  RepeaterRelayInfo
	Score float64
}

// GetRepeaterNodeStatsBatch computes relay info and usefulness scores for all given
// pubkeys in a single read-lock pass, sharing the non-advert denominator across all
// nodes. All StoreTx fields are read under the lock and copied into relayEntry
// snapshots before the lock is released; no StoreTx pointers escape the lock.
// Replaces the per-node loop in handleNodes that called GetRepeaterRelayInfo +
// GetRepeaterUsefulnessScore N times (O(N × byPayloadType) → O(byPayloadType + N)).
func (s *PacketStore) GetRepeaterNodeStatsBatch(pubkeys []string, windowHours float64) map[string]RepeaterNodeStats {
	result := make(map[string]RepeaterNodeStats, len(pubkeys))
	if len(pubkeys) == 0 {
		return result
	}

	type nodeSnap struct {
		entries []relayEntry
		relayed int // distinct non-advert txs in full-key list only (for usefulness score)
	}

	var totalNonAdvert int
	var snaps map[string]nodeSnap
	func() {
		s.mu.RLock()
		defer s.mu.RUnlock()

		totalNonAdvert = s.floodNonAdvertLocked()

		snaps = make(map[string]nodeSnap, len(pubkeys))
		var ids []int
		for _, pk := range pubkeys {
			key := strings.ToLower(pk)
			entries := s.collectRelayEntriesLocked(key)
			var relayed int
			relayed, ids = countDistinctNonAdvert(s.byPathHop[key], ids)
			snaps[pk] = nodeSnap{entries: entries, relayed: relayed}
		}

	}()

	for _, pk := range pubkeys {
		snap := snaps[pk]
		info := computeRelayInfoFromEntries(snap.entries, windowHours)

		var score float64
		if totalNonAdvert > 0 && snap.relayed > 0 {
			score = float64(snap.relayed) / float64(totalNonAdvert)
			if score > 1 {
				score = 1
			}
		}

		result[pk] = RepeaterNodeStats{Info: info, Score: score}
	}

	return result
}

// GetRepeaterNodeStatsBatchCached wraps GetRepeaterNodeStatsBatch with a 5min
// TTL cache keyed on (pubkeys, windowHours). handleNodes calls this for every
// map/live/node request; without caching the full batch over ~1900 repeaters
// takes 20-30s on large datasets.
// 300s TTL: cold compute (~25s) runs at most once per 5min (~8% duty cycle)
// vs the previous 30s TTL (~82% duty cycle).
func (s *PacketStore) GetRepeaterNodeStatsBatchCached(pubkeys []string, windowHours float64) map[string]RepeaterNodeStats {
	sig := pubkeySig(pubkeys)

	s.relayStatsCacheMu.Lock()
	if s.relayStatsCache != nil &&
		s.relayStatsCacheSig == sig &&
		s.relayStatsCacheWindow == windowHours &&
		time.Since(s.relayStatsCacheAt) < 300*time.Second {
		cached := s.relayStatsCache
		s.relayStatsCacheMu.Unlock()
		return cached
	}
	s.relayStatsCacheMu.Unlock()

	result := s.GetRepeaterNodeStatsBatch(pubkeys, windowHours)

	s.relayStatsCacheMu.Lock()
	s.relayStatsCache = result
	s.relayStatsCacheAt = time.Now()
	s.relayStatsCacheWindow = windowHours
	s.relayStatsCacheSig = sig
	s.relayStatsCacheMu.Unlock()

	return result
}

// pubkeySig returns a stable, order-independent string key for a pubkey set.
func pubkeySig(pubkeys []string) string {
	if len(pubkeys) == 0 {
		return ""
	}
	sorted := make([]string, len(pubkeys))
	copy(sorted, pubkeys)
	sort.Strings(sorted)
	return strings.Join(sorted, ",")
}
