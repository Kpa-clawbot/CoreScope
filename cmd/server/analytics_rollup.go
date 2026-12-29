package main

// analytics_rollup.go: Low-memory 30-day historical analytics rollup.
//
// When packetStore.maxMemoryMB caps the in-memory PacketStore to a few days
// of raw packets while retentionHours spans up to 30 days in SQLite, network-
// wide analytics (RF, Topology, Hash Sizes, Relay Airtime Share) merge
// pre-aggregated 10-minute buckets for packets older than RAM with live
// in-memory packets. Channels and Observer Analytics fall back to indexed
// SQLite queries for historical rows and deduplicate against the live store.
//
// Invariants:
//   - Lock ordering: s.mu -> s.rollup.mu (and s.mu -> s.cacheMu).
//   - Disjointness: every transmission within retentionHours lives in either
//     s.packets or s.rollup, never both. Eviction folds memory-evicted
//     transmissions synchronously under s.mu before releasing the lock, so
//     readers never see a gap or double-count.
//   - Backfill scans SQLite rows outside the loaded window (read-only,
//     preserving #1283) using the same scanChunk / markShiftedCopy /
//     redactStoreTx / advertEvidenceForIDs path as LoadChunked.
//   - Trade-offs:
//       1. Past the hot RAM window, time-window edges have 10-minute bucket
//          granularity (buckets overlapping [since, until] are included).
//       2. RF, Topology, and Hash Sizes rollups are network-wide (unfiltered);
//          regional and area selections remain exact live-store-only so
//          multi-region deduplication, moved observers, unmatched regions,
//          #804 home attribution, and area filters remain 100% faithful to
//          upstream semantics. Channels and Observer Analytics SQLite
//          fallbacks honor regional and area filters exactly.
//       3. Topology rollup resolves certain hops against the node table active
//          at fold time.

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/meshcore-analyzer/lora"
	"github.com/meshcore-analyzer/packetpath"
)

const (
	// rollupBucketSec is the width of each historical rollup bucket (10 min).
	// 30 days = 4,320 buckets.
	rollupBucketSec = 600

	// rollupScatterCap bounds scatter samples kept per 10-minute bucket so
	// 30 days of scatter points stay bounded (~1 MiB max) while merging evenly
	// into the 500-1000 point rfScatter chart.
	rollupScatterCap = 16

	// rollupBackfillChunkSize bounds SQLite chunk size during startup backfill.
	rollupBackfillChunkSize = 2000
)

// topoReachTally tracks hop-distance min/max/count from an observer to a relay.
type topoReachTally struct {
	minDist, maxDist, count int
}

// compactReach is the pointer-free 8-byte rollup form of topoReachTally.
type compactReach struct {
	minDist uint16
	maxDist uint16
	count   uint32
}

// compactHashNode summarizes one node's adverts within a 10-minute bucket.
type compactHashNode struct {
	hashSize uint8
	packets  uint32
	lastSeen string
}

// rollupRFBucket holds exact, pointer-minimal RF counts for one 10-min bucket.
type rollupRFBucket struct {
	obs          int
	txs          int
	snr          map[uint64]uint32
	rssi         map[uint64]uint32
	sizes        map[uint16]uint32
	payloadTypes map[int]uint32
	hours        map[string]uint32
	snrByType    map[string]snrSummary
	snrByHour    map[string]snrSummary
	scatter      rfScatter
	firstTS      string
	lastTS       string
}

func newRollupRFBucket() *rollupRFBucket {
	return &rollupRFBucket{
		snr:          make(map[uint64]uint32),
		rssi:         make(map[uint64]uint32),
		sizes:        make(map[uint16]uint32),
		payloadTypes: make(map[int]uint32),
		hours:        make(map[string]uint32, 2),
		snrByType:    make(map[string]snrSummary, 4),
		snrByHour:    make(map[string]snrSummary, 2),
		scatter:      rfScatter{cap: rollupScatterCap},
	}
}

func (b *rollupRFBucket) addTime(ts string) {
	if ts == "" {
		return
	}
	if b.firstTS == "" || ts < b.firstTS {
		b.firstTS = ts
	}
	if ts > b.lastTS {
		b.lastTS = ts
	}
}

// addTransmission mirrors rfStats.addTransmission line-for-line so folded RF
// statistics match live computeAnalyticsRF identically.
func (b *rollupRFBucket) addTransmission(tx *StoreTx) {
	if tx.Hash != "" {
		b.txs++
		if n := tx.frameBytes(); n > 0 && n <= math.MaxUint16 {
			b.sizes[uint16(n)]++
		}
		if tx.PayloadType != nil {
			b.payloadTypes[*tx.PayloadType]++
		}
	}
	if len(tx.Observations) == 0 {
		b.obs++
		b.addTime(tx.FirstSeen)
		if !isObserverTX(tx.Direction) {
			if tx.SNR != nil {
				b.snr[math.Float64bits(*tx.SNR)]++
			}
			if tx.RSSI != nil {
				b.rssi[math.Float64bits(*tx.RSSI)]++
			}
		}
		if hr := hourOf(tx.FirstSeen); hr != "" {
			b.hours[hr]++
		}
		return
	}
	typeLabel := ""
	var hours [4]string
	seen := hours[:0]
	for _, obs := range tx.Observations {
		b.obs++
		b.addTime(obs.Timestamp)
		if !obs.isOwnTransmission() {
			if obs.RSSI != nil {
				b.rssi[math.Float64bits(*obs.RSSI)]++
			}
			if obs.SNR != nil {
				snr := *obs.SNR
				b.snr[math.Float64bits(snr)]++
				if typeLabel == "" {
					typeLabel = payloadTypeLabel(tx)
				}
				ts := b.snrByType[typeLabel]
				ts.add(snr)
				b.snrByType[typeLabel] = ts
				if obs.RSSI != nil {
					b.scatter.add(rfScatterPoint{SNR: snr, RSSI: *obs.RSSI})
				}
				if hr := hourOf(obs.Timestamp); hr != "" {
					hs := b.snrByHour[hr]
					hs.add(snr)
					b.snrByHour[hr] = hs
				}
			}
		}
		hr := hourOf(obs.Timestamp)
		if hr == "" || (tx.Hash != "" && slices.Contains(seen, hr)) {
			continue
		}
		seen = append(seen, hr)
		b.hours[hr]++
	}
}

