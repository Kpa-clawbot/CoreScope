package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Distance measures links between nodes a packet certainly passed one after
// the other. One degree of latitude is 111.2 km.

func distNode(pk, name, role string, lat float64) string {
	return fmt.Sprintf(`INSERT INTO nodes (public_key, name, role, lat, lon) VALUES ('%s', '%s', '%s', %f, 4.0)`, pk, name, role, lat)
}

// distStore holds AQUA (0735bc..) at 50.0, BETA (99aabb..) at 50.1 and GAMMA
// (cc3344..) at 50.2 degrees north: links of 11.12 km.
func distStore(t *testing.T, rows [][3]interface{}, extraSQL ...string) *PacketStore {
	t.Helper()
	return topologyStoreWith(t, rows, append([]string{
		`UPDATE nodes SET lat = 50.0, lon = 4.0 WHERE name = 'AQUA'`,
		`UPDATE nodes SET lat = 50.1, lon = 4.0 WHERE name = 'BETA'`,
		distNode("cc33445566778899aabbccdd", "GAMMA", "Repeater", 50.2),
	}, extraSQL...)...)
}

func linkNames(d *DistanceAnalyticsResponse) string {
	var out []string
	for _, h := range d.TopHops {
		out = append(out, fmt.Sprintf("%s-%s x%d", h.FromName, h.ToName, h.ObsCount))
	}
	return strings.Join(out, ", ")
}

