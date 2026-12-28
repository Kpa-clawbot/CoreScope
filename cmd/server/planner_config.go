package main

import (
	"fmt"
	"log"
	"math"
	"slices"
)

func (c *PlannerConfig) enabled() bool { return c != nil && c.Enabled }

// resolved applies defaults; invalid values fall back with a warning.
func (c *PlannerConfig) resolved() (PlannerConfig, []string) {
	out := PlannerConfig{
		DefaultRangeKm:   defaultPlannerRangeKm,
		NewAntennaM:      defaultPlannerNewAntennaM,
		ExistingAntennaM: defaultPlannerExistAntenna,
		MaxAreaKm:        defaultPlannerMaxAreaKm,
		NodeMarginKm:     defaultPlannerNodeMarginKm,
		MaxLegKm:         defaultPlannerMaxLegKm,
		UserReach:        &PlannerUserReach{D50Km: defaultPlannerUserD50Km, Slope: defaultPlannerUserSlope},
	}
	if c == nil {
		return out, nil
	}
	var warns []string
	out.Enabled = c.Enabled
	if c.NewAntennaM != 0 {
		if c.NewAntennaM > 0 && c.NewAntennaM <= 100 {
			out.NewAntennaM = c.NewAntennaM
		} else {
			warns = append(warns, "planner.newAntennaM must be within 0-100; using the default")
		}
	}
	if c.ExistingAntennaM != 0 {
		if c.ExistingAntennaM > 0 && c.ExistingAntennaM <= 100 {
			out.ExistingAntennaM = c.ExistingAntennaM
		} else {
			warns = append(warns, "planner.existingAntennaM must be within 0-100; using the default")
		}
	}
	out.MaxAreaKm = plannerSizeKm("maxAreaKm", c.MaxAreaKm, defaultPlannerMaxAreaKm, plannerAreaKmMin, plannerAreaKmMax, &warns)
	out.NodeMarginKm = plannerSizeKm("nodeMarginKm", c.NodeMarginKm, defaultPlannerNodeMarginKm,
		plannerMarginKmMin, plannerMarginKmMax, &warns)
	out.MaxLegKm = plannerSizeKm("maxLegKm", c.MaxLegKm, defaultPlannerMaxLegKm, plannerLegKmMin, plannerLegKmMax, &warns)
	if len(c.RangesKm) > 0 {
		out.RangesKm = plannerResolveRangesKm(c.RangesKm, out.MaxLegKm, &warns)
	}
	if c.DefaultRangeKm != 0 {
		if plannerRangeIn(c.DefaultRangeKm, out.rangesKm()) {
			out.DefaultRangeKm = c.DefaultRangeKm
		} else if len(out.RangesKm) == 0 && plannerRangeAllowed(c.DefaultRangeKm) {
			// Over maxLegKm in the default list; clamped below with its specific warning.
			out.DefaultRangeKm = c.DefaultRangeKm
		} else {
			warns = append(warns, fmt.Sprintf("planner.defaultRangeKm must be one of %s; using the default",
				plannerFormatRanges(out.rangesKm())))
		}
	}
	if u := c.UserReach; u != nil {
		out.UserReach.D50Km = plannerSizeKm("userReach.d50Km", u.D50Km, defaultPlannerUserD50Km,
			plannerUserD50KmMin, plannerUserD50KmMax, &warns)
		out.UserReach.Slope = plannerSizeKm("userReach.slope", u.Slope, defaultPlannerUserSlope,
			plannerUserSlopeMin, plannerUserSlopeMax, &warns)
	}
	// No range above the leg limit is offered, so the default cannot be one.
	if out.DefaultRangeKm > out.MaxLegKm {
		r := out.rangesKm()
		warns = append(warns, fmt.Sprintf("planner.defaultRangeKm %g is over planner.maxLegKm %g; using %g",
			out.DefaultRangeKm, out.MaxLegKm, r[len(r)-1]))
		out.DefaultRangeKm = r[len(r)-1]
	}
	// When custom rangesKm omits the default (30 km), pick the closest allowed one ≤ default, else the smallest.
	if r := out.rangesKm(); !plannerRangeIn(out.DefaultRangeKm, r) {
		pick := r[0]
		for _, v := range r {
			if v <= out.DefaultRangeKm {
				pick = v
			}
		}
		out.DefaultRangeKm = pick
	}
	return out, warns
}

// plannerSizeKm resolves one size limit: v when it lies within lo-hi, def
// when it is unset (0), and def with a warning otherwise (NaN included).
func plannerSizeKm(name string, v, def, lo, hi float64, warns *[]string) float64 {
	switch {
	case v == 0:
		return def
	case v >= lo && v <= hi:
		return v
	}
	*warns = append(*warns, fmt.Sprintf("planner.%s must be within %g-%g; using the default", name, lo, hi))
	return def
}