func (b *rollupRFBucket) mergeInto(r *rfStats) {
	r.obs += b.obs
	r.txs += b.txs
	for bits, n := range b.snr {
		r.snr[math.Float64frombits(bits)] += int(n)
	}
	for bits, n := range b.rssi {
		r.rssi[math.Float64frombits(bits)] += int(n)
	}
	for sz, n := range b.sizes {
		r.sizes[float64(sz)] += int(n)
	}
	for pt, n := range b.payloadTypes {
		r.payloadTypes[pt] += int(n)
	}
	for hr, n := range b.hours {
		r.hours[hr] += int(n)
	}
	for name, a := range b.snrByType {
		snrGroup(r.snrByType, name).merge(a)
	}
	for hr, a := range b.snrByHour {
		snrGroup(r.snrByHour, hr).merge(a)
	}
	for _, pt := range b.scatter.points {
		r.scatter.add(pt)
	}
	r.addTime(b.firstTS)
	r.addTime(b.lastTS)
}

// The longest prefix belongs to the same ten minutes as the count. Keep
// its interned ID so each node needs just one extra uint32 in the bucket.
type rollupTopoNode struct {
	count uint32
	hop   uint32
}

// rollupTopoBucket holds compact integer-keyed topology counts for one 10-min bucket.
type rollupTopoBucket struct {
	hopCounts     map[int]uint32
	nodes         map[uint32]rollupTopoNode
	pairCount     map[uint64]uint32
	perObserverPK map[uint64]compactReach
}

func newRollupTopoBucket() *rollupTopoBucket {
	return &rollupTopoBucket{
		hopCounts:     make(map[int]uint32),
		nodes:         make(map[uint32]rollupTopoNode),
		pairCount:     make(map[uint64]uint32),
		perObserverPK: make(map[uint64]compactReach),
	}
}

// rollupHashBucket holds hash-size statistics for one 10-min bucket.
type rollupHashBucket struct {
	total  uint32
	dist   [3]uint32
	hops   map[uint32]uint32
	byNode map[uint32]compactHashNode
}

func newRollupHashBucket() *rollupHashBucket {
	return &rollupHashBucket{
		hops:   make(map[uint32]uint32),
		byNode: make(map[uint32]compactHashNode),
	}
}

// rollupAirtimeBucket holds preset-independent relay-airtime counts for one
// 10-min bucket. Storing sum(distinctRelayCount) per (payloadType, advertKind,
// frameBytes) lets runtime LoRa preset changes compute exact TimeOnAir scores.
type rollupAirtimeBucket struct {
	counts       map[uint16]uint32
	relaysBySize map[uint32]int64
}

func newRollupAirtimeBucket() *rollupAirtimeBucket {
	return &rollupAirtimeBucket{
		counts:       make(map[uint16]uint32),
		relaysBySize: make(map[uint32]int64),
	}
}

// advertKindCode encodes packetpath.AdvertKind's four states in 2 bits.
func advertKindCode(mask uint8) uint8 {
	switch mask & (packetpath.AdvertFlood | packetpath.AdvertDirectEmptyPath) {
	case packetpath.AdvertFlood:
		return 1
	case packetpath.AdvertDirectEmptyPath:
		return 2
	case packetpath.AdvertFlood | packetpath.AdvertDirectEmptyPath:
		return 3
	default:
		return 0
	}
}

func advertKindFromCode(pt int, code uint8) string {
	if pt != PayloadADVERT {
		return ""
	}
	switch code {
	case 1:
		return "flood"
	case 2:
		return "zero_hop"
	case 3:
		return "mixed"
	default:
		return "other"
	}
}

// rollupBucket groups all four per-10-minute accumulators under one map key.
type rollupBucket struct {
	rf      *rollupRFBucket
	topo    *rollupTopoBucket
	hash    *rollupHashBucket
	airtime *rollupAirtimeBucket
}

// AnalyticsRollup holds compact 10-minute historical aggregates for
// transmissions older than the live in-memory PacketStore (up to retentionHours).
type AnalyticsRollup struct {
	mu sync.RWMutex

	buckets map[int64]*rollupBucket

	// Intern tables shared across buckets (protected by mu).
	pkID   map[string]uint32
	pkStr  []string
	pkName []string

	obsID   map[string]uint32
	obsStr  []string
	obsName []string

	hopID  map[string]uint32
	hopStr []string

	// evictedDuringBackfill records tx IDs folded by eviction while
	// BackfillAnalyticsRollup is scanning SQLite so backfill never folds them
	// a second time. Cleared as soon as backfill completes.
	backfilling           bool
	evictedDuringBackfill map[int]struct{}

	foldedTxCount atomic.Int64
	backfillDone  atomic.Bool
}

func newAnalyticsRollup() *AnalyticsRollup {
	return &AnalyticsRollup{
		buckets: make(map[int64]*rollupBucket),
		pkID:    make(map[string]uint32),
		obsID:   make(map[string]uint32),
		hopID:   make(map[string]uint32),
	}
}

// HasData reports whether at least one historical/evicted transmission has
// been folded into the rollup and remains unpruned.
func (r *AnalyticsRollup) HasData() bool {
	return r != nil && r.foldedTxCount.Load() > 0
}

// BucketCount returns the number of active 10-minute buckets (for tests/metrics).
func (r *AnalyticsRollup) BucketCount() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	n := len(r.buckets)
	r.mu.RUnlock()
	return n
}

func (r *AnalyticsRollup) internPKLocked(pkLower string) uint32 {
	if id, ok := r.pkID[pkLower]; ok {
		return id
	}
	id := uint32(len(r.pkStr))
	r.pkID[pkLower] = id
	r.pkStr = append(r.pkStr, pkLower)
	r.pkName = append(r.pkName, "")
	return id
}

func (r *AnalyticsRollup) internObsLocked(idStr, name string) uint32 {
	if id, ok := r.obsID[idStr]; ok {
		if name != "" && r.obsName[id] == "" {
			r.obsName[id] = name
		}
		return id
	}
	id := uint32(len(r.obsStr))
	r.obsID[idStr] = id
	r.obsStr = append(r.obsStr, idStr)
	r.obsName = append(r.obsName, name)
	return id
}

func (r *AnalyticsRollup) internHopLocked(hop string) uint32 {
	if id, ok := r.hopID[hop]; ok {
		return id
	}
	id := uint32(len(r.hopStr))
	r.hopID[hop] = id
	r.hopStr = append(r.hopStr, hop)
	return id
}

