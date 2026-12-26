package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

// valueCounts holds samples as value → number of occurrences. LoRa radios
// report SNR in quarter dB and RSSI in whole dBm, and a frame has at most 255
// bytes, so millions of samples have a few hundred distinct values: the exact
// median, extremes and histogram need neither the samples nor a sort of them.
type valueCounts map[float64]int

type valueStats struct {
	n                             int
	sum                           float64
	min, max, avg, median, stdDev float64
}

func (c valueCounts) sorted() []float64 {
	vals := make([]float64, 0, len(c))
	for v := range c {
		vals = append(vals, v)
	}
	slices.Sort(vals)
	return vals
}

// stats returns the zero value for no samples. The median of an even number
// of samples is the upper of the two in the middle.
func (c valueCounts) stats() valueStats {
	var st valueStats
	if len(c) == 0 {
		return st
	}
	vals := c.sorted()
	for _, v := range vals {
		st.n += c[v]
		st.sum += v * float64(c[v])
	}
	st.min, st.max = vals[0], vals[len(vals)-1]
	st.avg = st.sum / float64(st.n)
	seen, variance := 0, 0.0
	for _, v := range vals {
		if seen <= st.n/2 && st.n/2 < seen+c[v] {
			st.median = v
		}
		seen += c[v]
		variance += (v - st.avg) * (v - st.avg) * float64(c[v])
	}
	st.stdDev = math.Sqrt(variance / float64(st.n))
	return st
}

func (st valueStats) response() map[string]interface{} {
	return map[string]interface{}{"min": st.min, "max": st.max, "avg": st.avg, "median": st.median, "stddev": st.stdDev}
}

// histogram spreads the samples over bins of equal width between the extremes.
func (c valueCounts) histogram(st valueStats, bins int) map[string]interface{} {
	if st.n == 0 {
		return map[string]interface{}{"bins": []interface{}{}, "min": 0, "max": 0}
	}
	rng := st.max - st.min
	if rng == 0 {
		rng = 1
	}
	width := rng / float64(bins)
	counts := make([]int, bins)
	for v, n := range c {
		counts[min(int((v-st.min)/width), bins-1)] += n
	}
	out := make([]map[string]interface{}, bins)
	for i, n := range counts {
		out[i] = map[string]interface{}{"x": st.min + float64(i)*width, "w": width, "count": n}
	}
	return map[string]interface{}{"bins": out, "min": st.min, "max": st.max}
}

// snrSummary is the running summary of the SNR samples of one group.
type snrSummary struct {
	n             int
	sum, min, max float64
}

func (a *snrSummary) add(v float64) {
	if a.n == 0 || v < a.min {
		a.min = v
	}
	if a.n == 0 || v > a.max {
		a.max = v
	}
	a.n++
	a.sum += v
}

func (a *snrSummary) merge(o snrSummary) {
	if o.n == 0 {
		return
	}
	if a.n == 0 || o.min < a.min {
		a.min = o.min
	}
	if a.n == 0 || o.max > a.max {
		a.max = o.max
	}
	a.n += o.n
	a.sum += o.sum
}

func snrGroup(m map[string]*snrSummary, key string) *snrSummary {
	a := m[key]
	if a == nil {
		a = &snrSummary{}
		m[key] = a
	}
	return a
}

type rfScatterPoint struct {
	SNR  float64 `json:"snr"`
	RSSI float64 `json:"rssi"`
}

// maxScatterPoints is where rfScatter halves its sample, so a chart gets 500
// to 1000 points once there are that many.
const maxScatterPoints = 1000

// rfScatter keeps every step-th point it is given, doubling step whenever the
// sample is full, instead of keeping all points to pick from at the end.
type rfScatter struct {
	points []rfScatterPoint
	step   int
	seen   int
	cap    int // 0 defaults to maxScatterPoints
}

func (s *rfScatter) add(p rfScatterPoint) {
	limit := s.cap
	if limit <= 0 {
		limit = maxScatterPoints
	}
	if s.step == 0 {
		s.step = 1
	}
	if s.seen%s.step == 0 {
		if len(s.points) == limit {
			half := limit / 2
			for i := 0; i < half; i++ {
				s.points[i] = s.points[2*i]
			}
			s.points = s.points[:half]
			s.step *= 2
		}
		if s.seen%s.step == 0 {
			s.points = append(s.points, p)
		}
	}
	s.seen++
}

// rfStats is everything the RF analytics report, as counts.
type rfStats struct {
	obs             int // reports, also those of an observer's own transmissions
	txs             int // distinct packets
	snr, rssi       valueCounts
	sizes           valueCounts    // frame bytes, one per packet
	payloadTypes    map[int]int    // one per packet
	hours           map[string]int // hour → packets heard in it
	snrByType       map[string]*snrSummary
	snrByHour       map[string]*snrSummary
	scatter         rfScatter
	firstTS, lastTS string
}

