package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// Dual-backend equivalence for the location privacy readers outside
// node_coords.go (those are in pg_node_coords_test.go): the companion fix
// layers (coverage, leaderboard, RF noise, gaps), the reported-node estimates
// and the tx rewrite feed. Every test runs with the fuzzer on, the same one
// for both backends, so both must serve the same cell centres, the same
// fuzzed estimate and the same redacted advert.

// pgLPKey is a 64-hex key starting with prefix.
func pgLPKey(prefix string) string { return prefix + strings.Repeat("0", 64-len(prefix)) }

var (
	pgLPNode = pgLPKey("c0ffee11223344556677") // the heard repeater, in nodes
	pgLPRxA  = pgLPKey("a1a1")                 // companion named by nodes
	pgLPRxB  = pgLPKey("b2b2")                 // companion named by client_observers
	pgLPRxC  = pgLPKey("c3c3")                 // companion without a name
)

// pgLPFull holds every fixture fix around 51 N, 3.7 E.
var pgLPFull = bbox{MinLat: 50.9, MinLon: 3.3, MaxLat: 51.5, MaxLon: 4.1}

const pgLPNodeLat, pgLPNodeLon = 51.2, 3.7

type pgLPRx struct {
	rx, heard string
	snr, rssi any
	lat, lon  float64
	age       time.Duration
}

// pgLPReceptions: receptions of pgLPNode under its full key and its 8-byte
// prefix, a short path hash, a NULL snr, two companions at one fix, a row
// older than the window, one far outside the bbox and one in the southern
// hemisphere whose |lat| is the largest (leaderboardRes reads MAX(ABS(lat))).
var pgLPReceptions = []pgLPRx{
	{pgLPRxA, pgLPNode, 6.5, -90, 51.05, 3.72, 1 * time.Hour},
	{pgLPRxA, pgLPNode[:16], -3.0, nil, 51.051, 3.721, 2 * time.Hour},
	{pgLPRxB, pgLPNode, nil, nil, 51.10, 3.60, 3 * time.Hour},
	{pgLPRxB, "aabbcc", 2.0, -100, 51.20, 3.50, 4 * time.Hour},
	{pgLPRxC, pgLPNode, 9.25, -80, 51.30, 3.90, 5 * time.Hour}, // pgLPEdgeFix
	{pgLPRxA, pgLPNode, 1.0, -95, 51.31, 3.91, 40 * 24 * time.Hour},
	{pgLPRxC, pgLPNode[:16], 4.0, -85, 48.0, 11.0, 6 * time.Hour},
	{pgLPRxC, "ddeeff", 0.5, -99, -64.0, -58.0, 7 * time.Hour},
	{pgLPRxB, pgLPNode, 7.0, -70, 51.05, 3.72, 30 * time.Hour},
}

const pgLPEdgeFix = 4 // index into pgLPReceptions

type pgLPSample struct {
	rx         string
	lat, lon   float64
	stationary int
	noise      any
	age        time.Duration
}

// pgLPSamples: moving samples where something was heard, moving samples
// where nothing was (gaps), a parked one, one without a noise floor (track
// only), one older than the window and one outside the bbox.
var pgLPSamples = []pgLPSample{
	{pgLPRxA, 51.05, 3.72, 0, -110, 1 * time.Hour},
	{pgLPRxA, 51.0505, 3.7205, 0, -104, 2 * time.Hour},
	{pgLPRxA, 51.15, 3.80, 0, -98, 3 * time.Hour},
	{pgLPRxB, 51.10, 3.60, 1, -90, 4 * time.Hour},
	{pgLPRxB, 51.25, 3.55, 0, nil, 5 * time.Hour},
	{pgLPRxA, 51.35, 3.45, 0, -100, 40 * 24 * time.Hour},
	{pgLPRxC, 48.0, 11.0, 0, -120, 6 * time.Hour},
}