func (r *AnalyticsRollup) getBucketLocked(bucketSec int64) *rollupBucket {
	b := r.buckets[bucketSec]
	if b == nil {
		b = &rollupBucket{
			rf:      newRollupRFBucket(),
			topo:    newRollupTopoBucket(),
			hash:    newRollupHashBucket(),
			airtime: newRollupAirtimeBucket(),
		}
		r.buckets[bucketSec] = b
	}
	return b
}

func rollupBucketKey(ts string) (int64, bool) {
	t, ok := parseStoreTime(ts)
	if !ok {
		return 0, false
	}
	sec := t.UTC().Unix()
	return sec - ((sec%rollupBucketSec)+rollupBucketSec)%rollupBucketSec, true
}

func parseRollupWindow(window TimeWindow) (sinceUnix, untilUnix int64, hasSince, hasUntil bool) {
	if window.IsZero() {
		return 0, 0, false, false
	}
	if window.Since != "" {
		if t, err := parseAnyRFC3339(window.Since); err == nil {
			sinceUnix = t.UTC().Unix()
			hasSince = true
		}
	}
	if window.Until != "" {
		if t, err := parseAnyRFC3339(window.Until); err == nil {
			untilUnix = t.UTC().Unix()
			hasUntil = true
		}
	}
	return sinceUnix, untilUnix, hasSince, hasUntil
}

func rollupBucketMatches(bucketSec, sinceUnix, untilUnix int64, hasSince, hasUntil bool) bool {
	if hasSince && bucketSec+rollupBucketSec <= sinceUnix {
		return false
	}
	if hasUntil && bucketSec > untilUnix {
		return false
	}
	return true
}

// foldBatch folds a batch of transmissions into their 10-minute rollup buckets.
// fromEviction records tx IDs when backfill is concurrently in progress so
// backfill skips them. Caller may hold s.mu (strict order: s.mu -> r.mu).
func (r *AnalyticsRollup) foldBatch(txs []*StoreTx, pm *prefixMap, fromEviction bool) int {
	if r == nil || len(txs) == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	var sc pathScope
	var union repeaterUnion
	hopCache := make(map[string]*nodeInfo)
	resolveHop := func(hop string) *nodeInfo {
		if pm == nil {
			return nil
		}
		if cached, ok := hopCache[hop]; ok {
			return cached
		}
		n := certainHopNode(hop, pm)
		hopCache[hop] = n
		return n
	}
	nodes := make([]*nodeInfo, 0, 16)
	folded := 0

	for _, tx := range txs {
		if tx == nil {
			continue
		}
		if fromEviction && r.backfilling {
			if r.evictedDuringBackfill == nil {
				r.evictedDuringBackfill = make(map[int]struct{})
			}
			r.evictedDuringBackfill[tx.ID] = struct{}{}
		}
		bSec, ok := rollupBucketKey(tx.FirstSeen)
		if !ok {
			continue
		}
		b := r.getBucketLocked(bSec)
		folded++

		// 1. RF stats (mirrors rfStats.addTransmission)
		b.rf.addTransmission(tx)

		// 2. Topology stats (mirrors computeAnalyticsTopology with unfiltered pathScope)
		if p, ok := sc.path(tx); ok && len(p.hops) > 0 {
			hops := p.hops
			nodes = nodes[:0]
			certain := true
			from := advertOriginator(tx)
			for _, h := range hops {
				node := resolveHop(h)
				if node != nil && (strings.EqualFold(node.PublicKey, from) || slices.Contains(nodes, node)) {
					node = nil
				}
				if node == nil {
					certain = false
				}
				nodes = append(nodes, node)
			}
			n := len(hops)
			b.topo.hopCounts[n]++
			if certain {
				obsIdx := r.internObsLocked(p.observerID, p.observer)
				var pkIDs [16]uint32
				var pkSlice []uint32
				if n <= len(pkIDs) {
					pkSlice = pkIDs[:n]
				} else {
					pkSlice = make([]uint32, n)
				}
				for i, node := range nodes {
					pkLower := strings.ToLower(node.PublicKey)
					id := r.internPKLocked(pkLower)
					pkSlice[i] = id
					tally := b.topo.nodes[id]
					if tally.count == 0 || len(hops[i]) > len(r.hopStr[tally.hop]) {
						tally.hop = r.internHopLocked(hops[i])
					}
					tally.count++
					b.topo.nodes[id] = tally
					// Mirror computeAnalyticsTopology's ownTX distance rule:
					// a TX report ends with the observer itself.
					dist := n - i
					if p.ownTX {
						dist--
					}
					if dist <= 0 {
						continue
					}
					rk := (uint64(obsIdx) << 32) | uint64(id)
					d16 := uint16(min(dist, math.MaxUint16))
					cur, exists := b.topo.perObserverPK[rk]
					if !exists {
						cur = compactReach{minDist: d16, maxDist: d16, count: 1}
					} else {
						if d16 < cur.minDist {
							cur.minDist = d16
						}
						if d16 > cur.maxDist {
							cur.maxDist = d16
						}
						cur.count++
					}
					b.topo.perObserverPK[rk] = cur
				}
				for i := 0; i < n-1; i++ {
					a, c := pkSlice[i], pkSlice[i+1]
					if r.pkStr[a] > r.pkStr[c] {
						a, c = c, a
					}
					b.topo.pairCount[(uint64(a)<<32)|uint64(c)]++
				}
			}
		}

		// 3. Hash Sizes (mirrors computeSelectedHashSizes)
		if head := tx.frameHead(); head != "" {
			if routeType, actualPathByte, ok := packetpath.PathByte(head); ok {
				hashSize := int((actualPathByte>>6)&0x3) + 1
				if hashSize <= 3 {
					if tx.PayloadType != nil && *tx.PayloadType == PayloadADVERT && tx.DecodedJSON != "" {
						if d := tx.ParsedDecoded(); d != nil {
							pk, _ := d["pubKey"].(string)
							if pk == "" {
								pk, _ = d["public_key"].(string)
							}
							if pk != "" {
								name, _ := d["name"].(string)
								if name == "" {
									if len(pk) >= 8 {
										name = pk[:8]
									} else {
										name = pk
									}
								}
								isUndeclaredZeroHop := (routeType == RouteDirect || routeType == RouteTransportDirect) && actualPathByte == 0x00
								pkIdx := r.internPKLocked(pk)
								cur, exists := b.hash.byNode[pkIdx]
								if !exists {
									initHS := uint8(hashSize)
									if isUndeclaredZeroHop {
										initHS = 0
									}
									cur = compactHashNode{hashSize: initHS, packets: 1, lastSeen: tx.FirstSeen}
									r.pkName[pkIdx] = name
								} else {
									cur.packets++
									if tx.FirstSeen >= cur.lastSeen {
										if !isUndeclaredZeroHop {
											cur.hashSize = uint8(hashSize)
										}
										cur.lastSeen = tx.FirstSeen
										r.pkName[pkIdx] = name
									} else if cur.hashSize == 0 && !isUndeclaredZeroHop {
										cur.hashSize = uint8(hashSize)
									}
								}
								b.hash.byNode[pkIdx] = cur
							}
						}
					}
					if hops := txGetParsedPath(tx); len(hops) > 0 {
						b.hash.total++
						b.hash.dist[hashSize-1]++
						for _, h := range hops {
							b.hash.hops[r.internHopLocked(h)]++
						}
					}
				}
			}
		}

		// 4. Relay Airtime Share (preset-independent, mirrors computeRelayAirtimeShare)
		if tx.PayloadType != nil {
			pt := *tx.PayloadType
			var advCode uint8
			if pt == PayloadADVERT {
				advCode = advertKindCode(tx.AdvertRouteEvidence)
			}
			ptKey := (uint16(pt&0x3FFF) << 2) | uint16(advCode)
			b.airtime.counts[ptKey]++
			relays := distinctRelayCount(tx, &union)
			if relays > 0 {
				fb := tx.frameBytes()
				if fb > math.MaxUint16 {
					fb = math.MaxUint16
				}
				szKey := (uint32(ptKey) << 16) | uint32(fb)
				b.airtime.relaysBySize[szKey] += int64(relays)
			}
		}
	}

	if folded > 0 {
		r.foldedTxCount.Add(int64(folded))
	}
	return folded
}