func TestDistanceCountsCertainFloodLinksOnly(t *testing.T) {
	s := distStore(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`},        // counts
		{2, 2, `["0735","cc33"]`},        // DIRECT: the remaining route
		{2, 9, `["0735","cc33"]`},        // TRACE: SNR bytes
		{1, 2, `["0735","ab11","cc33"]`}, // ab11 is shared by two repeaters
		{1, 2, `["cc33"]`},               // one node is no link
	}, insNodeA, insNodeB)
	d := s.computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "AQUA-BETA x1" {
		t.Errorf("links: %s, want AQUA-BETA x1", got)
	}
	if d.Summary.TotalHops != 1 || d.Summary.TotalPaths != 1 || d.Summary.UncertainPaths != 1 {
		t.Errorf("summary %+v, want 1 hop, 1 path, 1 uncertain", d.Summary)
	}
	if math.Abs(d.Summary.AvgDist-11.12) > 0.02 || d.Summary.MaxDist != d.Summary.AvgDist {
		t.Errorf("avg %v max %v, want 11.12", d.Summary.AvgDist, d.Summary.MaxDist)
	}
}

// A node without a position between two others leaves a gap: the outer two did
// not hear each other, and the length of the path is unknown.
func TestDistanceDoesNotBridgeNodeWithoutPosition(t *testing.T) {
	s := distStore(t, [][3]interface{}{
		{1, 2, `["0735","dd44","99aa","cc33"]`},
	}, `INSERT INTO nodes (public_key, name, role) VALUES ('dd44556677889900aabbccdd', 'NOGPS', 'Repeater')`)
	d := s.computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "BETA-GAMMA x1" {
		t.Errorf("links: %s, want BETA-GAMMA x1", got)
	}
	if len(d.TopPaths) != 0 {
		t.Errorf("top paths %+v, want none: its length is unknown", d.TopPaths)
	}
}

// A far link rests on a 3-byte prefix or on a signed advert: a 2-byte prefix
// can belong to a relay that never advertised here.
func TestDistanceFarLinkNeedsProof(t *testing.T) {
	far := distNode("ff66778899001122aabbccdd", "FAR", "Repeater", 51.5) // 156 km from BETA
	short := [3]interface{}{1, 2, `["99aa","ff66"]`}
	long := [3]interface{}{1, 2, `["99aabb","ff6677"]`}

	d := distStore(t, [][3]interface{}{short}, far).computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "" || d.Summary.UncertainPaths != 1 {
		t.Errorf("2-byte only: links %q, %d uncertain; want none and 1", got, d.Summary.UncertainPaths)
	}
	// The proof may come after the path that needs it.
	d = distStore(t, [][3]interface{}{short, long}, far).computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "BETA-FAR x2" || d.Summary.UncertainPaths != 0 {
		t.Errorf("with a 3-byte path: links %q, %d uncertain; want BETA-FAR x2 and 0", got, d.Summary.UncertainPaths)
	}
	// Beyond maxLinkKm a position is wrong, whatever the prefix.
	d = distStore(t, [][3]interface{}{long}, distNode("ff66778899001122aabbccdd", "FAR", "Repeater", 55)).computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "" || len(d.TopPaths) != 0 {
		t.Errorf("545 km: links %q, paths %+v; want none", got, d.TopPaths)
	}
}

// advertsFrom makes every stored packet's advert one of pubkey.
func advertsFrom(pubkey string) string {
	return `CREATE TRIGGER sender AFTER INSERT ON transmissions BEGIN
		UPDATE transmissions SET decoded_json = '{"pubKey":"` + pubkey + `"}' WHERE id = NEW.id; END`
}

// The sender of an advert is the first node of its path.
func TestDistanceStartsAtAdvertSender(t *testing.T) {
	const phone = "ee55667788990011aabbccdd"
	d := distStore(t, [][3]interface{}{{1, 4, `["99aa"]`}, {1, 4, `["99aa"]`}},
		distNode(phone, "PHONE", "Companion", 50.5), advertsFrom(phone)).computeAnalyticsDistance("", "")
	if got := linkNames(d); got != "PHONE-BETA x2" {
		t.Errorf("links: %s, want PHONE-BETA x2", got)
	}
	if st := d.CatStats["C↔R"]; st.Count != 2 || d.CatStats["R↔R"].Count != 0 {
		t.Errorf("C↔R %+v, R↔R %+v; want 2 and 0", st, d.CatStats["R↔R"])
	}
}

// An advert proves who sent it, not which relay its first hop was.
func TestDistanceFarLinkFromAdvertSenderNeedsProof(t *testing.T) {
	const phone = "ee55667788990011aabbccdd" // 156 km from BETA
	for path, want := range map[string]string{`["99aa"]`: "", `["99aabb"]`: "PHONE-BETA x1"} {
		d := distStore(t, [][3]interface{}{{1, 4, path}},
			distNode(phone, "PHONE", "Companion", 51.5), advertsFrom(phone)).computeAnalyticsDistance("", "")
		uncertain := 0
		if want == "" {
			uncertain = 1
		}
		if got := linkNames(d); got != want || d.Summary.UncertainPaths != uncertain {
			t.Errorf("%s: links %q, %d uncertain; want %q and %d", path, got, d.Summary.UncertainPaths, want, uncertain)
		}
	}
}

// A path that passes a node twice, or the sender of its own advert, names one
// of them wrongly.
func TestDistanceLeavesOutRevisits(t *testing.T) {
	const aqua = "0735bc"
	s := distStore(t, [][3]interface{}{{1, 2, `["0735","99aa","0735"]`}})
	if d := s.computeAnalyticsDistance("", ""); d.Summary.TotalHops != 0 || d.Summary.UncertainPaths != 1 {
		t.Errorf("node twice: %+v, want 0 hops, 1 uncertain", d.Summary)
	}
	var key string
	nodes, _ := s.getCachedNodesAndPM()
	for _, n := range nodes {
		if strings.HasPrefix(n.PublicKey, aqua) {
			key = n.PublicKey
		}
	}
	d := distStore(t, [][3]interface{}{{1, 4, `["99aa","0735"]`}}, advertsFrom(key)).computeAnalyticsDistance("", "")
	if d.Summary.TotalHops != 0 || d.Summary.UncertainPaths != 1 {
		t.Errorf("own advert: %+v, want 0 hops, 1 uncertain", d.Summary)
	}
}

// An area keeps the adverts sent from it.
func TestDistanceAreaKeepsItsOwnAdverts(t *testing.T) {
	const phone = "ee55667788990011aabbccdd"
	s := distStore(t, [][3]interface{}{{1, 4, `["99aa"]`}, {1, 2, `["0735","99aa"]`}},
		distNode(phone, "PHONE", "Companion", 50.5), advertsFrom(phone))
	s.config = &Config{Areas: map[string]AreaEntry{"IN": {}, "OUT": {}}}
	s.areaNodeCache = map[string]map[string]bool{"IN": {phone: true}, "OUT": {"cc33445566778899aabbccdd": true}}
	s.areaNodeCacheTimes = map[string]time.Time{"IN": time.Now(), "OUT": time.Now()}
	if got := linkNames(s.computeAnalyticsDistance("", "IN")); got != "PHONE-BETA x1" {
		t.Errorf("IN: %s, want PHONE-BETA x1", got)
	}
	if got := linkNames(s.computeAnalyticsDistance("", "OUT")); got != "" {
		t.Errorf("OUT: %s, want nothing", got)
	}
}

// A request must not keep ingest waiting for its whole scan (#1239): s.mu is
// let go between batches.
func TestDistanceLetsWritersIn(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	s := routeBenchStore(40000) // 20 batches
	start := time.Now()
	s.computeAnalyticsDistance("", "")
	scan := time.Since(start)

	var stop atomic.Bool
	var readers sync.WaitGroup
	for i := 0; i < 4; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for !stop.Load() {
				s.computeAnalyticsDistance("", "")
			}
		}()
	}
	time.Sleep(scan)
	const writes = 100
	start = time.Now()
	for i := 0; i < writes; i++ {
		s.mu.Lock()
		s.mu.Unlock() //nolint:staticcheck // only the wait counts
	}
	wait := time.Since(start) / writes
	stop.Store(true)
	readers.Wait()
	t.Logf("one scan takes %v, a writer waits %v on average", scan, wait)
	if wait > scan/2 {
		t.Errorf("a writer waits %v on average while a scan takes %v: s.mu is held for a whole scan", wait, scan)
	}
}

func TestDistanceStatistics(t *testing.T) {
	s := distStore(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`}, // 11.12 km
		{1, 2, `["99aa","0735"]`}, // the same link
		{1, 2, `["0735","99aa"]`},
		{1, 2, `["0735","cc33"]`},        // 22.24 km
		{1, 2, `["0735","99aa","cc33"]`}, // 11.12 + 11.12
	})
	d := s.computeAnalyticsDistance("", "")
	st := d.CatStats["R↔R"]
	if st.Count != 6 || st.Median != 11.12 || st.Min != 11.12 || st.Max != 22.24 || math.Abs(st.Avg-12.97) > 0.02 {
		t.Errorf("R↔R %+v, want 6 hops, median and min 11.12, max 22.24, avg 12.97", st)
	}
	if got := linkNames(d); got != "AQUA-GAMMA x1, BETA-GAMMA x1, AQUA-BETA x4" && got != "AQUA-GAMMA x1, AQUA-BETA x4, BETA-GAMMA x1" {
		t.Errorf("top hops: %s", got)
	}
	if h := d.DistHistogram; h == nil || h.Bins[0].Count != 5 || h.Bins[distHistBins-1].Count != 1 {
		t.Errorf("histogram %+v, want 5 in the first bin and 1 in the last", h)
	}
	if len(d.DistOverTime) != 1 || d.DistOverTime[0].Count != 6 || d.DistOverTime[0].Hour != "2026-01-01T00" {
		t.Errorf("over time %+v, want one hour with 6 hops", d.DistOverTime)
	}
	if len(d.TopPaths) != 5 || d.TopPaths[0].TotalDist != 22.24 || d.TopPaths[4].TotalDist != 11.12 {
		t.Errorf("top paths %+v, want 5, longest first", d.TopPaths)
	}
}

