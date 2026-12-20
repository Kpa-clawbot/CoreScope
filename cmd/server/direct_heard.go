// Package main: direct-RF attribution for the node-health "Heard By" card.
//
// An observer "heard" a node when it received that node's own transmission
// off the air. That is a narrower relation than "saw a packet this node was
// involved in", which is what the node-health card reported before this
// file existed, and it is the only one for which the SNR and RSSI printed
// next to an observer belong to the node the row names.
//
// The rule is packetpath.HeardKey, shared with the ingestor's client
// receptions: the last hop of a flood route, or the advertiser of a zero-hop
// ADVERT (flood, or direct via Mesh::sendZeroHop). It refuses four things,
// each because it can name the wrong node:
//
//   - a 1-byte last hop: a node CoreScope does not know can share that byte,
//     so even a prefix with one known candidate is not proof;
//   - TRACE: its path bytes carry per-hop SNR, not node hashes;
//   - a zero-hop ADVERT whose signature failed to verify: the pubkey in it
//     is not proven to belong to the transmitter;
//   - the observer itself: a repeater that observes reports its own
//     retransmissions (logTx, after Mesh::routeRecvPacket appended its
//     hash), and without a "tx" direction they look like receptions.
//
// Direct routes with a path never attribute: a forwarder calls
// removeSelfFromPath (Mesh.cpp:89,103) before retransmitting, so the path
// left behind is the remaining route. A hop prefix of 2 bytes or more that
// matches more than one node, or that a retired repeater shares, also
// attributes to nobody: under-attribute rather than credit the wrong node,
// as resolvePathForObs and uniqueHopPrefix do.
package main

