package main

import (
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/meshcore-analyzer/lora"
	"github.com/meshcore-analyzer/packetpath"
)

// relay_airtime_share.go — issues #1359 + #1768
//
// Implements the "Relay Airtime Share" analytics metric:
//   score(packet) = TimeOnAir(payload_bytes, preset)
//                   × COUNT(DISTINCT repeater_pubkey across observations)
//
// #1768 swapped the original byte-only proxy (`bytes × relays`) for
// closed-form LoRa Time-on-Air. The byte proxy underweighted small
// frames by ~3-4× because the additive preamble + fixed-symbol
// intercept does NOT cancel under per-type normalization. ToA fixes
// the headline divergence the dumbbell chart is supposed to show.
//
// The PHY preset is config-driven (analytics.loraPreset in
// config.example.json). A field left out of the config comes from the
// setting most active observers report ("MHz,kHz,SF,CR", firmware
// `get radio`), and only when none reports one from the default
// 869.6 MHz / BW 62.5 kHz / SF 8 / CR 4/5. The SF-dependent preamble
// comes from internal/lora.PreambleForSF.
//
// Aggregated by payload_type and ADVERT routing kind. Originator TX is excluded — a
// never-relayed direct message scores 0, which is the correct framing for a
// "relay amplification" metric. In-memory only; no SQL, no new index.

// defaultLoRaPreset is the fallback when neither the config nor any
// observer gives a preset.
func defaultLoRaPreset() lora.Preset {
	return lora.Preset{
		FreqHz:   869.6e6,
		BWkHz:    62.5,
		SF:       8,
		CR:       5,
		Preamble: lora.PreambleForSF(8),
	}
}

// Where the effective preset came from, surfaced as preset.source.
const (
	presetSourceDefault   = "default"
	presetSourceObservers = "observers"
	presetSourceConfig    = "config"
)

// parseRadioPreset reads an observer's "MHz,kHz,SF,CR" radio string, the
// firmware `get radio` reply (CommonRadioPrefs.cpp: freq,bw,sf,cr with cr
// the 4/N denominator 5..8). ok=false when it is not a usable preset: the
// ranges are the ones firmware `set radio` accepts (freq 150..2500 MHz,
// bw 7..500 kHz, cr 5..8), with sf 6..12 as lora.TimeOnAir needs.
func parseRadioPreset(radio string) (lora.Preset, bool) {
	parts := strings.Split(radio, ",")
	if len(parts) != 4 {
		return lora.Preset{}, false
	}
	freq, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	bw, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	sf, err3 := strconv.Atoi(strings.TrimSpace(parts[2]))
	cr, err4 := strconv.Atoi(strings.TrimSpace(parts[3]))
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil ||
		!(freq >= 150 && freq <= 2500) || !(bw >= 7 && bw <= 500) ||
		sf < 6 || sf > 12 || cr < 5 || cr > 8 {
		return lora.Preset{}, false
	}
	return lora.Preset{FreqHz: freq * 1e6, BWkHz: bw, SF: sf, CR: cr, Preamble: lora.PreambleForSF(sf)}, true
}

// mostReportedPreset is the preset most radio strings agree on. The vote is
// on bw, sf and cr, the fields that set Time-on-Air; the frequency is the
// one most reported within the winning group (after canonicalRadio). Ties
// go to the lowest value so the result is stable.
func mostReportedPreset(radios []string) (lora.Preset, bool) {
	type phy struct {
		bw     float64
		sf, cr int
	}
	votes := make(map[phy]int, 4)
	freqs := make(map[phy]map[float64]int, 4)
	for _, r := range radios {
		p, ok := parseRadioPreset(canonicalRadio(r))
		if !ok {
			continue
		}
		k := phy{p.BWkHz, p.SF, p.CR}
		votes[k]++
		if freqs[k] == nil {
			freqs[k] = make(map[float64]int, 2)
		}
		freqs[k][p.FreqHz]++
	}
	var best phy
	bestN := 0
	for k, n := range votes {
		if n > bestN || (n == bestN && (k.bw < best.bw || (k.bw == best.bw && (k.sf < best.sf || (k.sf == best.sf && k.cr < best.cr))))) {
			best, bestN = k, n
		}
	}
	if bestN == 0 {
		return lora.Preset{}, false
	}
	freq, freqN := 0.0, 0
	for f, n := range freqs[best] {
		if n > freqN || (n == freqN && f < freq) {
			freq, freqN = f, n
		}
	}
	return lora.Preset{FreqHz: freq, BWkHz: best.bw, SF: best.sf, CR: best.cr, Preamble: lora.PreambleForSF(best.sf)}, true
}