// PruneOlderThan removes 10-minute buckets that ended at or before cutoff.
func (r *AnalyticsRollup) PruneOlderThan(cutoff time.Time) int {
	if r == nil || !r.HasData() {
		return 0
	}
	cutoffUnix := cutoff.UTC().Unix()
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := 0
	var removedTxs int64
	for bSec, b := range r.buckets {
		if bSec+rollupBucketSec <= cutoffUnix {
			removedTxs += int64(b.rf.txs)
			delete(r.buckets, bSec)
			removed++
		}
	}
	if len(r.buckets) == 0 {
		r.foldedTxCount.Store(0)
	} else if removedTxs > 0 {
		if cur := r.foldedTxCount.Add(-removedTxs); cur < 0 {
			r.foldedTxCount.Store(0)
		}
	}
	if removed > 0 {
		r.compactInternTablesLocked()
	}
	return removed
}

// compactInternTablesLocked reclaims interned pubkey, observer, and hop strings
// that are no longer referenced by any surviving bucket. Caller holds r.mu.Lock.
func (r *AnalyticsRollup) compactInternTablesLocked() {
	if len(r.buckets) == 0 {
		if len(r.pkStr) > 0 {
			r.pkID = make(map[string]uint32)
			r.pkStr = nil
			r.pkName = nil
		}
		if len(r.obsStr) > 0 {
			r.obsID = make(map[string]uint32)
			r.obsStr = nil
			r.obsName = nil
		}
		if len(r.hopStr) > 0 {
			r.hopID = make(map[string]uint32)
			r.hopStr = nil
		}
		return
	}

	pkUsed := make([]bool, len(r.pkStr))
	obsUsed := make([]bool, len(r.obsStr))
	hopUsed := make([]bool, len(r.hopStr))

	for _, b := range r.buckets {
		for pkIdx, tally := range b.topo.nodes {
			pkUsed[pkIdx] = true
			hopUsed[tally.hop] = true
		}
		for pairKey := range b.topo.pairCount {
			pkUsed[uint32(pairKey>>32)] = true
			pkUsed[uint32(pairKey)] = true
		}
		for rk := range b.topo.perObserverPK {
			obsUsed[uint32(rk>>32)] = true
			pkUsed[uint32(rk)] = true
		}
		for hopIdx := range b.hash.hops {
			hopUsed[hopIdx] = true
		}
		for pkIdx := range b.hash.byNode {
			pkUsed[pkIdx] = true
		}
	}

	needCompact := func(used []bool) (live int, ok bool) {
		for _, u := range used {
			if u {
				live++
			}
		}
		dead := len(used) - live
		return live, dead > 0 && (dead*4 >= len(used) || dead >= 256)
	}

	pkLive, compactPK := needCompact(pkUsed)
	obsLive, compactObs := needCompact(obsUsed)
	hopLive, compactHop := needCompact(hopUsed)
	if !compactPK && !compactObs && !compactHop {
		return
	}

	var pkRemap, obsRemap, hopRemap []uint32
	if compactPK {
		pkRemap = make([]uint32, len(r.pkStr))
		newID := make(map[string]uint32, pkLive)
		newStr := make([]string, 0, pkLive)
		newName := make([]string, 0, pkLive)
		for oldIdx, u := range pkUsed {
			if !u {
				continue
			}
			id := uint32(len(newStr))
			pkRemap[oldIdx] = id
			newID[r.pkStr[oldIdx]] = id
			newStr = append(newStr, r.pkStr[oldIdx])
			newName = append(newName, r.pkName[oldIdx])
		}
		r.pkID, r.pkStr, r.pkName = newID, newStr, newName
	}
	if compactObs {
		obsRemap = make([]uint32, len(r.obsStr))
		newID := make(map[string]uint32, obsLive)
		newStr := make([]string, 0, obsLive)
		newName := make([]string, 0, obsLive)
		for oldIdx, u := range obsUsed {
			if !u {
				continue
			}
			id := uint32(len(newStr))
			obsRemap[oldIdx] = id
			newID[r.obsStr[oldIdx]] = id
			newStr = append(newStr, r.obsStr[oldIdx])
			newName = append(newName, r.obsName[oldIdx])
		}
		r.obsID, r.obsStr, r.obsName = newID, newStr, newName
	}
	if compactHop {
		hopRemap = make([]uint32, len(r.hopStr))
		newID := make(map[string]uint32, hopLive)
		newStr := make([]string, 0, hopLive)
		for oldIdx, u := range hopUsed {
			if !u {
				continue
			}
			id := uint32(len(newStr))
			hopRemap[oldIdx] = id
			newID[r.hopStr[oldIdx]] = id
			newStr = append(newStr, r.hopStr[oldIdx])
		}
		r.hopID, r.hopStr = newID, newStr
	}

	mapPK := func(id uint32) uint32 {
		if compactPK {
			return pkRemap[id]
		}
		return id
	}
	mapObs := func(id uint32) uint32 {
		if compactObs {
			return obsRemap[id]
		}
		return id
	}
	mapHop := func(id uint32) uint32 {
		if compactHop {
			return hopRemap[id]
		}
		return id
	}

	for _, b := range r.buckets {
		if compactPK || compactHop {
			if len(b.topo.nodes) > 0 {
				next := make(map[uint32]rollupTopoNode, len(b.topo.nodes))
				for pkIdx, tally := range b.topo.nodes {
					tally.hop = mapHop(tally.hop)
					next[mapPK(pkIdx)] = tally
				}
				b.topo.nodes = next
			}
		}
		if compactPK && len(b.topo.pairCount) > 0 {
			next := make(map[uint64]uint32, len(b.topo.pairCount))
			for pairKey, c := range b.topo.pairCount {
				a := mapPK(uint32(pairKey >> 32))
				p := mapPK(uint32(pairKey))
				next[(uint64(a)<<32)|uint64(p)] = c
			}
			b.topo.pairCount = next
		}
		if (compactPK || compactObs) && len(b.topo.perObserverPK) > 0 {
			next := make(map[uint64]compactReach, len(b.topo.perObserverPK))
			for rk, reach := range b.topo.perObserverPK {
				o := mapObs(uint32(rk >> 32))
				p := mapPK(uint32(rk))
				next[(uint64(o)<<32)|uint64(p)] = reach
			}
			b.topo.perObserverPK = next
		}
		if compactHop && len(b.hash.hops) > 0 {
			next := make(map[uint32]uint32, len(b.hash.hops))
			for hopIdx, c := range b.hash.hops {
				next[mapHop(hopIdx)] = c
			}
			b.hash.hops = next
		}
		if compactPK && len(b.hash.byNode) > 0 {
			next := make(map[uint32]compactHashNode, len(b.hash.byNode))
			for pkIdx, hn := range b.hash.byNode {
				next[mapPK(pkIdx)] = hn
			}
			b.hash.byNode = next
		}
	}
}