func newRFStats() *rfStats {
	return &rfStats{
		snr: valueCounts{}, rssi: valueCounts{}, sizes: valueCounts{},
		payloadTypes: map[int]int{}, hours: map[string]int{},
		snrByType: map[string]*snrSummary{}, snrByHour: map[string]*snrSummary{},
	}
}

// addPacket counts a packet the first time a report of it is counted. A
// packet without a hash cannot be told from another one, so only its reports
// count.
func (r *rfStats) addPacket(tx *StoreTx) {
	r.txs++
	if n := tx.frameBytes(); n > 0 {
		r.sizes[float64(n)]++
	}
	if tx.PayloadType != nil {
		r.payloadTypes[*tx.PayloadType]++
	}
}

func (r *rfStats) addTime(ts string) {
	if ts == "" {
		return
	}
	if r.firstTS == "" || ts < r.firstTS {
		r.firstTS = ts
	}
	if ts > r.lastTS {
		r.lastTS = ts
	}
}

// addReport counts one observation. An observer's report of its own
// transmission is traffic but no reception, so it carries no signal.
func (r *rfStats) addReport(obs *StoreObs, byType *snrSummary) {
	r.obs++
	r.addTime(obs.Timestamp)
	if obs.isOwnTransmission() {
		return
	}
	if obs.RSSI != nil {
		r.rssi[*obs.RSSI]++
	}
	if obs.SNR == nil {
		return
	}
	snr := *obs.SNR
	r.snr[snr]++
	byType.add(snr)
	if obs.RSSI != nil {
		r.scatter.add(rfScatterPoint{SNR: snr, RSSI: *obs.RSSI})
	}
	if hr := hourOf(obs.Timestamp); hr != "" {
		snrGroup(r.snrByHour, hr).add(snr)
	}
}

// hourOf returns the "YYYY-MM-DDTHH" part of a timestamp, "" without one.
func hourOf(ts string) string {
	if len(ts) < 13 {
		return ""
	}
	return ts[:13]
}

// payloadTypeLabel names a packet's type as the SNR-by-type table shows it.
func payloadTypeLabel(tx *StoreTx) string {
	if tx == nil || tx.PayloadType == nil {
		return "UNK"
	}
	if name, ok := payloadTypeNames[*tx.PayloadType]; ok {
		return name
	}
	return fmt.Sprintf("UNK(%d)", *tx.PayloadType)
}

// addTransmission counts tx with all its observations.
func (r *rfStats) addTransmission(tx *StoreTx) {
	if tx.Hash != "" {
		r.addPacket(tx)
	}
	if len(tx.Observations) == 0 {
		// Legacy: transmission without observations
		r.obs++
		r.addTime(tx.FirstSeen)
		if !isObserverTX(tx.Direction) {
			if tx.SNR != nil {
				r.snr[*tx.SNR]++
			}
			if tx.RSSI != nil {
				r.rssi[*tx.RSSI]++
			}
		}
		if hr := hourOf(tx.FirstSeen); hr != "" {
			r.hours[hr]++
		}
		return
	}
	// Created on first use: a type without a sample is not reported.
	var byType *snrSummary
	var hours [4]string // the few hours one packet is heard in
	seen := hours[:0]
	for _, obs := range tx.Observations {
		if byType == nil && obs.SNR != nil && !obs.isOwnTransmission() {
			byType = snrGroup(r.snrByType, payloadTypeLabel(tx))
		}
		r.addReport(obs, byType)
		hr := hourOf(obs.Timestamp)
		if hr == "" || (tx.Hash != "" && slices.Contains(seen, hr)) {
			continue
		}
		seen = append(seen, hr)
		r.hours[hr]++
	}
}