import (
	"sort"
	"strings"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// directHeardAgg accumulates one observer's direct receptions of one node.
type directHeardAgg struct {
	ObserverName string
	Count        int
	SNRSum       float64
	SNRCount     int
	RSSISum      float64
	RSSICount    int
	// Hours holds hourly reception counts and SNR histograms, keyed by hours
	// since the Unix epoch. Recent holds the newest receptions (at most
	// heardRecentMax after the pass), oldest first.
	Hours  map[int32]*heardHour
	Recent []heardSample

	// lastKey/lastHour skip the map lookup for consecutive receptions in
	// the same hour, the common case in a time-ordered store.
	lastKey  int32
	lastHour *heardHour
	// recentHead is the next slot to overwrite once Recent is full.
	recentHead int
}

// directHeardIndex maps node pubkey (lowercase) to observer id to aggregate.
type directHeardIndex map[string]map[string]*directHeardAgg

// directHeardSnapshot is what one recompute publishes: who heard each node,
// and how many more observers only received traffic involving it.
type directHeardSnapshot struct {
	direct directHeardIndex
	// relayOnly maps node pubkey (lowercase) to the number of observers that
	// received traffic involving the node without hearing it directly.
	relayOnly map[string]int
}

// HealthObserverRow is one row of the node-health "Heard By" table.
//
// Field names and null semantics are unchanged from the map-based rows this
// replaced, so the frontend needs no migration: avgSnr and avgRssi are null
// when the observer contributed no sample, and can_relay is tri-state (null
// = no repeat field ever reported, see PR #1624).
type HealthObserverRow struct {
	ObserverID   string   `json:"observer_id"`
	ObserverName string   `json:"observer_name"`
	AvgSNR       *float64 `json:"avgSnr"`
	AvgRSSI      *float64 `json:"avgRssi"`
	PacketCount  int      `json:"packetCount"`
	CanRelay     *bool    `json:"can_relay"`
}

// lastPathHop returns the last quoted token of a path_json array, or "" when
// there is none. It scans backwards rather than unmarshalling: the compute
// pass runs over every observation in the store (2.9M on the reference
// deployment) and only ever needs the final element.
func lastPathHop(pathJSON string) string {
	end := -1
	for i := len(pathJSON) - 1; i >= 0; i-- {
		if pathJSON[i] != '"' {
			continue
		}
		if end < 0 {
			end = i
			continue
		}
		return pathJSON[i+1 : end]
	}
	return ""
}

// advertOriginPubkey returns the pubkey an ADVERT announces, or "" when the
// transmission is not an ADVERT or carries no decodable pubkey. Mirrors the
// field probing in trackAdvertPubkey.
func advertOriginPubkey(tx *StoreTx) string {
	if tx.PayloadType == nil || *tx.PayloadType != PayloadADVERT || tx.DecodedJSON == "" {
		return ""
	}
	d := tx.ParsedDecoded()
	if d == nil {
		return ""
	}
	if v, ok := d["pubKey"].(string); ok && v != "" {
		return strings.ToLower(v)
	}
	if v, ok := d["public_key"].(string); ok && v != "" {
		return strings.ToLower(v)
	}
	return ""
}

// directHeardNode returns the lowercase pubkey of the node whose
// transmission this observation received off the air, or "" when that cannot
// be established. See the package comment for the rule.
func directHeardNode(tx *StoreTx, obs *StoreObs, pm *prefixMap) string {
	if tx == nil || obs == nil || tx.RouteType == nil || tx.PayloadType == nil {
		return ""
	}
	hop := lastPathHop(obs.PathJSON)
	adv := ""
	if hop == "" {
		// advertOriginPubkey checks the type first, so signatureFailed (which
		// may parse DecodedJSON) only runs for ADVERTs.
		if pk := advertOriginPubkey(tx); pk != "" && !tx.signatureFailed() {
			adv = pk
		}
	}
	key, src, ok := packetpath.HeardKey(*tx.RouteType, byte(*tx.PayloadType), hop, adv)
	if !ok {
		return ""
	}
	if src == "advert" {
		return key
	}
	if pm == nil {
		return ""
	}
	// A retired repeater (moved to inactive_nodes) may still relay on this
	// prefix, so the one active candidate is not proven (uniqueHopPrefix).
	if _, shared := pm.retired[key]; shared {
		return ""
	}
	// key is already lower case: look it up directly instead of through
	// relayCandidates, which lower-cases again on every observation.
	candidates, found := pm.relay[key]
	if !found {
		candidates = pm.m[key]
	}
	if len(candidates) != 1 {
		return ""
	}
	return strings.ToLower(candidates[0].PublicKey)
}

// buildDirectHeardIndex folds every observation of every transmission into
// the node-to-observer aggregate. Pure over its arguments so it can be
// tested and benchmarked without a store.
func buildDirectHeardIndex(packets []*StoreTx, pm *prefixMap) directHeardIndex {
	idx := make(directHeardIndex, 256)
	for _, tx := range packets {
		for _, obs := range tx.Observations {
			if obs.ObserverID == "" || obs.isOwnTransmission() {
				continue
			}
			pk := directHeardNode(tx, obs, pm)
			// An observer is not heard by itself: a repeater that also
			// observes reports its own retransmissions, and an observer
			// without a direction field marks them as nothing (only "tx" is
			// skipped above).
			if pk == "" || strings.EqualFold(pk, obs.ObserverID) {
				continue
			}
			byObs := idx[pk]
			if byObs == nil {
				byObs = make(map[string]*directHeardAgg, 4)
				idx[pk] = byObs
			}
			agg := byObs[obs.ObserverID]
			if agg == nil {
				agg = &directHeardAgg{ObserverName: obs.ObserverName}
				byObs[obs.ObserverID] = agg
			}
			agg.Count++
			if obs.SNR != nil {
				agg.SNRSum += *obs.SNR
				agg.SNRCount++
			}
			if obs.RSSI != nil {
				agg.RSSISum += *obs.RSSI
				agg.RSSICount++
			}
			if t, ok := obs.ParsedTime(); ok {
				agg.addReception(t, obs.SNR, obs.RSSI)
			}
		}
	}
	for _, byObs := range idx {
		for _, agg := range byObs {
			agg.trimRecent()
		}
	}
	return idx
}

// addReception records one timed reception in the hourly histogram and the
// ring. Once the ring is full each reception overwrites the oldest;
// trimRecent restores arrival order after the pass.
func (a *directHeardAgg) addReception(t time.Time, snr, rssi *float64) {
	if a.Hours == nil {
		a.Hours = make(map[int32]*heardHour, 8)
	}
	key := int32(t.Unix() / 3600)
	h := a.lastHour
	if h == nil || a.lastKey != key {
		h = a.Hours[key]
		if h == nil {
			h = &heardHour{Bins: make([]snrBin, 0, 8)}
			a.Hours[key] = h
		}
		a.lastKey, a.lastHour = key, h
	}
	h.N++
	if snr != nil {
		h.addSNR(*snr)
	}
	smp := newHeardSample(t, snr, rssi)
	if len(a.Recent) < heardRecentMax {
		a.Recent = append(a.Recent, smp)
		return
	}
	a.Recent[a.recentHead] = smp
	a.recentHead = (a.recentHead + 1) % heardRecentMax
}

// trimRecent puts a wrapped ring back in arrival order, oldest first.
func (a *directHeardAgg) trimRecent() {
	if a.recentHead == 0 {
		return
	}
	r := make([]heardSample, 0, len(a.Recent))
	r = append(r, a.Recent[a.recentHead:]...)
	a.Recent = append(r, a.Recent[:a.recentHead]...)
	a.recentHead = 0
}

// computeDirectHeard rebuilds the whole index from the current store. Run by
// a background recomputer rather than per request: the reference deployment
// holds 232,928 transmissions and 2,887,861 observations, and one node's
// byNode slice alone can hold 1.45M observations.
//
// Rebuilding wholesale also means eviction needs no bookkeeping — a pass
// simply does not see transmissions that are gone.
func (s *PacketStore) computeDirectHeard() directHeardSnapshot {
	// One prefix map for both passes, loaded before s.mu: its rare inline
	// rebuild must not run under the read lock.
	_, pm := s.getCachedNodesAndPM()
	// Two passes with the lock released in between, so a writer waits for one
	// at most. Receivers first: a listener heard in between is then already
	// in direct and left out of relayOnly. A listener whose only direct
	// reception is evicted in between counts as relay-only until the next pass.
	receivers := func() *trafficReceivers {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return collectTrafficReceivers(s.packets, pm)
	}()
	direct := func() directHeardIndex {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return buildDirectHeardIndex(s.packets, pm)
	}()
	return directHeardSnapshot{direct: direct, relayOnly: receivers.relayOnlyCounts(direct)}
}

// publishDirectHeard installs a snapshot for readers. Called by the
// recomputer after each pass.
func (s *PacketStore) publishDirectHeard(snap directHeardSnapshot) {
	s.directHeardSnap.Store(snap)
}

// loadDirectHeard returns the latest snapshot, or an empty one before the
// first compute has published one: the card degrades to "nobody hears this
// node" until the first pass lands, never to a wrong attribution.
//
// It counts as a read of the direct-heard recomputer, so with pauseWhenIdle
// on the card keeps it refreshing (the snapshot is read here, not through
// the recomputer's Load).
func (s *PacketStore) loadDirectHeard() directHeardSnapshot {
	s.analyticsRecomputerMu.RLock()
	rc := s.recompDirectHeard
	s.analyticsRecomputerMu.RUnlock()
	if rc != nil {
		rc.markRead()
	}
	snap, _ := s.directHeardSnap.Load().(directHeardSnapshot)
	return snap
}

// canRelaySets fetches the two inputs behind the can_relay tri-state badge
// (#1290, PR #1624): the observers that reported repeat:off, and the
// observers we have any repeat field for at all. Both are lowercase to match
// pm.nonRelay and GetNonRelayObserverPubkeys; two case conventions on the
// same upstream string would be a latent regression. A read failure degrades
// to "no badge" rather than a wrong badge.
func (s *PacketStore) canRelaySets() (nonRelay, seen map[string]struct{}) {
	nonRelay = map[string]struct{}{}
	seen = map[string]struct{}{}
	if s.db == nil || s.db.conn == nil {
		return nonRelay, seen
	}
	if pks, err := s.db.GetNonRelayObserverPubkeys(); err == nil {
		for _, pk := range pks {
			nonRelay[strings.ToLower(pk)] = struct{}{}
		}
	}
	if pks, err := s.db.GetCanRelaySeenObserverPubkeys(); err == nil {
		for _, pk := range pks {
			seen[strings.ToLower(pk)] = struct{}{}
		}
	}
	return nonRelay, seen
}

// payloadNodeFields are the decoded fields that name a node in full: the
// sender or the destination of the payload.
var payloadNodeFields = []string{"pubKey", "destPubKey", "srcPubKey"}

// trafficReceivers holds, per node pubkey (lowercase), the observers that
// received traffic involving the node: one bit per position in observers.
type trafficReceivers struct {
	observers []string
	byNode    map[string][]uint64
}

// collectTrafficReceivers finds the receivers of each node's traffic.
//
// A node is involved as sender or destination of the payload, and then every
// observer that received a copy counts, or as a relay, and then only the
// observers whose own copy names it as a certain hop: another branch of the
// flood did not pass it. An observer's own transmission is no reception.
//
// Background work: one node's share alone can be 1.45M observations, too many
// to walk per request.
func collectTrafficReceivers(packets []*StoreTx, pm *prefixMap) *trafficReceivers {
	r := &trafficReceivers{byNode: map[string][]uint64{}}
	numbers := map[string]int{}
	relays := newRelayLoader(pm)
	var named []string
	for _, tx := range packets {
		named = named[:0]
		if strings.Contains(tx.DecodedJSON, "ubKey") {
			decoded := tx.ParsedDecoded()
			for _, field := range payloadNodeFields {
				if pk, _ := decoded[field].(string); pk != "" {
					named = append(named, strings.ToLower(pk))
				}
			}
		}
		hops := pm != nil && tx.hopsTransmitted() && !tx.noEvidence()
		if len(named) == 0 && !hops {
			continue
		}
		for _, obs := range tx.Observations {
			if obs.ObserverID == "" || obs.isOwnTransmission() {
				continue
			}
			n, ok := numbers[obs.ObserverID]
			if !ok {
				n = len(r.observers)
				numbers[obs.ObserverID] = n
				r.observers = append(r.observers, obs.ObserverID)
			}
			for _, pk := range named {
				r.mark(pk, n)
			}
			for pos := 0; hops; {
				hop, next, ok := nextPathHop(obs.PathJSON, pos)
				// All hops of a path have the same size.
				if !ok || !packetpath.MeetsPathTrust(len(hop)/2, pm.trust) {
					break
				}
				pos = next
				if pk, certain := relays.node(hop); certain {
					r.mark(pk, n)
				}
			}
		}
	}
	return r
}

// relayOnlyCounts counts each node's receivers that did not hear it directly
// and are not the node itself.
func (r *trafficReceivers) relayOnlyCounts(direct directHeardIndex) map[string]int {
	counts := make(map[string]int, len(r.byNode))
	for pk, set := range r.byNode {
		for n, id := range r.observers {
			if n/64 >= len(set) || set[n/64]&(1<<(n%64)) == 0 || strings.EqualFold(id, pk) {
				continue
			}
			if _, isDirect := direct[pk][id]; !isDirect {
				counts[pk]++
			}
		}
	}
	return counts
}

// mark records observer number n as a receiver of pk's traffic.
func (r *trafficReceivers) mark(pk string, n int) {
	set := r.byNode[pk]
	if n/64 >= len(set) {
		set = append(set, make([]uint64, n/64+1-len(set))...)
		r.byNode[pk] = set
	}
	set[n/64] |= 1 << (n % 64)
}

// buildDirectObserverRows renders one node's aggregate as sorted API rows.
// nonRelay and seen carry the can_relay tri-state; both may be nil.
func buildDirectObserverRows(byObs map[string]*directHeardAgg, nonRelay, seen map[string]struct{}) []HealthObserverRow {
	rows := make([]HealthObserverRow, 0, len(byObs))
	for id, agg := range byObs {
		row := HealthObserverRow{
			ObserverID:   id,
			ObserverName: agg.ObserverName,
			PacketCount:  agg.Count,
		}
		if agg.SNRCount > 0 {
			v := agg.SNRSum / float64(agg.SNRCount)
			row.AvgSNR = &v
		}
		if agg.RSSICount > 0 {
			v := agg.RSSISum / float64(agg.RSSICount)
			row.AvgRSSI = &v
		}
		idLower := strings.ToLower(id)
		if _, ok := seen[idLower]; ok {
			_, isListener := nonRelay[idLower]
			canRelay := !isListener
			row.CanRelay = &canRelay
		}
		rows = append(rows, row)
	}
	// Packet count descending, observer id ascending as a deterministic
	// tiebreak so repeated requests return a stable order.
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].PacketCount != rows[j].PacketCount {
			return rows[i].PacketCount > rows[j].PacketCount
		}
		return rows[i].ObserverID < rows[j].ObserverID
	})
	return rows
}

// directAvgSNR is a node's SNR over its direct receptions: the mean of every
// sample across all observers that heard it on air. Nil when no observer
// reported an SNR for a direct reception. Relayed copies never count, the
// SNR on those belongs to whichever node transmitted the copy last.
func directAvgSNR(byObs map[string]*directHeardAgg) *float64 {
	var sum float64
	var n int
	for _, agg := range byObs {
		sum += agg.SNRSum
		n += agg.SNRCount
	}
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}