func seedPgLPCoverage(t *testing.T, d *dualDB) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	at := func(age time.Duration) string { return pgqISO(now.Add(-age)) }
	for _, n := range [][]any{
		{pgLPNode, "Heard Repeater", "repeater", pgLPNodeLat, pgLPNodeLon},
		{pgLPRxA, "Comp A", "companion", nil, nil},
	} {
		d.exec(t, `INSERT INTO nodes (public_key, name, role, lat, lon, last_seen, first_seen, advert_count) VALUES (?,?,?,?,?,?,?,1)`,
			append(n, at(time.Hour), at(100*time.Hour))...)
	}
	d.exec(t, `INSERT INTO client_observers (pubkey, name, last_seen) VALUES (?,?,?), (?,?,?)`,
		pgLPRxA, "ignored: nodes names it", at(time.Hour), pgLPRxB, "Comp B", at(time.Hour))
	for i, r := range pgLPReceptions {
		d.exec(t, `INSERT INTO client_receptions (id, rx_pubkey, heard_key, heard_keylen, rssi, snr, lat, lon, rx_at, ingested_at, src)
			VALUES (?,?,?,?,?,?,?,?,?,?,'discover')`,
			i+1, r.rx, r.heard, len(r.heard)/2, r.rssi, r.snr, r.lat, r.lon, at(r.age), at(r.age))
	}
	for i, s := range pgLPSamples {
		d.exec(t, `INSERT INTO client_rf_samples (id, rx_pubkey, sampled_at, ingested_at, lat, lon, stationary, uptime_secs, noise_floor)
			VALUES (?,?,?,?,?,?,?,1,?)`,
			i+1, s.rx, at(s.age), at(s.age), s.lat, s.lon, s.stationary, s.noise)
	}
}

// pgLPServers returns a coverage server per backend, all with the fuzzer f.
func pgLPServers(d *dualDB, f *locationFuzzer) func(*DB) *Server {
	cfg := &Config{
		ClientRxCoverage: &ClientRxCoverageConfig{Enabled: true},
		ClientRfSamples:  &ClientRfSamplesConfig{Enabled: true},
	}
	cfg.setLocationFuzzer(f)
	srvs := map[*DB]*Server{d.sqlite: {db: d.sqlite, cfg: cfg}, d.pg: {db: d.pg, cfg: cfg}}
	return func(db *DB) *Server { return srvs[db] }
}

func sortCoverageRows(rows []coverageRow) []coverageRow {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.RxAt != b.RxAt {
			return a.RxAt < b.RxAt
		}
		if a.HeardKey != b.HeardKey {
			return a.HeardKey < b.HeardKey
		}
		if a.Lat != b.Lat {
			return a.Lat < b.Lat
		}
		return a.Lon < b.Lon
	})
	return rows
}

// pgLPBinned fails unless every (lat, lon) is the privacy cell centre of a
// fixture fix and none is a fixture fix itself.
func pgLPBinned(t *testing.T, name string, grid *fixGrid, fixes, got [][2]float64) {
	t.Helper()
	raw, centres := map[[2]float64]bool{}, map[[2]float64]bool{}
	for _, f := range fixes {
		raw[f] = true
		cLat, cLon := grid.centre(f[0], f[1])
		centres[[2]float64{cLat, cLon}] = true
	}
	for _, g := range got {
		if raw[g] {
			t.Fatalf("%s served the raw fix %v", name, g)
		}
		if !centres[g] {
			t.Fatalf("%s served %v, not a privacy cell centre", name, g)
		}
	}
}

