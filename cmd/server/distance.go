package main

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	distTopN     = 20
	distHistBins = 25

	// maxLinkKm is the longest link counted: beyond it one of the two
	// positions is wrong.
	maxLinkKm = 300.0

	// A link longer than farLinkKm needs better evidence than a unique prefix:
	// a relay that never advertised here can share a 1- or 2-byte prefix with a
	// known one far away. It counts when a packet with provenHopHexLen prefixes
	// took it. A path over a far link without that evidence is left out as a
	// whole: one of its nodes is probably another one. That holds for the first
	// hop of an advert too, whose signature proves the sender only.
	farLinkKm       = 100.0
	provenHopHexLen = 6

	// distanceBatch is the number of packets read under one hold of s.mu.
	distanceBatch = 2000
)

type cachedDistance struct {
	data      *DistanceAnalyticsResponse
	expiresAt time.Time
}

// distLink is one pair of nodes that passed packets to each other.
type distLink struct {
	from, to uint16 // as in the packet counted last
	km       float64
	kind     string // "R↔R", "C↔R" or "C↔C"
	proven   bool   // see farLinkKm
	count    int
	tx       *StoreTx // counted last
}

// distRoute is one of the longest paths.
type distRoute struct {
	km    float64
	nodes []uint16
	tx    *StoreTx
}

type distHour struct {
	km    float64
	count int
}

// distanceTally counts the links of the paths it is given.
type distanceTally struct {
	nodes     *routeNodes
	nodeByPK  map[string]*nodeInfo
	links     map[uint32]*distLink
	hours     map[string]*distHour
	routes    []distRoute // the distTopN longest, longest first
	paths     int
	uncertain int
	buf       []uint16
}

func newDistanceTally(nodes []nodeInfo, pm *prefixMap) *distanceTally {
	d := &distanceTally{
		nodes:    newRouteNodes(pm),
		nodeByPK: make(map[string]*nodeInfo, len(nodes)),
		links:    map[uint32]*distLink{},
		hours:    map[string]*distHour{},
	}
	for i := range nodes {
		d.nodeByPK[strings.ToLower(nodes[i].PublicKey)] = &nodes[i]
	}
	return d
}

// link returns the entry for two nodes that both have a position, nil
// otherwise.
func (d *distanceTally) link(from, to uint16) *distLink {
	a, b := d.nodes.nodes[from], d.nodes.nodes[to]
	if !a.HasGPS || !b.HasGPS {
		return nil
	}
	key := uint32(from)<<16 | uint32(to)
	if from > to {
		key = uint32(to)<<16 | uint32(from)
	}
	l := d.links[key]
	if l == nil {
		l = &distLink{km: haversineKm(a.Lat, a.Lon, b.Lat, b.Lon), kind: "C↔R"}
		if ra, rb := canAppearInPath(a.Role), canAppearInPath(b.Role); ra && rb {
			l.kind = "R↔R"
		} else if !ra && !rb {
			l.kind = "C↔C"
		}
		d.links[key] = l
	}
	return l
}

// add counts the links of one path. Only neighbours in the path are a link: a
// node without a position leaves a gap, it is not bridged. The sender is the
// first node when the packet is an advert and the sender has a position. add
// reports false, and counts nothing, when the path depends on a far link that
// is not proven so far; final says that no more evidence will follow.
func (d *distanceTally) add(tx *StoreTx, hops []string, final bool) bool {
	if len(hops) == 0 {
		return true
	}
	from := advertOriginator(tx)
	var sender *nodeInfo
	if from != "" {
		if sender = d.nodeByPK[strings.ToLower(from)]; sender != nil && !sender.HasGPS {
			sender = nil
		}
	}
	if len(hops) == 1 && sender == nil {
		return true // no link in it
	}
	chain, ok := d.nodes.route(d.buf[:0], hops, from)
	if d.buf = chain; !ok {
		d.uncertain++
		return true
	}
	if sender != nil {
		n := d.nodes.add(sender)
		if n == 0 {
			return true
		}
		chain = slices.Insert(chain, 0, n)
	}

	proven := len(hops[0]) >= provenHopHexLen // one hash size per packet
	doubtful := false
	for i := 0; i+1 < len(chain); i++ {
		l := d.link(chain[i], chain[i+1])
		if l == nil {
			continue
		}
		l.proven = l.proven || proven
		doubtful = doubtful || (l.km > farLinkKm && !l.proven)
	}
	if doubtful {
		if final {
			d.uncertain++
		}
		return final
	}

	total, counted := 0.0, 0
	for i := 0; i+1 < len(chain); i++ {
		l := d.link(chain[i], chain[i+1])
		if l == nil || l.km > maxLinkKm {
			continue
		}
		l.from, l.to, l.tx = chain[i], chain[i+1], tx
		l.count++
		counted++
		total += l.km
	}
	if counted == 0 {
		return true
	}
	d.paths++
	if len(tx.FirstSeen) >= 13 {
		h := d.hours[tx.FirstSeen[:13]]
		if h == nil {
			h = &distHour{}
			d.hours[tx.FirstSeen[:13]] = h
		}
		h.km += total
		h.count += counted
	}
	// A path with a gap has no known length.
	if counted == len(chain)-1 {
		d.addRoute(total, chain, tx)
	}
	return true
}