// mergeRF merges matching 10-minute RF buckets into r.
// Caller holds s.mu.RLock() (strict order: s.mu -> r.mu).
func (r *AnalyticsRollup) mergeRF(dst *rfStats, window TimeWindow) {
	if r == nil || !r.HasData() {
		return
	}
	sinceUnix, untilUnix, hasSince, hasUntil := parseRollupWindow(window)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.buckets) == 0 {
		return
	}
	keys := make([]int64, 0, len(r.buckets))
	for bSec := range r.buckets {
		if rollupBucketMatches(bSec, sinceUnix, untilUnix, hasSince, hasUntil) {
			keys = append(keys, bSec)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, bSec := range keys {
		r.buckets[bSec].rf.mergeInto(dst)
	}
}

// mergeTopology merges matching 10-minute topology buckets into the live
// computeAnalyticsTopology accumulators. Caller holds s.mu.RLock().
func (r *AnalyticsRollup) mergeTopology(
	window TimeWindow,
	hopCounts map[int]int,
	nodeCount map[string]int,
	pairCount map[string]int,
	longestHop map[string]string,
	observerMap map[string]string,
	perObserverPK map[string]map[string]*topoReachTally,
) {
	if r == nil || !r.HasData() {
		return
	}
	sinceUnix, untilUnix, hasSince, hasUntil := parseRollupWindow(window)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.buckets) == 0 {
		return
	}
	for bSec, b := range r.buckets {
		if !rollupBucketMatches(bSec, sinceUnix, untilUnix, hasSince, hasUntil) {
			continue
		}
		tb := b.topo
		for h, c := range tb.hopCounts {
			hopCounts[h] += int(c)
		}
		for pkIdx, tally := range tb.nodes {
			pk := r.pkStr[pkIdx]
			nodeCount[pk] += int(tally.count)
			if h := r.hopStr[tally.hop]; len(h) > len(longestHop[pk]) {
				longestHop[pk] = h
			}
		}
		for pairKey, c := range tb.pairCount {
			a := r.pkStr[uint32(pairKey>>32)]
			p := r.pkStr[uint32(pairKey)]
			if a > p {
				a, p = p, a
			}
			pairCount[a+"|"+p] += int(c)
		}
		for rk, rt := range tb.perObserverPK {
			obsIdx := uint32(rk >> 32)
			pkIdx := uint32(rk)
			obsID := r.obsStr[obsIdx]
			if obsID != "" {
				if _, exists := observerMap[obsID]; !exists || observerMap[obsID] == "" {
					observerMap[obsID] = r.obsName[obsIdx]
				}
			}
			pk := r.pkStr[pkIdx]
			reach := perObserverPK[obsID]
			if reach == nil {
				reach = make(map[string]*topoReachTally)
				perObserverPK[obsID] = reach
			}
			t := reach[pk]
			if t == nil {
				reach[pk] = &topoReachTally{minDist: int(rt.minDist), maxDist: int(rt.maxDist), count: int(rt.count)}
			} else {
				if int(rt.minDist) < t.minDist {
					t.minDist = int(rt.minDist)
				}
				if int(rt.maxDist) > t.maxDist {
					t.maxDist = int(rt.maxDist)
				}
				t.count += int(rt.count)
			}
		}
	}
}

// mergeHashSizes feeds historical hash-size data to computeSelectedHashSizes.
// Unwindowed node advert summaries (addNode) span all non-pruned buckets (#2731);
// packet distribution, hourly counts, and hop frequencies honor window (#2732).
// Caller holds s.mu.RLock().
func (r *AnalyticsRollup) mergeHashSizes(
	window TimeWindow,
	addNode func(pk, name string, hashSize, packets int, lastSeen string),
	addBucketStats func(hour string, c1, c2, c3 int),
	addHop func(hop string, count int),
) {
	if r == nil || !r.HasData() {
		return
	}
	sinceUnix, untilUnix, hasSince, hasUntil := parseRollupWindow(window)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.buckets) == 0 {
		return
	}
	// Ascending order so newer bucket advert hash sizes overwrite older ones.
	keys := make([]int64, 0, len(r.buckets))
	for bSec := range r.buckets {
		keys = append(keys, bSec)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	for _, bSec := range keys {
		hb := r.buckets[bSec].hash
		// Node hash-size attribution is always unwindowed (#2731).
		for pkIdx, info := range hb.byNode {
			addNode(r.pkStr[pkIdx], r.pkName[pkIdx], int(info.hashSize), int(info.packets), info.lastSeen)
		}
		// Packet distribution, hourly series, and top hops honor window (#2732).
		if !rollupBucketMatches(bSec, sinceUnix, untilUnix, hasSince, hasUntil) {
			continue
		}
		if hb.total > 0 {
			hr := time.Unix(bSec, 0).UTC().Format("2006-01-02T15")
			addBucketStats(hr, int(hb.dist[0]), int(hb.dist[1]), int(hb.dist[2]))
			for hopIdx, c := range hb.hops {
				addHop(r.hopStr[hopIdx], int(c))
			}
		}
	}
}