func TestPgLocationPrivacyCoverage(t *testing.T) {
	d := newDualTestDB(t)
	seedPgLPCoverage(t, d)
	fuzz := cellTestFuzzer(t, cellTestRadiusM)
	grid := fixGridFor(fuzz)
	srv := pgLPServers(d, fuzz)
	since := pgqISO(time.Now().UTC().AddDate(0, 0, -7))

	var rxFixes, sampleFixes [][2]float64
	for _, r := range pgLPReceptions {
		rxFixes = append(rxFixes, [2]float64{r.lat, r.lon})
	}
	for _, s := range pgLPSamples {
		sampleFixes = append(sampleFixes, [2]float64{s.lat, s.lon})
	}
	covPos := func(rows []coverageRow) [][2]float64 {
		out := make([][2]float64, len(rows))
		for i, r := range rows {
			out[i] = [2]float64{r.Lat, r.Lon}
		}
		return out
	}
	// wantRx counts the fixture receptions within 7 days that keep(r) and
	// whose cell centre lies in b.
	wantRx := func(b bbox, keep func(pgLPRx) bool) int {
		n := 0
		for _, r := range pgLPReceptions {
			cLat, cLon := grid.centre(r.lat, r.lon)
			if r.age < 7*24*time.Hour && keep(r) && b.contains(cLat, cLon) {
				n++
			}
		}
		return n
	}
	ofNode := func(r pgLPRx) bool { return strings.HasPrefix(pgLPNode, r.heard) && len(r.heard) >= 16 }
	anyRx := func(pgLPRx) bool { return true }

	// A bbox whose northern bound runs between the edge fix and its cell
	// centre: the SQL bbox on the stored fix and the bbox on the centre then
	// disagree about that row, and the centre must decide on both backends.
	edge := pgLPReceptions[pgLPEdgeFix]
	edgeCLat, edgeCLon := grid.centre(edge.lat, edge.lon)
	if edgeCLat == edge.lat {
		t.Fatal("fixture: the edge fix lies on its cell centre latitude")
	}
	edgeBox := pgLPFull
	edgeBox.MaxLat = (edge.lat + edgeCLat) / 2
	if edgeBox.contains(edge.lat, edge.lon) == edgeBox.contains(edgeCLat, edgeCLon) {
		t.Fatalf("fixture: edge bbox %+v does not split fix and centre", edgeBox)
	}
	hasEdge := func(rows []coverageRow) bool {
		for _, r := range rows {
			if r.Lat == edgeCLat && r.Lon == edgeCLon {
				return true
			}
		}
		return false
	}

	t.Run("queryCoverageRows", func(t *testing.T) {
		keys := same(t, d, "certainHeardKeys", false, func(db *DB) ([]string, error) {
			return srv(db).certainHeardKeys(strings.ToUpper(pgLPNode)), nil
		})
		if fmt.Sprint(keys) != fmt.Sprint([]string{pgLPNode, pgLPNode[:16]}) {
			t.Fatalf("certainHeardKeys: %v", keys)
		}
		for _, tc := range []struct {
			name  string
			since string
			b     bbox
			want  int
		}{
			{"7 days", since, pgLPFull, wantRx(pgLPFull, ofNode)},
			{"all time", "", pgLPFull, wantRx(pgLPFull, ofNode) + 1},
			{"edge bbox", since, edgeBox, wantRx(edgeBox, ofNode)},
		} {
			rows := same(t, d, "queryCoverageRows "+tc.name, false, func(db *DB) ([]coverageRow, error) {
				r, err := srv(db).queryCoverageRows(keys, tc.since, tc.b)
				return sortCoverageRows(r), err
			})
			if len(rows) != tc.want {
				t.Fatalf("queryCoverageRows %s: %d rows, want %d", tc.name, len(rows), tc.want)
			}
			pgLPBinned(t, "queryCoverageRows "+tc.name, grid, rxFixes, covPos(rows))
			if tc.name == "edge bbox" && hasEdge(rows) != edgeBox.contains(edgeCLat, edgeCLon) {
				t.Fatalf("queryCoverageRows edge bbox: the stored fix decided, not the cell centre: %+v", rows)
			}
		}
		stats := same(t, d, "mobileRxStats", false, func(db *DB) ([2]int, error) {
			n, c := srv(db).mobileRxStats(keys, since)
			return [2]int{n, c}, nil
		})
		if stats != [2]int{6, 3} {
			t.Fatalf("mobileRxStats: %v, want 6 receptions by 3 companions", stats)
		}
	})

	t.Run("mobileReceptionsSummary", func(t *testing.T) {
		nodeLat, nodeLon := pgLPNodeLat, pgLPNodeLon
		sum := same(t, d, "mobileReceptionsSummary", false, func(db *DB) (*MobileReceptionsSummary, error) {
			return srv(db).mobileReceptionsSummary(pgLPNode, since, &nodeLat, &nodeLon), nil
		})
		wantKm, rawKm := 0.0, 0.0
		for _, r := range pgLPReceptions {
			if r.age < 7*24*time.Hour && ofNode(r) {
				cLat, cLon := grid.centre(r.lat, r.lon)
				wantKm = max(wantKm, haversineKm(nodeLat, nodeLon, cLat, cLon))
				rawKm = max(rawKm, haversineKm(nodeLat, nodeLon, r.lat, r.lon))
			}
		}
		if sum.Receptions != 6 || sum.Receivers != 3 || sum.MedianSNR == nil || *sum.MedianSNR != 6.5 {
			t.Fatalf("mobileReceptionsSummary: %+v, median %v", sum, sum.MedianSNR)
		}
		if sum.MaxDistanceKm == nil || *sum.MaxDistanceKm != wantKm || wantKm == rawKm {
			t.Fatalf("mobileReceptionsSummary distance %v, want %v to the cell centre (%v to the fix)", sum.MaxDistanceKm, wantKm, rawKm)
		}
		if none := same(t, d, "mobileReceptionsSummary of an unheard node", true, func(db *DB) (*MobileReceptionsSummary, error) {
			return srv(db).mobileReceptionsSummary(pgLPRxC, since, nil, nil), nil
		}); none != nil {
			t.Fatalf("mobileReceptionsSummary of an unheard node: %+v", none)
		}
	})

	t.Run("queryCoverageFiltered", func(t *testing.T) {
		for _, tc := range []struct {
			name, node, rx string
			rxIn           []string
			days           int
			b              bbox
			want           int
		}{
			{"all", "", "", nil, 7, pgLPFull, wantRx(pgLPFull, anyRx)},
			{"all time", "", "", nil, 0, pgLPFull, wantRx(pgLPFull, anyRx) + 1},
			{"edge bbox", "", "", nil, 7, edgeBox, wantRx(edgeBox, anyRx)},
			{"node", pgLPNode, "", nil, 7, pgLPFull, wantRx(pgLPFull, ofNode)},
			{"rx", "", strings.ToUpper(pgLPRxB), nil, 7, pgLPFull, wantRx(pgLPFull, func(r pgLPRx) bool { return r.rx == pgLPRxB })},
			{"rxIn", "", "", []string{pgLPRxA, pgLPRxC}, 7, pgLPFull, wantRx(pgLPFull, func(r pgLPRx) bool { return r.rx != pgLPRxB })},
			{"node and rxIn", pgLPNode, "", []string{pgLPRxA}, 7, pgLPFull, wantRx(pgLPFull, func(r pgLPRx) bool { return ofNode(r) && r.rx == pgLPRxA })},
			{"world", "", "", nil, 7, bbox{MinLat: -90, MinLon: -180, MaxLat: 90, MaxLon: 180}, 8},
		} {
			rows := same(t, d, "queryCoverageFiltered "+tc.name, false, func(db *DB) ([]coverageRow, error) {
				r, err := srv(db).queryCoverageFiltered(tc.node, tc.rx, tc.rxIn, tc.days, tc.b)
				return sortCoverageRows(r), err
			})
			if len(rows) != tc.want {
				t.Fatalf("queryCoverageFiltered %s: %d rows, want %d", tc.name, len(rows), tc.want)
			}
			pgLPBinned(t, "queryCoverageFiltered "+tc.name, grid, rxFixes, covPos(rows))
			if tc.name == "edge bbox" && hasEdge(rows) != edgeBox.contains(edgeCLat, edgeCLon) {
				t.Fatalf("queryCoverageFiltered edge bbox: the stored fix decided, not the cell centre: %+v", rows)
			}
		}
	})

	t.Run("rxLeaderboard", func(t *testing.T) {
		res := same(t, d, "leaderboardRes", false, func(db *DB) (int, error) {
			return srv(db).leaderboardRes(context.Background(), grid, since)
		})
		// The poleward fix is the southern one, so only MAX(ABS(lat)) finds it.
		want, north := maxHexResForRadius(cellTestRadiusM, 64.0+grid.h), maxHexResForRadius(cellTestRadiusM, 51.30+grid.h)
		if res != want || want >= north || north >= leaderboardHexRes {
			t.Fatalf("leaderboardRes %d, want %d (coarser than %d for the northern fixes, %d with privacy off)", res, want, north, leaderboardHexRes)
		}
		board := same(t, d, "rxLeaderboard", false, func(db *DB) ([]LeaderObserver, error) {
			return srv(db).rxLeaderboard(context.Background(), 7, 20)
		})
		got := map[string]LeaderObserver{}
		for _, o := range board {
			got[o.Pubkey] = o
		}
		if len(board) != 3 || got[pgLPRxA].Name != "Comp A" || got[pgLPRxB].Name != "Comp B" || got[pgLPRxC].Name != "" {
			t.Fatalf("rxLeaderboard names: %+v", board)
		}
		// A and B share the cell of the fix both stood at: B's three cells
		// score 0.5 + 1 + 1, C's three are its own.
		if a, b, c := got[pgLPRxA], got[pgLPRxB], got[pgLPRxC]; a.Receptions != 2 || a.Cells != 1 || a.Score != 0.5 ||
			b.Receptions != 3 || b.Cells != 3 || b.Score != 2.5 || c.Receptions != 3 || c.Cells != 3 || c.Score != 3 ||
			a.Nodes != 1 || c.Nodes != 1 || board[0].Pubkey != pgLPRxC {
			t.Fatalf("rxLeaderboard: %+v", board)
		}
	})

	t.Run("rfNoise", func(t *testing.T) {
		sorted := func(rows []rfNoiseRow) []rfNoiseRow {
			sort.Slice(rows, func(i, j int) bool {
				a, b := rows[i], rows[j]
				if a.Lat != b.Lat {
					return a.Lat < b.Lat
				}
				if a.Lon != b.Lon {
					return a.Lon < b.Lon
				}
				return a.NoiseFloor < b.NoiseFloor
			})
			return rows
		}
		for _, tc := range []struct {
			name, rx string
			rxIn     []string
			days     int
			want     int
		}{
			{"all", "", nil, 7, 4},
			{"all time", "", nil, 0, 5},
			{"rx", strings.ToUpper(pgLPRxB), nil, 7, 1},
			{"rxIn", "", []string{pgLPRxA}, 7, 3},
		} {
			rows := same(t, d, "queryRfNoiseRows "+tc.name, false, func(db *DB) ([]rfNoiseRow, error) {
				r, err := srv(db).queryRfNoiseRows(tc.rx, tc.rxIn, tc.days, pgLPFull)
				return sorted(r), err
			})
			if len(rows) != tc.want {
				t.Fatalf("queryRfNoiseRows %s: %d rows, want %d", tc.name, len(rows), tc.want)
			}
			pos := make([][2]float64, len(rows))
			for i, r := range rows {
				pos[i] = [2]float64{r.Lat, r.Lon}
			}
			pgLPBinned(t, "queryRfNoiseRows "+tc.name, grid, sampleFixes, pos)
		}
		fc := same(t, d, "aggregateRfNoise", false, func(db *DB) (RfNoiseFeatureCollection, error) {
			s := srv(db)
			rows, err := s.queryRfNoiseRows("", nil, 7, pgLPFull)
			return aggregateRfNoise(rows, s.coverageHexRes(14, pgLPFull)), err
		})
		// The parked sample is dropped; the two at one spot share a cell.
		if len(fc.Features) != 2 {
			t.Fatalf("aggregateRfNoise: %d cells, want 2: %+v", len(fc.Features), fc.Features)
		}
	})

	t.Run("gaps", func(t *testing.T) {
		track := same(t, d, "queryTrackPoints", false, func(db *DB) ([]trackPoint, error) {
			p, err := srv(db).queryTrackPoints("", 7, pgLPFull)
			sort.Slice(p, func(i, j int) bool { return p[i].Lat < p[j].Lat || (p[i].Lat == p[j].Lat && p[i].Lon < p[j].Lon) })
			return p, err
		})
		if len(track) != 4 { // moving, in the window and the bbox; with or without a noise floor
			t.Fatalf("queryTrackPoints: %d points, want 4", len(track))
		}
		pos := make([][2]float64, len(track))
		for i, p := range track {
			pos[i] = [2]float64{p.Lat, p.Lon}
		}
		pgLPBinned(t, "queryTrackPoints", grid, sampleFixes, pos)
		if one := same(t, d, "queryTrackPoints rx", false, func(db *DB) ([]trackPoint, error) {
			return srv(db).queryTrackPoints(strings.ToUpper(pgLPRxB), 7, pgLPFull)
		}); len(one) != 1 {
			t.Fatalf("queryTrackPoints rx: %d points, want 1", len(one))
		}

		type gapsOut struct {
			Res       int
			Gaps      []CoverageGap
			Truncated bool
		}
		gaps := same(t, d, "aggregateGaps", false, func(db *DB) (gapsOut, error) {
			s := srv(db)
			tr, err := s.queryTrackPoints("", 7, pgLPFull)
			if err != nil {
				return gapsOut{}, err
			}
			rows, err := s.queryCoverageFiltered("", "", nil, 7, pgLPFull)
			res := s.coverageHexRes(14, pgLPFull)
			g, trunc := aggregateGaps(tr, rows, res)
			return gapsOut{res, g, trunc}, err
		})
		// Zoom 14 is finer than the radius allows; the two samples where
		// nothing was heard are the gaps.
		if gaps.Res >= 14 || len(gaps.Gaps) != 2 {
			t.Fatalf("aggregateGaps: res %d, %d gaps, want res < 14 and 2 gaps: %+v", gaps.Res, len(gaps.Gaps), gaps.Gaps)
		}

		// The endpoint as served, coverage cells and gaps together.
		body := same(t, d, "GET /api/rx-coverage?gaps=1", false, func(db *DB) (string, error) {
			rr := serveCoverage(srv(db), "/api/rx-coverage?bbox=50.9,3.3,51.5,4.1&z=14&days=7&gaps=1")
			if rr.Code != 200 {
				return "", fmt.Errorf("status %d: %s", rr.Code, rr.Body.String())
			}
			return rr.Body.String(), nil
		})
		for _, part := range []string{`"gaps":[{`, `"name":"Heard Repeater"`, `"cell":"`} {
			if !strings.Contains(body, part) {
				t.Fatalf("rx-coverage body lacks %s: %s", part, body)
			}
		}
	})
}