func TestDistanceKeepsTheLongestPaths(t *testing.T) {
	d := newDistanceTally(nil, nil)
	for _, km := range []float64{5, 30, 1, 20, 8, 3, 25, 2, 9, 7, 11, 4, 6, 10, 12, 13, 14, 15, 16, 17, 18, 19, 21, 22} {
		d.addRoute(km, nil, &StoreTx{})
	}
	if len(d.routes) != distTopN || d.routes[0].km != 30 || d.routes[distTopN-1].km != 5 {
		t.Errorf("%d routes from %v to %v km, want %d from 30 to 5", len(d.routes), d.routes[0].km, d.routes[len(d.routes)-1].km, distTopN)
	}
}

func TestDistanceRegionUsesItsOwnObservations(t *testing.T) {
	s := distStore(t, [][3]interface{}{{1, 2, `["0735","99aa"]`}},
		`INSERT INTO observers (id, name, iata) VALUES ('obs1', 'Obs1', 'BRU'), ('obs2', 'Obs2', 'AMS')`,
		`INSERT INTO observations (id, transmission_id, observer_id, observer_name, direction, snr, rssi, score, path_json, timestamp)
			VALUES (100, 1, 'obs2', 'Obs2', 'RX', 7, -60, 5, '["0735","cc33","99aa"]', '2026-01-01T00:01:00Z')`)
	if got := linkNames(s.GetAnalyticsDistance("BRU", "")); got != "AQUA-BETA x1" {
		t.Errorf("BRU: %s, want its own link AQUA-BETA", got)
	}
	if got := linkNames(s.GetAnalyticsDistance("AMS", "")); !strings.Contains(got, "AQUA-GAMMA") || strings.Contains(got, "AQUA-BETA") {
		t.Errorf("AMS: %s, want the links over GAMMA", got)
	}
}

