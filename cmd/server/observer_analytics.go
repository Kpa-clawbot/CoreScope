// Package main — observer analytics helpers.
//
// #1828 Phase A: extracted from cmd/server/routes.go handleObserverAnalytics
// (routes.go:2819-2953). The packet activity aggregates use all reports.
// The distinct-node and SNR charts use receptions.
//
// The `filtered` argument is the time-window-filtered slice of *StoreObs
// produced by the handler after snapshotting under RLock (see #1481 P0-2), in
// no particular order; buildRecentPackets takes the newest ones in order
// (newestObs). Helpers do NOT touch store.mu — the handler owns lock
// scoping.
//
// Concurrency note (#1830): buildPacketTypes / buildNodesTimeline /
// buildRecentPackets take a txByID map instead of *PacketStore for
// transmission lookups. store.byTxID is guarded by store.mu (writes from
// ingest/eviction); reading it here — after the handler's RLock snapshot has
// already been released, to keep JSON decode/enrichment off the hot lock per
// #1481 P0-2 — would race with those writers (Go maps can panic with
// "concurrent map read and map write" during a rehash, not just fail under
// -race). The handler resolves txByID once, under the same RLock that
// snapshots the observation slice, and passes it down instead.
//
// Perf note (#1839 MINOR): dropping enrichObs on the histogram / nodes-
// timeline paths also eliminates N fetchResolvedPathForObs SQL calls per
// /analytics request (store.go:fetchResolvedPathForObs), not just the alloc/
// boxing win — /analytics SQL-load drops materially.
package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// observerAnalyticsBucketDur returns the timeline bucket size for a given day
// range. Mirrors the constant table in the legacy handler.
func observerAnalyticsBucketDur(days int) time.Duration {
	bucketDur := 24 * time.Hour
	if days <= 1 {
		bucketDur = time.Hour
	} else if days <= 7 {
		bucketDur = 4 * time.Hour
	}
	return bucketDur
}

// observerAnalyticsFormatLabel returns a closure that formats a bucket time
// as a human-readable label appropriate for the day range.
func observerAnalyticsFormatLabel(days int) func(time.Time) string {
	return func(t time.Time) string {
		if days <= 1 {
			return t.UTC().Format("15:04")
		}
		if days <= 7 {
			return t.UTC().Format("Mon 15:04")
		}
		return t.UTC().Format("Jan 02")
	}
}

// buildTimelineBuckets is the shared kernel used by both buildTimeline and
// buildNodesTimeline. Sorts the count map by bucket-key and returns
// TimeBucket entries with labels formatted per days (UTC) and the bucket
// start (RFC3339 UTC), from which the page writes local-time labels.
func buildTimelineBuckets(counts map[int64]int, days int) []TimeBucket {
	formatLabel := observerAnalyticsFormatLabel(days)
	keys := make([]int64, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]TimeBucket, 0, len(keys))
	for _, k := range keys {
		out = append(out, timelineBucket(k, counts[k], formatLabel))
	}
	return out
}

func timelineBucket(start int64, count int, formatLabel func(time.Time) string) TimeBucket {
	t := time.Unix(start, 0).UTC()
	lbl, at := formatLabel(t), t.Format(time.RFC3339)
	return TimeBucket{Label: &lbl, Count: count, Bucket: &at}
}