// activeObserverRadios returns the radio string of every active observer
// that reports one. One small query (one row per observer).
func (db *DB) activeObserverRadios() ([]string, error) {
	rows, err := db.conn.Query(`SELECT radio FROM observers
		WHERE (inactive IS NULL OR inactive = 0) AND radio IS NOT NULL AND radio != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// resolveLoRaPreset returns the effective preset and where its Time-on-Air
// fields came from. The base is the setting most active observers report,
// or the default when none does; every field set in analytics.loraPreset
// overrides it. The source is config only when the config sets bw, sf or
// cr: a configured freq alone is a caption and does not change ToA.
//
// Out-of-range SF / CR in the config are NOT silently clamped on a
// per-field basis. Instead we keep the base value for the offending field
// AND log a single WARN at resolve time naming the field plus the actual
// vs. effective value. There is no startup-time analytics-config
// validation gate today, so refusal-to-start is not an option: the WARN
// is the gate. Zero / unset fields keep the base silently (the operator
// opted out of overriding that param).
//
// Reads the observers table: call it without holding s.mu.
func (s *PacketStore) resolveLoRaPreset() (lora.Preset, string) {
	p, source := defaultLoRaPreset(), presetSourceDefault
	if s != nil && s.db != nil {
		radios, err := s.db.activeObserverRadios()
		if err != nil {
			log.Printf("[analytics.loraPreset] observer radios: %v", err)
		} else if rp, ok := mostReportedPreset(radios); ok {
			p, source = rp, presetSourceObservers
		}
	}
	if s == nil || s.config == nil || s.config.Analytics == nil || s.config.Analytics.LoRaPreset == nil {
		return p, source
	}
	cfg := s.config.Analytics.LoRaPreset
	if cfg.FreqHz > 0 {
		p.FreqHz = cfg.FreqHz
	}
	if cfg.BWkHz > 0 {
		p.BWkHz = cfg.BWkHz
		source = presetSourceConfig
	}
	if cfg.SF != 0 {
		if cfg.SF >= 6 && cfg.SF <= 12 {
			p.SF = cfg.SF
			p.Preamble = lora.PreambleForSF(cfg.SF)
			source = presetSourceConfig
		} else {
			log.Printf("[analytics.loraPreset] WARN: sf=%d out of range [6,12], using sf=%d", cfg.SF, p.SF)
		}
	}
	if cfg.CR != 0 {
		if cfg.CR >= 5 && cfg.CR <= 8 {
			p.CR = cfg.CR
			source = presetSourceConfig
		} else {
			log.Printf("[analytics.loraPreset] WARN: cr=%d out of range [5,8], using cr=%d", cfg.CR, p.CR)
		}
	}
	return p, source
}

// presetResponse shapes the preset for the API response and the
// analytics caption (issue #1768 — operators can't interpret an
// "Airtime %" headline without knowing what PHY assumptions it bakes
// in). All four free params plus the derived preamble are surfaced.
type presetResponse struct {
	FreqHz   float64 `json:"freq_hz"`
	BWkHz    float64 `json:"bw_khz"`
	SF       int     `json:"sf"`
	CR       int     `json:"cr"`
	Preamble int     `json:"preamble"`
	// Source is where the preset came from: config, observers or default.
	Source string `json:"source"`
}

func presetJSON(p lora.Preset, source string) presetResponse {
	return presetResponse{
		FreqHz:   p.FreqHz,
		BWkHz:    p.BWkHz,
		SF:       p.SF,
		CR:       p.CR,
		Preamble: p.Preamble,
		Source:   source,
	}
}

// distinctRelayCount returns the number of distinct hop prefixes in the
// observed paths of tx, the repeaters that forwarded it. It counts hops and
// not nodes: a shared prefix does not say which repeater forwarded, but it
// does say one did. Repeaters that share a prefix count once, so for a flood
// this is a lower bound; a direct path is the route still to go, counted as
// if the packet completed it. u is scratch reused across transmissions.
//
// The count is kept on tx until it gets another observation, so a compute
// costs one pass over the transmissions and not over all their observations.
//
// Caller MUST hold s.mu at least RLock.
func distinctRelayCount(tx *StoreTx, u *repeaterUnion) int {
	if tx == nil {
		return 0
	}
	n := uint64(len(tx.Observations))
	if memo := tx.relayCount.Load(); memo>>32 == n {
		return int(uint32(memo))
	}
	u.reset()
	last := ""
	for _, obs := range tx.Observations {
		if obs != nil && obs.PathJSON != last {
			last = obs.PathJSON
			u.addPath(last)
		}
	}
	tx.relayCount.Store(n<<32 | uint64(u.count()))
	return u.count()
}

// relayCountBatch bounds how many transmissions warmRelayCounts reads under
// one hold of s.mu.
const relayCountBatch = 2000

// warmRelayCounts fills the distinctRelayCount memos in short holds of s.mu,
// so the compute that follows does not read every observation under one. A
// packet that moves between batches is counted by the compute itself.
func (s *PacketStore) warmRelayCounts() {
	var union repeaterUnion
	for from := 0; ; from += relayCountBatch {
		s.mu.RLock()
		if from >= len(s.packets) {
			s.mu.RUnlock()
			return
		}
		for _, tx := range s.packets[from:min(from+relayCountBatch, len(s.packets))] {
			distinctRelayCount(tx, &union)
		}
		s.mu.RUnlock()
	}
}

// computeRelayAirtimeShare aggregates by payload_type, splitting only ADVERT
// by recorded routing. Other payload-mix analytics retain their usual grouping.
//
// Returns:
//
//	{
//	  "rows":        [{payload_type, type, count, count_pct, score, airtime_pct}, ...] sorted by airtime_pct desc,
//	  "total_count": int,
//	  "total_score": int64 (nanoseconds of LoRa Time-on-Air × repeater-count, summed across packets),
//	  "window":      window label,
//	  "cached":      false (overwritten by cached wrapper),
//	}
func (s *PacketStore) computeRelayAirtimeShare(window TimeWindow) map[string]interface{} {
	s.warmRelayCounts()
	preset, presetSource := s.resolveLoRaPreset()
	s.mu.RLock()
	defer s.mu.RUnlock()

	ptNames := payloadTypeNames

	type bucket struct {
		count int
		score int64 // sum of ToA(payload) × relays, in nanoseconds
	}
	// The additional key has four possible values, all for ADVERT.
	type bucketKey struct {
		payloadType int
		advertKind  string
	}
	buckets := make(map[bucketKey]*bucket)
	// Filter before allocating the hash map. Reuse the packet slice when every
	// record is eligible; otherwise copy only the selected pointers. This keeps
	// short-window scratch space small without a full-window allocation penalty.
	selected := s.packets
	filtered := false
	for i, tx := range s.packets {
		if tx == nil || tx.PayloadType == nil || !window.Includes(tx.FirstSeen) {
			if !filtered {
				selected = append([]*StoreTx(nil), s.packets[:i]...)
				filtered = true
			}
			continue
		}
		if filtered {
			selected = append(selected, tx)
		}
	}
	// Low bits union known evidence; the high bit deduplicates scores below.
	seenHash := make(map[string]uint8, len(selected))
	for _, tx := range selected {
		if *tx.PayloadType == PayloadADVERT && tx.Hash != "" {
			seenHash[tx.Hash] |= tx.AdvertRouteEvidence
		}
	}
	if filtered {
		// An eligible hash keeps its known older evidence, but neither hashes
		// found only outside the window nor their scores enter the result.
		for _, tx := range s.packets {
			if tx != nil && tx.PayloadType != nil && *tx.PayloadType == PayloadADVERT && tx.Hash != "" {
				if mask, eligible := seenHash[tx.Hash]; eligible {
					seenHash[tx.Hash] = mask | tx.AdvertRouteEvidence
				}
			}
		}
	}
	totalCount := 0
	var totalScore int64
	var union repeaterUnion
	for _, tx := range selected {
		if tx.Hash != "" {
			if seenHash[tx.Hash]&128 != 0 {
				continue
			}
			seenHash[tx.Hash] |= 128
		}
		pt := *tx.PayloadType
		key := bucketKey{payloadType: pt}
		if pt == PayloadADVERT {
			mask := tx.AdvertRouteEvidence
			if tx.Hash != "" {
				mask = seenHash[tx.Hash] & 3
			}
			key.advertKind = packetpath.AdvertKind(mask)
		}
		b := buckets[key]
		if b == nil {
			b = &bucket{}
			buckets[key] = b
		}
		b.count++
		totalCount++

		// payload bytes from RawHex (2 hex chars per byte). Score is
		// LoRa Time-on-Air (nanoseconds) × distinct relays — see
		// resolveLoRaPreset for the assumed PHY block (issue #1768).
		payloadBytes := tx.frameBytes() // a located advert keeps its length
		relays := distinctRelayCount(tx, &union)
		toa := lora.TimeOnAir(payloadBytes, preset)
		score := int64(toa) * int64(relays)
		b.score += score
		totalScore += score
	}

	// Merge 10-minute historical rollup under the current LoRa preset.
	s.rollup.mergeAirtime(window, preset, func(pt int, advertKind string, count int, score int64) {
		key := bucketKey{payloadType: pt, advertKind: advertKind}
		b := buckets[key]
		if b == nil {
			b = &bucket{}
			buckets[key] = b
		}
		b.count += count
		b.score += score
		totalCount += count
		totalScore += score
	})

	rows := make([]map[string]interface{}, 0, len(buckets))
	for key, b := range buckets {
		pt := key.payloadType
		name := ptNames[pt]
		if name == "" {
			name = "UNK"
		}
		var countPct, airtimePct float64
		if totalCount > 0 {
			countPct = float64(b.count) / float64(totalCount) * 100.0
		}
		if totalScore > 0 {
			airtimePct = float64(b.score) / float64(totalScore) * 100.0
		}
		row := map[string]interface{}{
			"payload_type": name,
			"type":         pt,
			"count":        b.count,
			"count_pct":    countPct,
			"score":        b.score,
			"airtime_pct":  airtimePct,
		}
		if key.advertKind != "" {
			row["advert_kind"] = key.advertKind
		}
		rows = append(rows, row)
	}

	// Sort descending by airtime_pct; tiebreak count desc, then name/kind asc
	// for deterministic ordering.
	sort.SliceStable(rows, func(i, j int) bool {
		ai, _ := rows[i]["airtime_pct"].(float64)
		aj, _ := rows[j]["airtime_pct"].(float64)
		if ai != aj {
			return ai > aj
		}
		ci, _ := rows[i]["count"].(int)
		cj, _ := rows[j]["count"].(int)
		if ci != cj {
			return ci > cj
		}
		ni, _ := rows[i]["payload_type"].(string)
		nj, _ := rows[j]["payload_type"].(string)
		if ni != nj {
			return ni < nj
		}
		ki, _ := rows[i]["advert_kind"].(string)
		kj, _ := rows[j]["advert_kind"].(string)
		return ki < kj
	})

	label := ""
	if !window.IsZero() {
		label = window.Label
	}
	return map[string]interface{}{
		"rows":        rows,
		"total_count": totalCount,
		"total_score": totalScore,
		"preset":      presetJSON(preset, presetSource),
		"window":      label,
		"cached":      false,
	}
}

// GetRelayAirtimeShareWithWindow is the cached wrapper around
// computeRelayAirtimeShare. Reuses the existing rfCache + rfCacheTTL pool
// (shared with RF / topology / distance analytics — no new cache layer per
// #1359 spec).
func (s *PacketStore) GetRelayAirtimeShareWithWindow(window TimeWindow) map[string]interface{} {
	cacheKey := "relay-airtime-share|"
	if !window.IsZero() {
		cacheKey += window.CacheKey()
	}
	s.cacheMu.Lock()
	if cached, ok := s.rfCache[cacheKey]; ok && time.Now().Before(cached.expiresAt) {
		s.cacheHits++
		s.cacheMu.Unlock()
		// Shallow copy with cached=true so the JSON client can tell.
		m := cached.data
		out := make(map[string]interface{}, len(m)+1)
		for k, v := range m {
			out[k] = v
		}
		out["cached"] = true
		return out
	}
	s.cacheMisses++
	revision := s.advertEvidenceRevision
	s.cacheMu.Unlock()

	result := s.computeRelayAirtimeShare(window)

	s.cacheMu.Lock()
	if revision == s.advertEvidenceRevision {
		s.rfCache[cacheKey] = &cachedResult{data: result, expiresAt: time.Now().Add(s.rfCacheTTL)}
	}
	s.cacheMu.Unlock()

	return result
}