// plannerResolveRangesKm validates an operator-supplied rangesKm list: finite
// values within [plannerLegKmMin, maxLegKm], sorted, deduplicated, and capped
// at plannerMaxRanges. Invalid entries are dropped with a warning; if none
// remain, nil is returned so the default plannerRangesKm applies.
func plannerResolveRangesKm(raw []float64, maxLegKm float64, warns *[]string) []float64 {
	var valid []float64
	dropped := false
	for _, v := range raw {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < plannerLegKmMin || v > maxLegKm {
			dropped = true
			continue
		}
		valid = append(valid, v)
	}
	if dropped {
		*warns = append(*warns, fmt.Sprintf("planner.rangesKm values must be within %g-%g; invalid entries ignored",
			plannerLegKmMin, maxLegKm))
	}
	if len(valid) == 0 {
		*warns = append(*warns, "planner.rangesKm has no valid entries; using the default")
		return nil
	}
	slices.Sort(valid)
	valid = slices.Compact(valid)
	if len(valid) > plannerMaxRanges {
		*warns = append(*warns, fmt.Sprintf("planner.rangesKm has more than %d entries; keeping the first %d",
			plannerMaxRanges, plannerMaxRanges))
		valid = valid[:plannerMaxRanges]
	}
	return valid[:len(valid):len(valid)]
}

func plannerRangeIn(km float64, allowed []float64) bool {
	for _, r := range allowed {
		if r == km {
			return true
		}
	}
	return false
}

func plannerFormatRanges(rs []float64) string {
	var b []byte
	for i, r := range rs {
		if i > 0 {
			b = append(b, ',')
		}
		b = fmt.Appendf(b, "%g", r)
	}
	return string(b)
}

// rangesKm is the range values resolved c accepts and offers: the explicit
// c.RangesKm (when set) or plannerRangesKm, filtered to <= MaxLegKm, since a
// relay leg is never longer than the A→B leg. The smallest default range
// equals the smallest MaxLegKm, so it is never empty.
func (c PlannerConfig) rangesKm() []float64 {
	if len(c.RangesKm) > 0 {
		var out []float64
		for _, v := range c.RangesKm {
			if v <= c.MaxLegKm {
				out = append(out, v)
			}
		}
		if len(out) > 0 {
			return out[:len(out):len(out)]
		}
	}
	n := 0
	for n < len(plannerRangesKm) && plannerRangesKm[n] <= c.MaxLegKm {
		n++
	}
	return plannerRangesKm[:n:n]
}

// tileLimits is the per-endpoint terrain tile caps for c's size limits. A
// size that is 0 counts as its default, as in resolved().
func (c PlannerConfig) tileLimits() plannerTileLimits {
	or := func(v, def float64) float64 {
		if v == 0 {
			return def
		}
		return v
	}
	maxLeg := or(c.MaxLegKm, defaultPlannerMaxLegKm)
	ranges := PlannerConfig{MaxLegKm: maxLeg, RangesKm: c.RangesKm}.rangesKm()
	return plannerTileCaps(or(c.MaxAreaKm, defaultPlannerMaxAreaKm), or(c.NodeMarginKm, defaultPlannerNodeMarginKm),
		maxLeg, ranges[len(ranges)-1])
}

func plannerRangeAllowed(km float64) bool {
	for _, r := range plannerRangesKm {
		if r == km {
			return true
		}
	}
	return false
}

// clientConfig is /api/config/client "planner"; nil when disabled. Radio
// defaults come from the los block (frequency, k) so both tools agree.
func (c *PlannerConfig) clientConfig(los *LOSConfig) *PlannerClientConfig {
	if !c.enabled() {
		return nil
	}
	r, _ := c.resolved()
	l, _ := los.resolved()
	return &PlannerClientConfig{
		DefaultRangeKm:   r.DefaultRangeKm,
		RangesKm:         r.rangesKm(),
		NewAntennaM:      r.NewAntennaM,
		ExistingAntennaM: r.ExistingAntennaM,
		FrequencyMHz:     l.FrequencyMHz,
		KFactor:          l.KFactor,
		MaxPoints:        plannerMaxPoints,
		MaxLegKm:         r.MaxLegKm,
		MaxAreaKm:        r.MaxAreaKm,
		NodeMarginKm:     r.NodeMarginKm,
		MaxSites:         plannerMaxSites,
		MinClearance:     plannerMinClearance,
		UserReach:        *r.UserReach,
	}
}

func logPlannerConfig(c *PlannerConfig) {
	if !c.enabled() {
		return
	}
	r, warns := c.resolved()
	for _, w := range warns {
		log.Printf("[planner] %s", w)
	}
	lim := r.tileLimits()
	log.Printf("[planner] enabled (range=%.0f km, new=%.0f m, existing=%.0f m, "+
		"maxArea=%g km, nodeMargin=%g km, maxLeg=%g km, userReach d50=%g km slope=%g)",
		r.DefaultRangeKm, r.NewAntennaM, r.ExistingAntennaM, r.MaxAreaKm, r.NodeMarginKm, r.MaxLegKm,
		r.UserReach.D50Km, r.UserReach.Slope)
	log.Printf("[planner] terrain tiles per request: coverage %d, relay %d, profile %d, viewshed %d; "+
		"one view takes up to %.0f MB (%.1f MB a tile)",
		lim.Coverage, lim.Relay, lim.Profile, lim.Viewshed, float64(lim.max())*srtmTileBytes/1e6, float64(srtmTileBytes)/1e6)
}
