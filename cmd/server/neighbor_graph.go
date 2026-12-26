package main

import (
	"encoding/json"
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// ─── Constants ─────────────────────────────────────────────────────────────────

const (
	// After this many observations, count contributes max weight to the score.
	affinitySaturationCount = 100
	// Time-decay half-life: 7 days.
	affinityHalfLifeHours = 168.0
	// Cache TTL for store.graph (path_inspect.go). Server.neighborGraph is
	// rebuilt by the recompute tick instead and does not use it (#2221).
	neighborGraphTTL = 5 * time.Minute
	// Auto-resolve confidence: best must be >= this factor × second-best.
	affinityConfidenceRatio = 3.0
	// Minimum observation count to auto-resolve.
	affinityMinObservations = 3
	// Source-diversity saturation: edges contributed by this many distinct
	// observers (or more) earn full confidence weight (multiplier 1.0).
	// Fewer observers earn a proportional fraction. Issue #1229 (Option C).
	affinityObserverSaturation = 3.0
)

// affinityLambda = ln(2) / half-life-hours, precomputed.
var affinityLambda = math.Ln2 / affinityHalfLifeHours

// ─── Data model ────────────────────────────────────────────────────────────────

// edgeKey is the canonical key for an undirected edge (A < B lexicographically).
// For ambiguous edges where NodeB is unknown, B is the raw prefix prefixed with "prefix:".
type edgeKey struct {
	A, B string
}

func makeEdgeKey(a, b string) edgeKey {
	if a > b {
		a, b = b, a
	}
	return edgeKey{A: a, B: b}
}

// NeighborEdge represents a weighted, undirected first-hop neighbor relationship.
type NeighborEdge struct {
	NodeA      string          // full pubkey
	NodeB      string          // full pubkey, or "" if unresolved/ambiguous
	Prefix     string          // raw hop prefix that established this edge
	Count      int             // total observations
	FirstSeen  time.Time       //
	LastSeen   time.Time       //
	SNRSum     float64         // running sum for average
	SNRCount   int             // how many SNR samples
	Observers  map[string]bool // observer pubkeys that witnessed
	Ambiguous  bool            // multiple candidates or zero candidates
	Candidates []string        // candidate pubkeys when ambiguous
	// CountsByMode tallies sightings broken down by hash-prefix mode in bytes
	// (1, 2, or 3). Firmware path-byte encoding (Packet.cpp:13-18) sets
	// hash_size = (pathByte>>6)+1 with values 1/2/3 valid and 4 reserved.
	// 1-byte prefixes collide ~8-way across a typical mesh; 3-byte are
	// effectively unambiguous. Bucket 0 is the legacy/unknown bucket used
	// for edges loaded from the persisted neighbor_edges snapshot (which
	// stores only the flat Count). Sum of values == Count by construction.
	// Issue #1638 — lets the frontend weight confidence by ambiguity rather
	// than treating every observation as equal evidence.
	CountsByMode map[int]int
}

// Score computes the affinity score at query time with time decay.
func (e *NeighborEdge) Score(now time.Time) float64 {
	countFactor := math.Min(1.0, float64(e.Count)/float64(affinitySaturationCount))
	hoursSince := now.Sub(e.LastSeen).Hours()
	if hoursSince < 0 {
		hoursSince = 0
	}
	decay := math.Exp(-affinityLambda * hoursSince)
	return countFactor * decay
}

// Confidence returns a source-diversity multiplier in (0, 1] derived from the
// number of distinct observers that have contributed to this edge. Issue #1229
// (Option C): edges corroborated by multiple independent observers should
// outrank edges seen by a single observer at the same raw score.
//
// Formula: min(1.0, max(1, |Observers|) / affinityObserverSaturation).
// With saturation=3, a single observer yields 1/3, two observers 2/3, and
// three-or-more observers saturate at 1.0 — full historical weight. Edges
// with an empty observer set (legacy persisted rows lacking the column;
// see neighbor_persist.go backward-compat) default to a count of 1 so they
// behave like single-observer edges rather than disappearing — defensive.
func (e *NeighborEdge) Confidence() float64 {
	n := float64(len(e.Observers))
	if n < 1 {
		n = 1
	}
	c := n / affinityObserverSaturation
	if c > 1.0 {
		c = 1.0
	}
	return c
}

// AvgSNR returns the average SNR, or 0 if no samples.
func (e *NeighborEdge) AvgSNR() float64 {
	if e.SNRCount == 0 {
		return 0
	}
	return e.SNRSum / float64(e.SNRCount)
}

// incCountsByMode bumps the per-hash-mode tally on the edge based on the
// observed prefix length (hex chars / 2 = bytes). Per firmware
// firmware/src/Packet.cpp:13-18 (hash_size = (pathByte>>6)+1), valid wire
// modes are 1, 2 or 3 bytes; hash_size==4 is reserved. Anything outside
// 1/2/3 falls into the legacy/unknown bucket (0) so we don't lose the
// observation entirely. Issue #1638.
func incCountsByMode(e *NeighborEdge, prefix string) {
	if e.CountsByMode == nil {
		e.CountsByMode = make(map[int]int)
	}
	bytes := len(prefix) / 2
	switch bytes {
	case 1, 2, 3:
		// known firmware hash mode
	default:
		bytes = 0
	}
	e.CountsByMode[bytes]++
}

// ─── NeighborGraph ─────────────────────────────────────────────────────────────

// NeighborGraph is a cached, in-memory first-hop neighbor affinity graph.
type NeighborGraph struct {
	mu      sync.RWMutex
	edges   map[edgeKey]*NeighborEdge
	byNode  map[string][]*NeighborEdge // pubkey → edges involving this node
	builtAt time.Time

	// RejectedEdgesGeoFar counts edges dropped at build time because both
	// endpoints had GPS and their haversine distance exceeded the
	// configurable threshold (NeighborGraphConfig.MaxEdgeKm, default 500).
	// Accessed via sync/atomic. See issue #1228.
	RejectedEdgesGeoFar uint64

	// UnprovenFarEdges counts edges left out by dropUnprovenFarEdges.
	UnprovenFarEdges int

	// maxEdgeKm is the geo-sanity threshold copied from config at build
	// time. 0 means "no limit" / filter disabled.
	maxEdgeKm float64

	// nodeGeo maps lowercased pubkey → (lat, lon, hasGPS) for geo-sanity
	// checks during upsertEdge. Populated by the builder; empty for graphs
	// constructed via NewNeighborGraph directly (geo filter inert).
	nodeGeo map[string]nodeGeoInfo

	// geoFar holds the pairs upsertEdge rejected (guarded by mu), so a pair
	// reported by thousands of observations is measured and logged once.
	geoFar map[edgeKey]struct{}
}

// nodeGeoInfo is the minimal geo slice cached on the graph for upsertEdge.
type nodeGeoInfo struct {
	Lat, Lon float64
	HasGPS   bool
}

// NewNeighborGraph creates an empty graph.
func NewNeighborGraph() *NeighborGraph {
	return &NeighborGraph{
		edges:  make(map[edgeKey]*NeighborEdge),
		byNode: make(map[string][]*NeighborEdge),
	}
}

// Neighbors returns all edges for a given node pubkey.
func (g *NeighborGraph) Neighbors(pubkey string) []*NeighborEdge {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.byNode[strings.ToLower(pubkey)]
}

// AllEdges returns all edges in the graph.
func (g *NeighborGraph) AllEdges() []*NeighborEdge {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]*NeighborEdge, 0, len(g.edges))
	for _, e := range g.edges {
		out = append(out, e)
	}
	return out
}