func BenchmarkDistance(b *testing.B) {
	s := routeBenchStore(41000)
	rng := rand.New(rand.NewSource(2))
	for i := range s.nodeCache {
		n := &s.nodeCache[i]
		n.HasGPS, n.Lat, n.Lon = true, 50+rng.Float64(), 4+rng.Float64()
	}
	s.nodePM = buildPrefixMap(s.nodeCache)
	for _, region := range []string{"", "REG"} {
		b.Run("region="+region, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if d := s.computeAnalyticsDistance(region, ""); d.Summary.TotalPaths == 0 {
					b.Fatal("no paths")
				}
			}
		})
	}
}

// A blacklisted or hidden node is in no list; the cached response keeps it.
func TestDistanceHidesBlacklistedAndHiddenNodes(t *testing.T) {
	store := distStore(t, [][3]interface{}{
		{1, 2, `["0735","99aa"]`}, {1, 2, `["0735","cc33"]`}, {1, 2, `["99aa","0735","cc33"]`},
	})
	for _, tc := range []struct {
		cfg  *Config
		want string
	}{
		{&Config{}, "AQUA-GAMMA x2, AQUA-BETA x2"},
		{&Config{NodeBlacklist: []string{"99aabb001122334455667788"}}, "AQUA-GAMMA x2"},
		{&Config{HiddenNamePrefixes: []string{"GAM"}}, "AQUA-BETA x2"},
		{&Config{}, "AQUA-GAMMA x2, AQUA-BETA x2"},
	} {
		w := httptest.NewRecorder()
		(&Server{store: store, cfg: tc.cfg}).handleAnalyticsDistance(w, httptest.NewRequest("GET", "/api/analytics/distance", nil))
		var d DistanceAnalyticsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if got := strings.ReplaceAll(strings.ReplaceAll(linkNames(&d), "GAMMA-AQUA", "AQUA-GAMMA"), "BETA-AQUA", "AQUA-BETA"); got != tc.want {
			t.Errorf("links %s, want %s", got, tc.want)
		}
		if want := strings.Count(tc.want, ",")*2 + 1; len(d.TopPaths) != want {
			t.Errorf("%d paths, want %d with links %s", len(d.TopPaths), want, tc.want)
		}
	}
}