// mergeAirtime computes exact relay-airtime counts and Time-on-Air scores for
// matching 10-minute buckets under the current LoRa preset.
// Caller holds s.mu.RLock().
func (r *AnalyticsRollup) mergeAirtime(window TimeWindow, preset lora.Preset, add func(pt int, advertKind string, count int, score int64)) {
	if r == nil || !r.HasData() {
		return
	}
	sinceUnix, untilUnix, hasSince, hasUntil := parseRollupWindow(window)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.buckets) == 0 {
		return
	}
	totalCounts := make(map[uint16]int)
	totalRelays := make(map[uint32]int64)
	for bSec, b := range r.buckets {
		if !rollupBucketMatches(bSec, sinceUnix, untilUnix, hasSince, hasUntil) {
			continue
		}
		ab := b.airtime
		for k, c := range ab.counts {
			totalCounts[k] += int(c)
		}
		for k, rel := range ab.relaysBySize {
			totalRelays[k] += rel
		}
	}
	// Cache ToA per frame size so each distinct size computes once.
	toaCache := make(map[uint16]int64, 32)
	scoresByPT := make(map[uint16]int64, len(totalCounts))
	for szKey, relSum := range totalRelays {
		ptKey := uint16(szKey >> 16)
		fb := uint16(szKey)
		toa, ok := toaCache[fb]
		if !ok {
			toa = int64(lora.TimeOnAir(int(fb), preset))
			toaCache[fb] = toa
		}
		scoresByPT[ptKey] += toa * relSum
	}
	for ptKey, count := range totalCounts {
		pt := int(ptKey >> 2)
		advCode := uint8(ptKey & 0x3)
		add(pt, advertKindFromCode(pt, advCode), count, scoresByPT[ptKey])
	}
}

// BackfillAnalyticsRollup scans SQLite rows older than the loaded in-memory
// PacketStore (still within retentionHours) once StartupLoadDone closes and
// folds them into s.rollup in bounded chunks. Strictly read-only (#1283).
func (s *PacketStore) BackfillAnalyticsRollup(ctx context.Context) {
	if s == nil || s.db == nil || s.db.conn == nil || s.rollup == nil {
		return
	}
	select {
	case <-s.StartupLoadDone():
	case <-ctx.Done():
		return
	}

	s.mu.RLock()
	capStartID := s.loadCapStartID
	oldestLoaded := s.oldestLoaded
	retHours := s.retentionHours
	liveCount := len(s.packets)
	if oldestLoaded == "" && liveCount > 0 {
		oldestLoaded = s.packets[0].FirstSeen
	}
	s.mu.RUnlock()

	var baseConds []string
	var retentionCutoff string
	if retHours > 0 {
		retentionCutoff = time.Now().UTC().Add(-time.Duration(retHours * float64(time.Hour))).Format(time.RFC3339)
		baseConds = append(baseConds, fmt.Sprintf("t2.first_seen >= '%s'", retentionCutoff))
	}
	switch {
	case capStartID > 0:
		baseConds = append(baseConds, fmt.Sprintf("t2.id < %d", capStartID))
	case oldestLoaded != "":
		baseConds = append(baseConds, fmt.Sprintf("t2.first_seen < '%s'", oldestLoaded))
	case liveCount > 0:
		return
	}

	// Mark backfilling so any concurrent eviction records its tx IDs.
	s.rollup.mu.Lock()
	s.rollup.backfilling = true
	s.rollup.mu.Unlock()
	defer func() {
		s.rollup.mu.Lock()
		s.rollup.backfilling = false
		s.rollup.evictedDuringBackfill = nil
		s.rollup.mu.Unlock()
		s.rollup.backfillDone.Store(true)
	}()

	_, pm := s.getCachedNodesAndPM()

	obsRawHexCol := ""
	if s.db.hasObsRawHex {
		obsRawHexCol = ", o.raw_hex"
	}
	scopeNameCol := ""
	if s.db.hasScopeName {
		scopeNameCol = ", t.scope_name"
	}

	var cursorID int64 = -1
	totalFolded := 0
	t0 := time.Now()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		conds := append(append([]string{}, baseConds...), fmt.Sprintf("t2.id > %d", cursorID))
		whereClause := "WHERE " + strings.Join(conds, " AND ")

		var chunkSQL string
		if s.db.isV3 {
			chunkSQL = `SELECT t.id, t.raw_hex, t.hash, t.first_seen, t.route_type,
					t.payload_type, t.payload_version, t.decoded_json,
					o.id, obs.id, obs.name, COALESCE(obs.iata, ''), o.direction,
					o.snr, o.rssi, o.score, o.path_json, o.timestamp` + obsRawHexCol + scopeNameCol + `
				FROM (SELECT * FROM transmissions t2 ` + whereClause + ` ORDER BY t2.id ASC LIMIT ` + fmt.Sprintf("%d", rollupBackfillChunkSize) + `) AS t
				LEFT JOIN observations o ON o.transmission_id = t.id
				LEFT JOIN observers obs ON obs.idx = o.observer_idx
				ORDER BY t.id ASC, o.timestamp DESC`
		} else {
			chunkSQL = `SELECT t.id, t.raw_hex, t.hash, t.first_seen, t.route_type,
					t.payload_type, t.payload_version, t.decoded_json,
					o.id, o.observer_id, o.observer_name, COALESCE(obs.iata, ''), o.direction,
					o.snr, o.rssi, o.score, o.path_json, o.timestamp` + obsRawHexCol + scopeNameCol + `
				FROM (SELECT * FROM transmissions t2 ` + whereClause + ` ORDER BY t2.id ASC LIMIT ` + fmt.Sprintf("%d", rollupBackfillChunkSize) + `) AS t
				LEFT JOIN observations o ON o.transmission_id = t.id
				LEFT JOIN observers obs ON obs.id = o.observer_id
				ORDER BY t.id ASC, o.timestamp DESC`
		}

		rows, err := s.db.conn.QueryContext(ctx, chunkSQL)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[rollup] backfill query error: %v", err)
			}
			return
		}
		chunk, err := s.scanChunk(rows, nil)
		rows.Close()
		if err != nil {
			log.Printf("[rollup] backfill scan error: %v", err)
			return
		}
		if len(chunk.packets) == 0 {
			break
		}

		if masks, err := s.db.advertEvidenceForIDs(advertTxIDs(chunk.packets)); err == nil && len(masks) > 0 {
			for _, tx := range chunk.packets {
				if mask := masks[tx.ID]; mask != 0 {
					tx.AdvertRouteEvidence |= mask
				}
			}
		}

		// Filter out any transmission currently live in RAM or already folded
		// by concurrent eviction so no transmission is ever double-counted.
		s.mu.RLock()
		s.rollup.mu.RLock()
		toFold := chunk.packets[:0]
		for _, tx := range chunk.packets {
			if _, live := s.byTxID[tx.ID]; live {
				continue
			}
			if _, ev := s.rollup.evictedDuringBackfill[tx.ID]; ev {
				continue
			}
			toFold = append(toFold, tx)
		}
		s.rollup.mu.RUnlock()
		s.mu.RUnlock()

		totalFolded += s.rollup.foldBatch(toFold, pm, false)
		cursorID = chunk.maxTxID
		if len(chunk.packets) < rollupBackfillChunkSize {
			break
		}
	}

	if totalFolded > 0 {
		log.Printf("[rollup] backfilled %d historical transmissions into %d 10-min buckets in %s",
			totalFolded, s.rollup.BucketCount(), time.Since(t0).Round(time.Millisecond))
		s.invalidateRollupAnalyticsCaches()
		s.refreshRollupRecomputers(ctx)
	}
}