// fillTimelineGaps adds a zero bucket for every bucket between the first one
// with data and the one holding now, so a silent stretch, also at the end,
// shows as zero instead of the line joining over it. Nothing is added before
// the first bucket: the store may not reach back to the start of the window,
// and a zero there would claim a silence nobody saw. Buckets after now (a
// future-dated row) are kept as they are, never filled up to.
func fillTimelineGaps(series []TimeBucket, days int, now time.Time) []TimeBucket {
	if len(series) == 0 {
		return series
	}
	bucketDur := observerAnalyticsBucketDur(days)
	have := make(map[int64]TimeBucket, len(series))
	for _, b := range series {
		if b.Bucket == nil {
			return series
		}
		t, err := time.Parse(time.RFC3339, *b.Bucket)
		if err != nil {
			return series
		}
		have[t.Unix()] = b
	}
	first, _ := time.Parse(time.RFC3339, *series[0].Bucket)
	last := now.UTC().Truncate(bucketDur)
	formatLabel := observerAnalyticsFormatLabel(days)
	out := make([]TimeBucket, 0, len(series)+int(max(0, last.Sub(first)/bucketDur))+1)
	for t := first; !t.After(last); t = t.Add(bucketDur) {
		if b, ok := have[t.Unix()]; ok {
			out = append(out, b)
		} else {
			out = append(out, timelineBucket(t.Unix(), 0, formatLabel))
		}
	}
	for _, b := range series {
		if t, _ := time.Parse(time.RFC3339, *b.Bucket); t.After(last) {
			out = append(out, b)
		}
	}
	return out
}

// buildTimeline builds the packet-timeline aggregate for /analytics.
func buildTimeline(filtered []*StoreObs, days int) []TimeBucket {
	bucketDur := observerAnalyticsBucketDur(days)
	counts := map[int64]int{}
	for _, obs := range filtered {
		ts, ok := obs.ParsedTime()
		if !ok {
			continue
		}
		bucketStart := ts.UTC().Truncate(bucketDur).Unix()
		counts[bucketStart]++
	}
	return buildTimelineBuckets(counts, days)
}

// buildPacketTypes builds the payload-type histogram. Uses a direct
// store.byTxID read (see #1828 triage) rather than enrichObs — the loop only
// needs payload_type, which is a single indirection off the transmission.
// This avoids one map allocation + several interface-boxing conversions per
// observation (routes.go:2886 hot path pre-#1828).
func buildPacketTypes(filtered []*StoreObs, txByID map[int]*StoreTx) map[string]int {
	out := map[string]int{}
	for _, obs := range filtered {
		tx := txByID[obs.TransmissionID]
		if tx == nil || tx.PayloadType == nil {
			continue
		}
		out[strconv.Itoa(*tx.PayloadType)]++
	}
	return out
}

// buildNodesTimeline builds the distinct-node-per-bucket timeline aggregate:
// the nodes this observer heard directly, by the rule of the node page's
// Heard By card (directHeardNode): the last hop of a flood path when it is at
// least 2 bytes and names one node, or the sender of an advert with no hops.
// The observer itself does not count (its own retransmissions, #2639).
func buildNodesTimeline(filtered []*StoreObs, days int, txByID map[int]*StoreTx, pm *prefixMap) []TimeBucket {
	bucketDur := observerAnalyticsBucketDur(days)
	nodeBucketSets := map[int64]map[string]struct{}{}
	for _, obs := range filtered {
		if obs.isOwnTransmission() {
			continue
		}
		ts, ok := obs.ParsedTime()
		if !ok {
			continue
		}
		bucketStart := ts.UTC().Truncate(bucketDur).Unix()
		if nodeBucketSets[bucketStart] == nil {
			nodeBucketSets[bucketStart] = map[string]struct{}{}
		}
		if pk := directHeardNode(txByID[obs.TransmissionID], obs, pm); pk != "" && !strings.EqualFold(pk, obs.ObserverID) {
			nodeBucketSets[bucketStart][pk] = struct{}{}
		}
	}
	nodeCounts := make(map[int64]int, len(nodeBucketSets))
	for k, nodes := range nodeBucketSets {
		nodeCounts[k] = len(nodes)
	}
	return buildTimelineBuckets(nodeCounts, days)
}