// MarkAmbiguous flips the Ambiguous flag on the edge between pubkeyA and
// pubkeyB (key direction-agnostic) to the supplied value. Returns true if
// the edge existed and was updated.
//
// This helper exists so tests don't have to mutate *NeighborEdge fields
// returned from AllEdges()/Neighbors() — those mutations work today only
// because the map stores pointers, which is a hidden coupling. Routing
// the flip through a method makes the intent explicit and lets the graph
// take its own write-lock.
func (g *NeighborGraph) MarkAmbiguous(pubkeyA, pubkeyB string, ambiguous bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := makeEdgeKey(strings.ToLower(pubkeyA), strings.ToLower(pubkeyB))
	e, ok := g.edges[key]
	if !ok {
		return false
	}
	e.Ambiguous = ambiguous
	return true
}

// IsStale returns true if the graph cache has expired.
func (g *NeighborGraph) IsStale() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.builtAt.IsZero() || time.Since(g.builtAt) > neighborGraphTTL
}

// ─── Builder ───────────────────────────────────────────────────────────────────

// BuildFromStore constructs the neighbor graph from all packets in the store.
// The store's read-lock must NOT be held by the caller.
func BuildFromStore(store *PacketStore) *NeighborGraph {
	return BuildFromStoreWithOptions(store, BuildOptions{MaxEdgeKm: DefaultMaxEdgeKm})
}