func (s *PacketStore) invalidateRollupAnalyticsCaches() {
	s.cacheMu.Lock()
	s.rfCache = make(map[string]*cachedResult)
	s.topoCache = make(map[string]*cachedResult)
	s.hashCache = make(map[string]*cachedResult)
	s.chanCache = make(map[string]*cachedResult)
	s.cacheMu.Unlock()
}

func (s *PacketStore) refreshRollupRecomputers(ctx context.Context) {
	s.analyticsRecomputerMu.RLock()
	rcs := []*analyticsRecomputer{s.recompRF, s.recompTopology, s.recompHashSizes, s.recompChannels}
	s.analyticsRecomputerMu.RUnlock()
	for _, rc := range rcs {
		if rc == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
		rc.RecomputeNow()
	}
}

// cachedPMOrNil returns the cached prefixMap without touching SQLite.
// Safe to call under s.mu (strict order: s.mu -> s.cacheMu).
func (s *PacketStore) cachedPMOrNil() *prefixMap {
	s.cacheMu.Lock()
	pm := s.nodePM
	s.cacheMu.Unlock()
	return pm
}

// oldestInRAMLocked returns the oldest FirstSeen timestamp currently covered
// by s.packets. Caller holds s.mu.
func (s *PacketStore) oldestInRAMLocked() string {
	if len(s.packets) > 0 && s.packets[0].FirstSeen != "" {
		return s.packets[0].FirstSeen
	}
	return s.oldestLoaded
}

// historicalChannelCutoff reports whether SQLite may hold historical GRP_TXT
// rows matching window that are not in s.packets, returning the effective
// [since, until] bounds (RFC3339 strings, empty = unbounded).
func (s *PacketStore) historicalChannelBounds(window TimeWindow) (since, until string, ok bool) {
	if s.db == nil || s.db.conn == nil {
		return "", "", false
	}
	s.mu.RLock()
	hasHistorical := s.loadCapEdge != "" || s.evictedThrough != "" || (s.rollup != nil && s.rollup.HasData())
	oldest := s.oldestInRAMLocked()
	retHours := s.retentionHours
	edge := s.evictedThrough
	if s.loadCapEdge > edge {
		edge = s.loadCapEdge
	}
	if oldest > edge {
		edge = oldest
	}
	s.mu.RUnlock()

	if !hasHistorical {
		return "", "", false
	}
	if !window.IsZero() && window.Since != "" && oldest != "" && window.Since >= oldest && edge <= window.Since {
		return "", "", false
	}

	since = window.Since
	if retHours > 0 {
		retCutoff := time.Now().UTC().Add(-time.Duration(retHours * float64(time.Hour))).Format(time.RFC3339)
		if since == "" || retCutoff > since {
			since = retCutoff
		}
	}
	until = window.Until
	if edge != "" && (until == "" || edge < until) {
		until = edge
	}
	return since, until, true
}