// buildSnrDistribution builds the SNR histogram (2-unit buckets, floor).
func buildSnrDistribution(filtered []*StoreObs) []SnrDistributionEntry {
	snrBuckets := map[int]*SnrDistributionEntry{}
	for _, obs := range filtered {
		if obs.SNR == nil || obs.isOwnTransmission() {
			continue
		}
		// Floor of the value, not of its truncation: -0.5 is in -2 to 0,
		// -2.5 in -4 to -2.
		bucket := int(math.Floor(*obs.SNR/2)) * 2
		if snrBuckets[bucket] == nil {
			snrBuckets[bucket] = &SnrDistributionEntry{Range: fmt.Sprintf("%d to %d", bucket, bucket+2)}
		}
		snrBuckets[bucket].Count++
	}
	keys := make([]int, 0, len(snrBuckets))
	for k := range snrBuckets {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]SnrDistributionEntry, 0, len(keys))
	for _, k := range keys {
		out = append(out, *snrBuckets[k])
	}
	return out
}

// buildRecentPackets builds the "first N enriched observations" list. This is
// the only aggregate that needs the full enrichObs map — recentPackets is a
// UI-facing payload and the extra fields matter here.
//
// Legacy parity (#1839): the pre-#1828 routes.go loop was
//
//	for i, obs := range filtered {
//	    if _, ok := obs.ParsedTime(); !ok { continue }
//	    ...
//	    if i < limit { recentPackets = append(..., enriched) }
//	}
//
// The `i` in the gate is the RAW slice index — a bad-ts obs at position k<limit
// consumed its slot (via `continue`) and could not be replaced by a later
// good-ts obs. Result can be <limit when bad-ts obs sit in the head of
// `filtered`. We reproduce that exact semantic here to keep output byte-
// identical.
func buildRecentPackets(store *PacketStore, filtered []*StoreObs, limit int, txByID map[int]*StoreTx) []map[string]interface{} {
	if limit <= 0 {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0, limit)
	var misses []rpJob
	for i, obs := range filtered {
		if i >= limit {
			break
		}
		if _, ok := obs.ParsedTime(); !ok {
			continue
		}
		tx := txByID[obs.TransmissionID]
		row := enrichObsFields(obs, tx)
		out = append(out, row)
		if store.db == nil || store.db.conn == nil {
			continue
		}
		// Keep a fully cached response free of batch allocations.
		if rp, ok := store.cachedObservationPath(obs.ID); !ok {
			if misses == nil {
				misses = make([]rpJob, 0, min(limit, len(filtered)))
			}
			misses = append(misses, obsRPJob(row, obs, tx))
		} else {
			store.setJobPath(obsRPJob(row, obs, tx), rp)
		}
	}
	store.applyObservationPathMisses(misses)
	return out
}

// txAnalyticsFields returns a detached copy of the tx fields the helpers in
// this file read (hash, raw hex, payload and route type, decoded JSON), or
// nil for a nil tx. Caller holds store.mu: the content-hash migration and the
// rewrite feed change tx.Hash and tx.DecodedJSON under it, and the helpers
// run after the handler released it (#2237).
func txAnalyticsFields(tx *StoreTx) *StoreTx {
	if tx == nil {
		return nil
	}
	return &StoreTx{
		ID:          tx.ID,
		Hash:        tx.Hash,
		RawHex:      tx.RawHex,
		PayloadType: tx.PayloadType,
		RouteType:   tx.RouteType,
		DecodedJSON: tx.DecodedJSON,
		hidden:      tx.hidden, // written under store.mu, like DecodedJSON
	}
}

// newestObs returns the n newest of obs, newest first. Only the recent-packets
// list needs an order, so the rest is not sorted.
func newestObs(obs []*StoreObs, n int) []*StoreObs {
	newest := make([]*StoreObs, 0, n+1)
	for _, o := range obs {
		if len(newest) == n && o.Timestamp <= newest[n-1].Timestamp {
			continue
		}
		i := len(newest)
		for i > 0 && newest[i-1].Timestamp < o.Timestamp {
			i--
		}
		newest = slices.Insert(newest, i, o)
		newest = newest[:min(len(newest), n)]
	}
	return newest
}