func TestPgLocationPrivacyReportedNodes(t *testing.T) {
	d := newDualTestDB(t)
	fuzz := cellTestFuzzer(t, cellTestRadiusM)
	now := time.Now().UTC().Truncate(time.Second)
	at := func(age time.Duration) string { return pgqISO(now.Add(-age)) }
	var (
		spread = pgLPKey("7e57aa0011223344") // heard at four spots: an estimate
		single = pgLPKey("51de000011223344") // heard at one spot: none
		known  = pgLPKey("ad7e000011223344") // has an advert: not listed
		rx1    = pgLPKey("a1a1")
		rx2    = pgLPKey("b2b2")
	)
	d.exec(t, `INSERT INTO nodes (public_key, name, role, last_seen, first_seen, advert_count) VALUES (?, 'Known', 'repeater', ?, ?, 1)`,
		known, at(time.Hour), at(100*time.Hour))
	for i, c := range []struct {
		target, rx, name string
		age              time.Duration
	}{
		{spread, rx1, "Spread old", 4 * time.Hour},
		{spread, rx2, "Spread", 2 * time.Hour},
		{single, rx1, "Single", 3 * time.Hour},
		{known, rx1, "Known reported", time.Hour},
	} {
		d.exec(t, `INSERT INTO client_node_names (id, target, rx_pubkey, observed_at, ingested_at, name) VALUES (?,?,?,?,?,?)`,
			i+1, c.target, c.rx, at(c.age), at(c.age), c.name)
	}
	type rxRow struct {
		rx, heard, src string
		lat, lon       float64
		snr            any
		age            time.Duration
	}
	rxRows := []rxRow{
		{rx1, spread, "discover", 51.00, 3.70, 5.0, 5 * time.Hour},
		{rx1, spread, "discover", 51.01, 3.70, -2.0, 4 * time.Hour},
		{rx2, spread, "discover", 51.00, 3.72, nil, 3 * time.Hour},
		{rx2, spread[:16], "advert", 51.012, 3.722, 8.0, 2 * time.Hour},
		{rx2, spread, "geo", 52.0, 5.0, 9.0, 6 * time.Hour}, // placed, not heard: no point
		{rx1, single, "discover", 51.50, 4.00, 3.0, 2 * time.Hour},
		{rx1, known, "discover", 51.60, 4.10, 3.0, 2 * time.Hour},
	}
	var pts []rxPoint
	for i, r := range rxRows {
		d.exec(t, `INSERT INTO client_receptions (id, rx_pubkey, heard_key, heard_keylen, snr, lat, lon, rx_at, ingested_at, src)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			i+1, r.rx, r.heard, len(r.heard)/2, r.snr, r.lat, r.lon, at(r.age), at(r.age), r.src)
		if strings.HasPrefix(spread, r.heard) && r.src != "geo" {
			p := rxPoint{Lat: r.lat, Lon: r.lon}
			if v, ok := r.snr.(float64); ok {
				p.SNR = &v
			}
			pts = append(pts, p)
		}
	}

	srv := pgLPServers(d, fuzz)
	resp := same(t, d, "computeReportedNodes", false, func(db *DB) (*ReportedNodesResponse, error) {
		return srv(db).computeReportedNodes()
	})
	if len(resp.Nodes) != 2 || resp.Nodes[0].Pubkey != spread || resp.Nodes[1].Pubkey != single {
		t.Fatalf("computeReportedNodes: %+v", resp.Nodes)
	}
	n := resp.Nodes[0]
	if n.Name != "Spread" || n.Reporters != 2 || n.Receptions != 4 || n.Spots != 4 || n.FirstHeard != at(5*time.Hour) || n.LastHeard != at(2*time.Hour) {
		t.Fatalf("computeReportedNodes spread node: %+v", n)
	}
	exact, _ := estimatePosition(pts)
	if exact == nil || n.Estimate == nil {
		t.Fatalf("computeReportedNodes: estimate %+v, exact %+v", n.Estimate, exact)
	}
	wLat, wLon, ok := fuzz.FuzzEstimate(spread, exact.Lat, exact.Lon)
	if !ok || (wLat == exact.Lat && wLon == exact.Lon) {
		t.Fatalf("fixture: FuzzEstimate(%v, %v) = %v, %v, %v", exact.Lat, exact.Lon, wLat, wLon, ok)
	}
	if e := *n.Estimate; e.Lat != wLat || e.Lon != wLon || e.RadiusM != exact.RadiusM+cellTestRadiusM {
		t.Fatalf("computeReportedNodes estimate %+v, want the fuzzed (%v, %v) radius %v; exact is %+v", e, wLat, wLon, exact.RadiusM+cellTestRadiusM, *exact)
	}
	if s := resp.Nodes[1]; s.Receptions != 1 || s.Spots != 1 || s.Estimate != nil {
		t.Fatalf("computeReportedNodes single-spot node: %+v", s)
	}
}

func TestPgLocationPrivacyTxRewriteFeed(t *testing.T) {
	d := newDualTestDB(t)
	fuzz := cellTestFuzzer(t, cellTestRadiusM)
	d.sqlite.setLocationFuzzer(fuzz)
	d.pg.setLocationFuzzer(fuzz)
	t.Cleanup(func() {
		d.sqlite.setLocationFuzzer(nil)
		d.pg.setLocationFuzzer(nil)
	})

	// tx 1: an advert without a location, whose rewrite carries one.
	// tx 2: a located advert, hidden from the load on.
	// tx 3: a channel message, which a rewrite must leave whole.
	plainRaw, plainDec := redactTestAdvert(t, RouteFlood, nil, 0x41, []byte{0xAB, 0xCD}, 0x82, 0, 0, "Rpt")
	_, revealDec := redactTestAdvert(t, RouteFlood, nil, 0x41, []byte{0xAB, 0xCD}, 0x92, 48.137154, 11.576124, "Rpt")
	locRaw, locDec := redactTestAdvert(t, RouteFlood, nil, 0x41, []byte{0xAB, 0xCD}, 0x92, 48.137154, 11.576124, "Loc")
	const msgRaw = "1500AABBCCDD"
	if strings.Contains(plainDec, `"lat"`) || !strings.Contains(revealDec, `"lat"`) || !strings.Contains(locDec, `"lat"`) {
		t.Fatalf("fixture adverts: plain %s, reveal %s, located %s", plainDec, revealDec, locDec)
	}
	first := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, tx := range []struct {
		id       int
		ptype    int
		raw, dec string
	}{
		{1, PayloadADVERT, plainRaw, plainDec},
		{2, PayloadADVERT, locRaw, locDec},
		{3, PayloadGRP_TXT, msgRaw, `{"type":"GRP_TXT"}`},
	} {
		d.exec(t, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json, last_seen)
			VALUES (?, ?, ?, ?, 1, ?, 1, ?, ?)`,
			tx.id, tx.raw, fmt.Sprintf("lphash%04d", tx.id), first.Format("2006-01-02T15:04:05.000Z"), tx.ptype, tx.dec, first.Unix())
	}

	type txState struct {
		Loaded      bool
		RawHex      string
		DecodedJSON string
		Hidden      bool
		Head        string
		Bytes       int
	}
	stores := map[*DB]*PacketStore{}
	states := func(db *DB) map[int]txState {
		s := stores[db]
		s.mu.RLock()
		defer s.mu.RUnlock()
		out := map[int]txState{}
		for id := 1; id <= 3; id++ {
			tx := s.byTxID[id]
			if tx == nil {
				out[id] = txState{}
				continue
			}
			out[id] = txState{true, tx.RawHex, tx.DecodedJSON, tx.hidden != nil, tx.frameHead(), tx.frameBytes()}
		}
		return out
	}
	loaded := same(t, d, "Load", false, func(db *DB) (map[int]txState, error) {
		stores[db] = NewPacketStore(db, &PacketStoreConfig{})
		err := stores[db].Load()
		return states(db), err
	})
	if tx := loaded[1]; !tx.Loaded || tx.Hidden || tx.RawHex != plainRaw || tx.DecodedJSON != plainDec {
		t.Fatalf("Load: the advert without a location must be held whole: %+v", tx)
	}
	if tx := loaded[2]; !tx.Loaded || !tx.Hidden || tx.RawHex != "" || strings.Contains(tx.DecodedJSON, `"lat"`) || tx.Bytes != len(locRaw)/2 {
		t.Fatalf("Load: the located advert must be held redacted: %+v", tx)
	}
	if tx := loaded[3]; !tx.Loaded || tx.Hidden || tx.RawHex != msgRaw {
		t.Fatalf("Load: channel message: %+v", tx)
	}

	rename := func(dec, from, to string) string {
		out := strings.Replace(dec, `"name":"`+from+`"`, `"name":"`+to+`"`, 1)
		if out == dec {
			t.Fatalf("fixture: no name %q in %s", from, dec)
		}
		return out
	}
	d.exec(t, `UPDATE transmissions SET decoded_json = ? WHERE id = 1`, rename(revealDec, "Rpt", "Rpt2"))
	d.exec(t, `UPDATE transmissions SET decoded_json = ? WHERE id = 2`, rename(locDec, "Loc", "Loc2"))
	d.exec(t, `UPDATE transmissions SET decoded_json = ? WHERE id = 3`, `{"type":"GRP_TXT","text":"rewritten"}`)
	d.exec(t, `INSERT INTO tx_rewrite_feed (tx_id, created_at) VALUES (1, ?), (2, ?), (3, ?)`, first.Unix(), first.Unix(), first.Unix())

	after := same(t, d, "pollTxRewrites", false, func(db *DB) (map[int]txState, error) {
		err := stores[db].pollTxRewrites(500)
		return states(db), err
	})
	for db, name := range map[*DB]string{d.sqlite: "sqlite", d.pg: "postgres"} {
		// The ticket's contract, read from each store itself.
		if tx := stores[db].byTxID[1]; tx.RawHex != "" || tx.hidden == nil {
			t.Fatalf("%s: a rewrite revealing a location left RawHex %q, hidden %v", name, tx.RawHex, tx.hidden)
		}
		if cur := stores[db].txRewriteCursor; cur != 3 {
			t.Fatalf("%s: rewrite cursor %d, want 3", name, cur)
		}
	}
	if tx := after[1]; !strings.Contains(tx.DecodedJSON, "Rpt2") || strings.Contains(tx.DecodedJSON, `"lat"`) ||
		strings.Contains(tx.DecodedJSON, `"lon"`) || tx.Bytes != len(plainRaw)/2 || tx.Head == "" || !strings.HasPrefix(plainRaw, tx.Head) {
		t.Fatalf("pollTxRewrites: revealed advert: %+v", tx)
	}
	if tx := after[2]; !tx.Hidden || tx.RawHex != "" || !strings.Contains(tx.DecodedJSON, "Loc2") || strings.Contains(tx.DecodedJSON, `"lat"`) {
		t.Fatalf("pollTxRewrites: located advert: %+v", tx)
	}
	if tx := after[3]; tx.Hidden || tx.RawHex != msgRaw || !strings.Contains(tx.DecodedJSON, "rewritten") {
		t.Fatalf("pollTxRewrites: channel message: %+v", tx)
	}
}