// BuildOptions controls optional behavior of BuildFromStoreWithOptions.
type BuildOptions struct {
	MaxEdgeKm float64 // geo-sanity threshold; 0 disables the filter
	// PathTrust is the trust threshold config for path-hash observations
	// (issue #1784). When nil, the default threshold (2 bytes) is used:
	// 1-byte observations build no neighbour edge. Set
	// MinHashBytesForMapping: 1 to count every prefix length, or 3 for the
	// strictest mode.
	PathTrust *packetpath.TrustConfig
}

// DefaultMaxEdgeKm is the conservative built-in cap for the
// geo-implausibility filter (issue #1228). 500 km is comfortably above any
// plausible terrestrial LoRa hop (including satellite-relayed cases).
const DefaultMaxEdgeKm = 500.0

// cachedToLower returns strings.ToLower(s), caching results to avoid
// repeated allocations for the same pubkey string.
func cachedToLower(cache map[string]string, s string) string {
	if v, ok := cache[s]; ok {
		return v
	}
	v := strings.ToLower(s)
	cache[s] = v
	return v
}

// firstLastHop returns the first and last hop of a path_json array and the
// number of hops, without building the array.
func firstLastHop(pathJSON string) (first, last string, n int) {
	for pos := 0; ; n++ {
		hop, next, ok := nextPathHop(pathJSON, pos)
		if !ok {
			return first, last, n
		}
		if n == 0 {
			first = hop
		}
		last, pos = hop, next
	}
}