// addRoute keeps the path if it is one of the distTopN longest.
func (d *distanceTally) addRoute(km float64, nodes []uint16, tx *StoreTx) {
	at := sort.Search(len(d.routes), func(i int) bool { return d.routes[i].km < km })
	if at >= distTopN {
		return
	}
	d.routes = slices.Insert(d.routes, at, distRoute{km, slices.Clone(nodes), tx})
	d.routes = d.routes[:min(len(d.routes), distTopN)]
}

// name is the node's name, or the start of its key when it has none.
func (d *distanceTally) name(n uint16) string {
	info := d.nodes.nodes[n]
	if info.Name == "" {
		return info.PublicKey[:min(8, len(info.PublicKey))]
	}
	return info.Name
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// response builds the API response. It reads the counted transmissions, so
// callers hold s.mu.RLock; its work depends on the number of links, not on the
// number of packets.
func (d *distanceTally) response() *DistanceAnalyticsResponse {
	links := make([]*distLink, 0, len(d.links))
	for _, l := range d.links {
		if l.count > 0 {
			links = append(links, l)
		}
	}
	sort.Slice(links, func(i, j int) bool {
		a, b := links[i], links[j]
		if a.km != b.km {
			return a.km < b.km
		}
		return a.tx.ID < b.tx.ID
	})

	all := linkStats(links, "")
	out := &DistanceAnalyticsResponse{
		Summary: DistanceSummary{
			TotalHops: all.Count, TotalPaths: d.paths, UncertainPaths: d.uncertain,
			AvgDist: all.Avg, MaxDist: all.Max,
		},
		TopHops:  make([]DistanceHop, 0, distTopN),
		TopPaths: make([]DistancePath, 0, len(d.routes)),
		CatStats: map[string]*CategoryDistStats{
			"R↔R": linkStats(links, "R↔R"),
			"C↔R": linkStats(links, "C↔R"),
			"C↔C": linkStats(links, "C↔C"),
		},
		DistHistogram: linkHistogram(links),
		DistOverTime:  make([]DistOverTimeEntry, 0, len(d.hours)),
	}
	for i := len(links) - 1; i >= 0 && len(out.TopHops) < distTopN; i-- {
		l := links[i]
		out.TopHops = append(out.TopHops, DistanceHop{
			FromName: d.name(l.from), FromPk: d.nodes.nodes[l.from].PublicKey,
			ToName: d.name(l.to), ToPk: d.nodes.nodes[l.to].PublicKey,
			Dist: round2(l.km), Type: l.kind, ObsCount: l.count,
			Hash: l.tx.Hash, Timestamp: l.tx.FirstSeen,
		})
	}
	for _, r := range d.routes {
		p := DistancePath{Hash: r.tx.Hash, TotalDist: round2(r.km), HopCount: len(r.nodes) - 1, Timestamp: r.tx.FirstSeen}
		for i := 0; i+1 < len(r.nodes); i++ {
			from, to := r.nodes[i], r.nodes[i+1]
			p.Hops = append(p.Hops, DistancePathHop{
				FromName: d.name(from), FromPk: d.nodes.nodes[from].PublicKey,
				ToName: d.name(to), ToPk: d.nodes.nodes[to].PublicKey,
				Dist: round2(d.link(from, to).km),
			})
		}
		out.TopPaths = append(out.TopPaths, p)
	}
	for hour, h := range d.hours {
		out.DistOverTime = append(out.DistOverTime, DistOverTimeEntry{Hour: hour, Avg: round2(h.km / float64(h.count)), Count: h.count})
	}
	sort.Slice(out.DistOverTime, func(i, j int) bool { return out.DistOverTime[i].Hour < out.DistOverTime[j].Hour })
	return out
}

// linkStats summarises the links of one kind ("" for all), each weighed by the
// packets that took it. links are sorted by length.
func linkStats(links []*distLink, kind string) *CategoryDistStats {
	st := &CategoryDistStats{}
	sum := 0.0
	for _, l := range links {
		if kind != "" && l.kind != kind {
			continue
		}
		if st.Count == 0 {
			st.Min = round2(l.km)
		}
		st.Max = round2(l.km)
		st.Count += l.count
		sum += l.km * float64(l.count)
	}
	if st.Count == 0 {
		return st
	}
	st.Avg = round2(sum / float64(st.Count))
	seen := 0
	for _, l := range links {
		if kind != "" && l.kind != kind {
			continue
		}
		if seen += l.count; seen > st.Count/2 {
			st.Median = round2(l.km)
			break
		}
	}
	return st
}

// linkHistogram bins the packets over links by length, without bins when there
// are no links. links are sorted by length.
func linkHistogram(links []*distLink) *Histogram {
	if len(links) == 0 {
		return &Histogram{Bins: []HistogramBin{}}
	}
	lo, hi := links[0].km, links[len(links)-1].km
	w := (hi - lo) / distHistBins
	if w == 0 {
		w = 1
	}
	h := &Histogram{Bins: make([]HistogramBin, distHistBins), Min: round2(lo), Max: round2(hi)}
	for i := range h.Bins {
		h.Bins[i].X = math.Round((lo+float64(i)*w)*10) / 10
		h.Bins[i].W = math.Round(w*10) / 10
	}
	for _, l := range links {
		h.Bins[min(int((l.km-lo)/w), distHistBins-1)].Count += l.count
	}
	return h
}

// GetAnalyticsDistance returns the distance analytics. The unfiltered query is
// served from the background recomputer (#1240) when it runs, a region or area
// from a TTL cache.
func (s *PacketStore) GetAnalyticsDistance(region, area string) *DistanceAnalyticsResponse {
	if region == "" && area == "" {
		s.analyticsRecomputerMu.RLock()
		rc := s.recompDistance
		s.analyticsRecomputerMu.RUnlock()
		if rc != nil {
			if d, ok := rc.Load().(*DistanceAnalyticsResponse); ok {
				s.cacheMu.Lock()
				s.cacheHits++
				s.cacheMu.Unlock()
				return d
			}
		}
	}
	cacheKey := region + "|" + area
	s.cacheMu.Lock()
	if cached, ok := s.distCache[cacheKey]; ok && time.Now().Before(cached.expiresAt) {
		s.cacheHits++
		s.cacheMu.Unlock()
		return cached.data
	}
	s.cacheMisses++
	s.cacheMu.Unlock()

	result := s.computeAnalyticsDistance(region, area)

	s.cacheMu.Lock()
	s.distCache[cacheKey] = &cachedDistance{data: result, expiresAt: time.Now().Add(s.rfCacheTTL)}
	s.cacheMu.Unlock()
	return result
}

// computeAnalyticsDistance measures the links in the stored flood paths whose
// hops are all certain, as region's own observers received them. area keeps
// the adverts sent from that area.
func (s *PacketStore) computeAnalyticsDistance(region, area string) *DistanceAnalyticsResponse {
	sc := s.newPathScope(region, TimeWindow{})
	var areaNodes map[string]bool
	if area != "" {
		areaNodes = s.resolveAreaNodes(area)
	}
	d := newDistanceTally(s.getCachedNodesAndPM())
	if region != "" && len(sc.regionObs) == 0 {
		return d.response() // nobody there received anything
	}

	s.mu.RLock()
	packets := slices.Clone(s.packets) // eviction shifts s.packets in place
	s.mu.RUnlock()

	// s.mu is let go between batches, so ingest never waits for a whole scan
	// (#1239).
	scan := func(txs []*StoreTx, visit func(*StoreTx, []string)) {
		for batch := range slices.Chunk(txs, distanceBatch) {
			s.mu.RLock()
			for _, tx := range batch {
				if areaNodes != nil && !areaNodes[advertOriginator(tx)] {
					continue
				}
				if p, ok := sc.path(tx); ok {
					visit(tx, p.hops)
				}
			}
			s.mu.RUnlock()
		}
	}
	var pending []*StoreTx // paths over a far link, until the evidence is in
	scan(packets, func(tx *StoreTx, hops []string) {
		if !d.add(tx, hops, false) {
			pending = append(pending, tx)
		}
	})
	scan(pending, func(tx *StoreTx, hops []string) { d.add(tx, hops, true) })

	s.mu.RLock()
	defer s.mu.RUnlock()
	return d.response()
}