// queryHistoricalChannelTxs loads historical GRP_TXT transmissions (payload_type=5)
// from SQLite for computeAnalyticsChannels when the requested window reaches
// older than RAM. Callers deduplicate against s.byTxID under s.mu.RLock().
func (s *PacketStore) queryHistoricalChannelTxs(regionObs map[string]bool, window TimeWindow) []*StoreTx {
	since, until, ok := s.historicalChannelBounds(window)
	if !ok {
		return nil
	}

	var conds []string
	var args []interface{}
	conds = append(conds, "t.payload_type = 5")
	if since != "" {
		conds = append(conds, "t.first_seen >= ?")
		args = append(args, since)
	}
	if until != "" {
		conds = append(conds, "t.first_seen <= ?")
		args = append(args, until)
	}
	whereClause := "WHERE " + strings.Join(conds, " AND ")

	var q string
	if regionObs != nil {
		if s.db.isV3 {
			q = `SELECT t.id, t.first_seen, t.decoded_json, obs.id
				FROM transmissions t
				JOIN observations o ON o.transmission_id = t.id
				JOIN observers obs ON obs.idx = o.observer_idx ` + whereClause + `
				ORDER BY t.id ASC`
		} else {
			q = `SELECT t.id, t.first_seen, t.decoded_json, o.observer_id
				FROM transmissions t
				JOIN observations o ON o.transmission_id = t.id ` + whereClause + `
				ORDER BY t.id ASC`
		}
	} else {
		q = `SELECT t.id, t.first_seen, t.decoded_json
			FROM transmissions t ` + whereClause + `
			ORDER BY t.id ASC`
	}

	rows, err := s.db.conn.Query(q, args...)
	if err != nil {
		log.Printf("[rollup] historical channels query error: %v", err)
		return nil
	}
	defer rows.Close()

	locFuzz := s.db.locationFuzzer()
	pt := 5
	if regionObs == nil {
		var out []*StoreTx
		for rows.Next() {
			var id int
			var fs, dj sql.NullString
			if err := rows.Scan(&id, &fs, &dj); err != nil {
				continue
			}
			tx := &StoreTx{
				ID:          id,
				FirstSeen:   nullStrVal(fs),
				PayloadType: &pt,
				DecodedJSON: nullStrVal(dj),
			}
			redactStoreTx(locFuzz, tx)
			out = append(out, tx)
		}
		return out
	}

	byID := make(map[int]*StoreTx)
	var out []*StoreTx
	for rows.Next() {
		var id int
		var fs, dj, obsID sql.NullString
		if err := rows.Scan(&id, &fs, &dj, &obsID); err != nil {
			continue
		}
		oid := nullStrVal(obsID)
		if !regionObs[oid] {
			continue
		}
		tx := byID[id]
		if tx == nil {
			tx = &StoreTx{
				ID:          id,
				FirstSeen:   nullStrVal(fs),
				PayloadType: &pt,
				DecodedJSON: nullStrVal(dj),
			}
			redactStoreTx(locFuzz, tx)
			byID[id] = tx
			out = append(out, tx)
		}
		tx.Observations = append(tx.Observations, &StoreObs{ObserverID: oid})
	}
	return out
}

// queryHistoricalObserverObs loads historical observations for one observer
// from SQLite when the requested window reaches older than RAM. Callers
// deduplicate against live obs IDs under s.mu.RLock().
func (s *PacketStore) queryHistoricalObserverObs(observerID string, since time.Time) ([]*StoreObs, map[int]*StoreTx) {
	if s.db == nil || s.db.conn == nil || observerID == "" {
		return nil, nil
	}
	s.mu.RLock()
	hasHistorical := s.loadCapEdge != "" || s.evictedThrough != "" || (s.rollup != nil && s.rollup.HasData())
	covered := s.holdsAllObsSince(since)
	retHours := s.retentionHours
	s.mu.RUnlock()

	if !hasHistorical || covered {
		return nil, nil
	}

	effectiveSince := since.UTC()
	if retHours > 0 {
		retCutoff := time.Now().UTC().Add(-time.Duration(retHours * float64(time.Hour)))
		if retCutoff.After(effectiveSince) {
			effectiveSince = retCutoff
		}
	}

	var rows *sql.Rows
	var err error
	if s.db.isV3 {
		var obsIdx int64
		var obsName, obsIATA sql.NullString
		if err := s.db.conn.QueryRow(`SELECT idx, name, COALESCE(iata, '') FROM observers WHERE id = ?`, observerID).Scan(&obsIdx, &obsName, &obsIATA); err != nil {
			return nil, nil
		}
		rows, err = s.db.conn.Query(`
			SELECT o.id, o.transmission_id, o.direction, o.snr, o.rssi, o.score, o.path_json, o.timestamp,
				t.raw_hex, t.hash, t.first_seen, t.route_type, t.payload_type, t.decoded_json
			FROM observations o
			JOIN transmissions t ON t.id = o.transmission_id
			WHERE o.observer_idx = ? AND o.timestamp >= ?
			ORDER BY o.timestamp ASC`, obsIdx, effectiveSince.Unix())
		if err != nil {
			return nil, nil
		}
		defer rows.Close()
		return s.scanHistoricalObserverRows(rows, observerID, nullStrVal(obsName), nullStrVal(obsIATA))
	}

	rows, err = s.db.conn.Query(`
		SELECT o.id, o.transmission_id, o.direction, o.snr, o.rssi, o.score, o.path_json, o.timestamp,
			t.raw_hex, t.hash, t.first_seen, t.route_type, t.payload_type, t.decoded_json
		FROM observations o
		JOIN transmissions t ON t.id = o.transmission_id
		WHERE o.observer_id = ? AND o.timestamp >= ?
		ORDER BY o.timestamp ASC`, observerID, effectiveSince.Unix())
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	return s.scanHistoricalObserverRows(rows, observerID, "", "")
}

func (s *PacketStore) scanHistoricalObserverRows(rows *sql.Rows, obsID, obsName, obsIATA string) ([]*StoreObs, map[int]*StoreTx) {
	locFuzz := s.db.locationFuzzer()
	var obsOut []*StoreObs
	txByID := make(map[int]*StoreTx)
	var times obsTimes
	for rows.Next() {
		var oid, txID int
		var direction, pathJSON, rawHex, hash, firstSeen, decodedJSON sql.NullString
		var obsTimestamp interface{}
		var snr, rssi sql.NullFloat64
		var score, routeType, payloadType sql.NullInt64
		if err := rows.Scan(&oid, &txID, &direction, &snr, &rssi, &score, &pathJSON, &obsTimestamp,
			&rawHex, &hash, &firstSeen, &routeType, &payloadType, &decodedJSON); err != nil {
			continue
		}
		timestamp, unixNano := times.parse(obsTimestamp)
		obs := &StoreObs{
			ID:             oid,
			TransmissionID: txID,
			ObserverID:     internStr(obsID),
			ObserverName:   internStr(obsName),
			ObserverIATA:   internStr(obsIATA),
			Direction:      internStr(nullStrVal(direction)),
			SNR:            obsSNR(snr, rssi),
			RSSI:           obsRSSI(snr, rssi),
			Score:          nullIntPtr(score),
			PathJSON:       internPath(nullStrVal(pathJSON)),
			Timestamp:      timestamp,
		}
		obs.tsUnixNano.Store(unixNano)
		obsOut = append(obsOut, obs)
		if _, exists := txByID[txID]; !exists {
			tx := &StoreTx{
				ID:          txID,
				RawHex:      nullStrVal(rawHex),
				Hash:        nullStrVal(hash),
				FirstSeen:   nullStrVal(firstSeen),
				LatestSeen:  nullStrVal(firstSeen),
				RouteType:   nullIntPtr(routeType),
				PayloadType: nullIntPtr(payloadType),
				DecodedJSON: nullStrVal(decodedJSON),
			}
			redactStoreTx(locFuzz, tx)
			txByID[txID] = tx
		}
	}
	return obsOut, txByID
}