// BuildFromStoreWithOptions constructs the neighbor graph with explicit options.
func BuildFromStoreWithOptions(store *PacketStore, opts BuildOptions) *NeighborGraph {
	g := NewNeighborGraph()
	g.maxEdgeKm = opts.MaxEdgeKm

	// Snapshot what we need under lock: the packet list and each tx's
	// Observations slice header. Ingest appends to tx.Observations under
	// store.mu (#2237); appending never changes the elements a copied
	// header covers.
	type graphTx struct {
		tx           *StoreTx
		observations []*StoreObs
	}
	var packets []graphTx
	func() {
		store.mu.RLock()
		defer store.mu.RUnlock()
		packets = make([]graphTx, len(store.packets))
		for i, tx := range store.packets {
			packets[i] = graphTx{tx: tx, observations: tx.Observations}
		}
	}()

	// Build prefix map for candidate resolution.
	// Use cached nodes+PM (avoids DB call if cache is fresh).
	allNodes, pm := store.getCachedNodesAndPM()
	trust := opts.PathTrust
	if trust == nil && pm != nil {
		trust = pm.trust
	}

	// Index node geo for upsertEdge geo-sanity checks (issue #1228).
	geo := make(map[string]nodeGeoInfo, len(allNodes))
	for _, n := range allNodes {
		geo[strings.ToLower(n.PublicKey)] = nodeGeoInfo{Lat: n.Lat, Lon: n.Lon, HasGPS: n.HasGPS}
	}
	g.mu.Lock()
	g.nodeGeo = geo
	g.mu.Unlock()

	// Local cache for strings.ToLower — pubkeys are immutable and repeat
	// across hundreds of thousands of observations.
	lowerCache := make(map[string]string, 256)

	for _, p := range packets {
		tx := p.tx
		// Only a path that lists transmitted hops names a neighbour
		// (packetpath.PathHopsTransmitted: flood, not TRACE), and an empty
		// path only when it proves the originator was heard
		// (packetpath.EmptyPathHeardOriginator). A missing route or payload
		// type proves nothing.
		if tx.RouteType == nil || tx.PayloadType == nil {
			continue
		}
		rt, pt := *tx.RouteType, byte(*tx.PayloadType)
		hopsTransmitted := packetpath.PathHopsTransmitted(rt, pt)
		emptyHeardOrigin := packetpath.EmptyPathHeardOriginator(rt, pt)
		if !hopsTransmitted && !emptyHeardOrigin {
			continue
		}
		// Only ADVERT and ANON_REQ carry a full originator key (#1777).
		// Other packets can contribute the observer's last hop without
		// decoding their payload.
		fromLower := ""
		if *tx.PayloadType == PayloadADVERT || *tx.PayloadType == PayloadANON_REQ {
			fromLower = cachedToLower(lowerCache, extractFromNode(tx))
		}

		for _, obs := range p.observations {
			if obs.isOwnTransmission() {
				continue
			}
			first, last, hops := firstLastHop(obs.PathJSON)
			seenAt, _ := obs.ParsedTime()
			observerPK := cachedToLower(lowerCache, obs.ObserverID)

			if hops == 0 {
				// Zero-hop
				if emptyHeardOrigin && fromLower != "" {
					if fromLower != observerPK { // self-edge guard
						g.upsertEdge(fromLower, observerPK, "", observerPK, obs.SNR, seenAt)
					}
				}
				continue
			}
			if !hopsTransmitted {
				continue
			}
			// The observer is not the last hop it heard.
			notFirst := ""
			if hops == 1 {
				notFirst = observerPK
			}

			// Edge 1: originator ↔ path[0] — ADVERT and ANON_REQ only (#1777).
			// No SNR: the observer measured its reception of path[last], not
			// the originator's link to path[0].
			if fromLower != "" {
				firstHop := cachedToLower(lowerCache, first)
				if fromLower != firstHop { // self-edge guard (shouldn't happen but spec says check)
					if packetpath.MeetsPathTrust(len(first)/2, trust) {
						g.upsertEdgeWithCandidates(fromLower, firstHop, notFirst, pm, observerPK, nil, seenAt, lowerCache)
					}
				}
			}

			// Edge 2: observer ↔ path[last] — ALL packet types
			lastHop := cachedToLower(lowerCache, last)
			if observerPK != lastHop { // self-edge guard
				if packetpath.MeetsPathTrust(len(last)/2, trust) {
					g.upsertEdgeWithCandidates(observerPK, lastHop, "", pm, observerPK, obs.SNR, seenAt, lowerCache)
				}
			}
		}
	}

	g.dropUnprovenFarEdges()

	g.mu.Lock()
	g.builtAt = time.Now()
	g.mu.Unlock()

	return g
}