// response builds the endpoint's answer. Call it without s.mu.
func (r *rfStats) response() map[string]interface{} {
	type hourCount struct {
		Hour  string `json:"hour"`
		Count int    `json:"count"`
	}
	packetsPerHour := make([]hourCount, 0, len(r.hours))
	for hr, n := range r.hours {
		packetsPerHour = append(packetsPerHour, hourCount{hr, n})
	}
	sort.Slice(packetsPerHour, func(i, j int) bool { return packetsPerHour[i].Hour < packetsPerHour[j].Hour })

	type ptEntry struct {
		Type  int    `json:"type"`
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	payloadTypes := make([]ptEntry, 0, len(r.payloadTypes))
	for t, n := range r.payloadTypes {
		payloadTypes = append(payloadTypes, ptEntry{t, payloadTypeLabel(&StoreTx{PayloadType: &t}), n})
	}
	sort.Slice(payloadTypes, func(i, j int) bool { return payloadTypes[i].Count > payloadTypes[j].Count })

	type snrTypeEntry struct {
		Name  string  `json:"name"`
		Count int     `json:"count"`
		Avg   float64 `json:"avg"`
		Min   float64 `json:"min"`
		Max   float64 `json:"max"`
	}
	snrByType := make([]snrTypeEntry, 0, len(r.snrByType))
	for name, a := range r.snrByType {
		snrByType = append(snrByType, snrTypeEntry{name, a.n, a.sum / float64(a.n), a.min, a.max})
	}
	sort.Slice(snrByType, func(i, j int) bool { return snrByType[i].Count > snrByType[j].Count })

	type sigTimeEntry struct {
		Hour   string  `json:"hour"`
		Count  int     `json:"count"`
		AvgSnr float64 `json:"avgSnr"`
	}
	signalOverTime := make([]sigTimeEntry, 0, len(r.snrByHour))
	for hr, a := range r.snrByHour {
		signalOverTime = append(signalOverTime, sigTimeEntry{hr, a.n, a.sum / float64(a.n)})
	}
	sort.Slice(signalOverTime, func(i, j int) bool { return signalOverTime[i].Hour < signalOverTime[j].Hour })

	snr, rssi, sizes := r.snr.stats(), r.rssi.stats(), r.sizes.stats()
	avgSize := 0
	if sizes.n > 0 {
		avgSize = int(sizes.sum) / sizes.n
	}
	scatter := r.scatter.points
	if scatter == nil {
		scatter = []rfScatterPoint{}
	}
	return map[string]interface{}{
		"totalPackets":       snr.n,
		"totalAllPackets":    r.obs,
		"totalTransmissions": r.txs,
		"snr":                snr.response(),
		"rssi":               rssi.response(),
		"snrValues":          r.snr.histogram(snr, 20),
		"rssiValues":         r.rssi.histogram(rssi, 20),
		"packetSizes":        r.sizes.histogram(sizes, 25),
		"minPacketSize":      int(sizes.min),
		"maxPacketSize":      int(sizes.max),
		"avgPacketSize":      avgSize,
		"packetsPerHour":     packetsPerHour,
		"payloadTypes":       payloadTypes,
		"snrByType":          snrByType,
		"signalOverTime":     signalOverTime,
		"scatterData":        scatter,
		"timeSpanHours":      hoursBetween(r.firstTS, r.lastTS),
	}
}

// hoursBetween returns the hours from one stored timestamp to another, 0 when
// they are equal or either is not a time.
func hoursBetween(from, to string) float64 {
	parse := func(ts string) (time.Time, bool) {
		t, err := time.Parse("2006-01-02 15:04:05", ts)
		if err != nil {
			t, err = time.Parse(time.RFC3339, ts)
		}
		return t, err == nil
	}
	a, okA := parse(from)
	b, okB := parse(to)
	if from == to || !okA || !okB {
		return 0
	}
	return float64(b.UnixMilli()-a.UnixMilli()) / 3600000.0
}

func (s *PacketStore) computeAnalyticsRF(regionObs map[string]bool, area string, window TimeWindow) map[string]interface{} {
	var areaNodes map[string]bool
	if area != "" {
		areaNodes = s.resolveAreaNodes(area)
	}
	// The lock covers the scan only, not the statistics.
	stats := func() *rfStats {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.collectRFLocked(regionObs, areaNodes, window)
	}()
	return stats.response()
}

// collectRFLocked counts the packets and reports of the selection. With a
// region it counts the reports of its observers inside the window; without
// one, every report of the packets first seen inside it. Caller holds s.mu.
func (s *PacketStore) collectRFLocked(regionObs, areaNodes map[string]bool, window TimeWindow) *rfStats {
	r := newRFStats()
	inArea := func(tx *StoreTx) bool {
		if areaNodes == nil {
			return true
		}
		d := tx.ParsedDecoded()
		pk, _ := d["public_key"].(string)
		if pk == "" {
			pk, _ = d["pubKey"].(string)
		}
		return pk != "" && areaNodes[pk]
	}

	if regionObs == nil {
		for _, tx := range s.packets {
			if window.Includes(tx.FirstSeen) && inArea(tx) {
				r.addTransmission(tx)
			}
		}
		if areaNodes == nil {
			s.rollup.mergeRF(r, window)
		}
		return r
	}

	// Several of the region's observers can report one packet.
	type txHour struct {
		tx *StoreTx
		hr string
	}
	seenTx := map[*StoreTx]struct{}{}
	seenHour := map[txHour]struct{}{}
	for obsID := range regionObs {
		for _, obs := range s.byObserver[obsID] {
			if !window.Includes(obs.Timestamp) {
				continue
			}
			tx := s.byTxID[obs.TransmissionID]
			if tx != nil && !inArea(tx) {
				continue
			}
			var byType *snrSummary
			if obs.SNR != nil && !obs.isOwnTransmission() {
				byType = snrGroup(r.snrByType, payloadTypeLabel(tx))
			}
			r.addReport(obs, byType)
			known := tx != nil && tx.Hash != ""
			if known {
				if _, dup := seenTx[tx]; !dup {
					seenTx[tx] = struct{}{}
					r.addPacket(tx)
				}
			}
			hr := hourOf(obs.Timestamp)
			if hr == "" {
				continue
			}
			if known {
				key := txHour{tx, hr}
				if _, dup := seenHour[key]; dup {
					continue
				}
				seenHour[key] = struct{}{}
			}
			r.hours[hr]++
		}
	}
	return r
}