// extractFromNode pulls the originator pubkey from a StoreTx's DecodedJSON.
// ADVERTs use "pubKey"; other packets may use "from_node" or "from".
// Uses the cached ParsedDecoded() accessor to avoid repeated json.Unmarshal.
func extractFromNode(tx *StoreTx) string {
	decoded := tx.ParsedDecoded()
	if decoded == nil {
		return ""
	}
	// ANON_REQ carries the originator's full Ed25519 pubkey as
	// "ephemeralPubKey" (#1777) — the same trust level as ADVERT's "pubKey",
	// unlike the 1-byte truncated src/dst hashes on REQ/RESP/PATH/TXT.
	// Gated on the actual payload type (rather than just checking whether
	// the JSON key happens to be present) so this stays correct even if a
	// future decoder change reuses the "ephemeralPubKey" name for a
	// different, non-originator field on some other payload type — the
	// field name alone would no longer be a safe signal, but the payload
	// type check still is.
	if tx.PayloadType != nil && *tx.PayloadType == PayloadANON_REQ {
		if v, ok := decoded["ephemeralPubKey"]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	for _, field := range []string{"pubKey", "from_node", "from"} {
		if v, ok := decoded[field]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// jsonUnmarshalFast is a thin wrapper; could be optimized later.
func jsonUnmarshalFast(data string, v interface{}) error {
	return json.Unmarshal([]byte(data), v)
}

// upsertEdge adds/updates an edge between two fully-known pubkeys.
func (g *NeighborGraph) upsertEdge(pubkeyA, pubkeyB, prefix, observer string, snr *float64, ts time.Time) {
	key := makeEdgeKey(pubkeyA, pubkeyB)

	g.mu.Lock()
	defer g.mu.Unlock()

	e, exists := g.edges[key]
	if !exists {
		// Geo-sanity guard (issue #1228): if both endpoints have known GPS and
		// the haversine distance exceeds the configured threshold, drop the
		// edge. When either lacks GPS we have no signal and accept.
		_, far := g.geoFar[key]
		if !far && g.shouldRejectGeoFar(pubkeyA, pubkeyB) {
			if g.geoFar == nil {
				g.geoFar = make(map[edgeKey]struct{})
			}
			g.geoFar[key] = struct{}{}
			far = true
		}
		if far {
			atomic.AddUint64(&g.RejectedEdgesGeoFar, 1)
			return
		}
		e = &NeighborEdge{
			NodeA:        key.A,
			NodeB:        key.B,
			Prefix:       prefix,
			Observers:    make(map[string]bool),
			FirstSeen:    ts,
			LastSeen:     ts,
			CountsByMode: make(map[int]int),
		}
		g.edges[key] = e
		g.byNode[key.A] = append(g.byNode[key.A], e)
		g.byNode[key.B] = append(g.byNode[key.B], e)
	}

	e.Count++
	incCountsByMode(e, prefix)
	if ts.After(e.LastSeen) {
		e.LastSeen = ts
	}
	if ts.Before(e.FirstSeen) {
		e.FirstSeen = ts
	}
	if snr != nil {
		e.SNRSum += *snr
		e.SNRCount++
	}
	if observer != "" {
		e.Observers[observer] = true
	}
}

// upsertEdgeWithCandidates records that knownPK and the node prefix names are
// neighbours. The node is known only when no other relay, a recently retired
// one included, has the prefix (the rule of certainHopNode). knownPK itself is
// no candidate, because a packet does not revisit a node, and neither is notPK
// ("" for none). Otherwise the edge is ambiguous and keeps its candidates:
// nothing picks one of them. The ingestor applies the same rule
// (neighbourHop), so neighbor_edges names the same neighbours.
func (g *NeighborGraph) upsertEdgeWithCandidates(knownPK, prefix, notPK string, pm *prefixMap, observer string, snr *float64, ts time.Time, lc map[string]string) {
	candidates := pm.relayCandidates(prefix)
	_, retired := pm.retired[prefix]
	others, last := 0, ""
	for _, c := range candidates {
		if pk := cachedToLower(lc, c.PublicKey); pk != knownPK && pk != notPK {
			others++
			last = pk
		}
	}

	if others == 0 && len(candidates) > 0 && !retired {
		return // only nodes it cannot be have this prefix
	}
	if others == 1 && !retired {
		g.upsertEdge(knownPK, last, prefix, observer, snr, ts)
		return
	}
	filtered := make([]string, 0, others)
	for _, c := range candidates {
		if pk := cachedToLower(lc, c.PublicKey); pk != knownPK && pk != notPK {
			filtered = append(filtered, pk)
		}
	}

	// Ambiguous or orphan: use prefix-based key
	pseudoB := "prefix:" + prefix
	key := makeEdgeKey(knownPK, pseudoB)

	g.mu.Lock()
	defer g.mu.Unlock()

	e, exists := g.edges[key]
	if !exists {
		e = &NeighborEdge{
			NodeA:        key.A,
			NodeB:        "",
			Prefix:       prefix,
			Observers:    make(map[string]bool),
			Ambiguous:    true,
			Candidates:   filtered,
			FirstSeen:    ts,
			LastSeen:     ts,
			CountsByMode: make(map[int]int),
		}
		g.edges[key] = e
		g.byNode[knownPK] = append(g.byNode[knownPK], e)
	}

	e.Count++
	incCountsByMode(e, prefix)
	if ts.After(e.LastSeen) {
		e.LastSeen = ts
	}
	if ts.Before(e.FirstSeen) {
		e.FirstSeen = ts
	}
	if snr != nil {
		e.SNRSum += *snr
		e.SNRCount++
	}
	if observer != "" {
		e.Observers[observer] = true
	}
}

// removeFromByNode removes an edge from the byNode index for the given key.
func (g *NeighborGraph) removeFromByNode(nodeKey string, edge *NeighborEdge) {
	edges := g.byNode[nodeKey]
	for i, e := range edges {
		if e == edge {
			g.byNode[nodeKey] = append(edges[:i], edges[i+1:]...)
			return
		}
	}
}

// jaccardSimilarity computes |A ∩ B| / |A ∪ B|.
func jaccardSimilarity(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	intersection := 0
	for k := range a {
		if b[k] {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

// parseTimestamp parses a timestamp string into time.Time.
func parseTimestamp(s string) time.Time {
	// Try common formats.
	for _, fmt := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05.000Z",
	} {
		if t, err := time.Parse(fmt, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// PruneOlderThan removes all edges with LastSeen before cutoff.
// Returns the number of edges removed.
func (g *NeighborGraph) PruneOlderThan(cutoff time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	pruned := 0
	for key, edge := range g.edges {
		if edge.LastSeen.Before(cutoff) {
			// Remove from byNode index
			g.removeFromByNode(edge.NodeA, edge)
			if edge.NodeB != "" {
				g.removeFromByNode(edge.NodeB, edge)
			}
			delete(g.edges, key)
			pruned++
		}
	}
	return pruned
}

// dropUnprovenFarEdges removes the edges longer than packetpath.FarLinkKm that
// no observation proves. The empty prefix of a zero-hop reception names both
// ends in full and is proof. It counts in bucket 0, where no path hash does:
// the firmware sends 1 to 3 bytes.
func (g *NeighborGraph) dropUnprovenFarEdges() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, e := range g.edges {
		if e.Ambiguous || e.CountsByMode[0] > 0 || e.CountsByMode[packetpath.FarLinkHashBytes] > 0 {
			continue
		}
		a, b := g.nodeGeo[e.NodeA], g.nodeGeo[e.NodeB]
		if !a.HasGPS || !b.HasGPS || haversineKm(a.Lat, a.Lon, b.Lat, b.Lon) <= packetpath.FarLinkKm {
			continue
		}
		g.removeFromByNode(e.NodeA, e)
		g.removeFromByNode(e.NodeB, e)
		delete(g.edges, key)
		g.UnprovenFarEdges++
	}
}

// shouldRejectGeoFar reports whether the edge (a, b) is geographically
// implausible under the configured threshold. Both endpoints must have known
// GPS to trigger a rejection; if either lacks GPS the edge is accepted
// (issue #1228 — "no signal to reject").
//
// All log output is PII-truncated to the first 8 hex chars of each pubkey.
func (g *NeighborGraph) shouldRejectGeoFar(a, b string) bool {
	if g == nil || g.maxEdgeKm <= 0 || g.nodeGeo == nil {
		return false
	}
	if strings.HasPrefix(a, "prefix:") || strings.HasPrefix(b, "prefix:") {
		return false
	}
	ga, oka := g.nodeGeo[a]
	gb, okb := g.nodeGeo[b]
	if !oka || !okb || !ga.HasGPS || !gb.HasGPS {
		return false
	}
	d := haversineKm(ga.Lat, ga.Lon, gb.Lat, gb.Lon)
	if d <= g.maxEdgeKm {
		return false
	}
	// PII-truncated INFO log (8-char prefix max).
	log.Printf("[neighbor-graph] reject geo-far edge %s↔%s distance=%.0fkm threshold=%.0fkm",
		piiTruncPubkey(a), piiTruncPubkey(b), d, g.maxEdgeKm)
	return true
}

// piiTruncPubkey returns at most the first 8 hex chars of a pubkey for log
// output. The repo is public and observer/node pubkeys are PII-adjacent.
func piiTruncPubkey(pk string) string {
	if len(pk) <= 8 {
		return pk
	}
	return pk[:8]
}
