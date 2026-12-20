package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// Coverage for the direct-RF attribution rule behind the node detail
// "Heard By" card.
//
// The card used to credit every observer that saw traffic *involving* a
// node — originated by it, addressed to it, or relayed through it — and
// printed an SNR/RSSI next to each. Those signal numbers belong to
// whichever node last transmitted the copy the observer received, not to
// the node the row names.
//
// The rule these tests pin, derived from the firmware:
//
//   - Only flood routes carry a travelled path. For ROUTE_TYPE_DIRECT the
//     forwarder removes itself from the front before retransmitting
//     (firmware Mesh.cpp:103 removeSelfFromPath), so path_json is the
//     REMAINING route and says nothing about who was heard.
//   - On a flood, the last hop is the node the observer heard on air
//     (firmware Mesh.cpp:349 — a repeater appends its own hash before
//     retransmitting).
//   - An empty flood path means the originator was heard directly. Only
//     ADVERTs carry the originator's pubkey in the clear.
//   - An ambiguous hop prefix credits nobody. Same gate as
//     resolvePathForObs: under-attribute rather than guess.
//
// Fixture pubkeys are lowercase hex placeholders only (AGENTS.md PII rule).

// directHeardNodes are three repeaters, two of which collide on the 1-byte
// prefix "a4" — the shape that produced the original report, where a 433 MHz
// repeater was credited with 868 MHz traffic it could not have relayed.
var directHeardNodes = []nodeInfo{
	{PublicKey: "a433ec0000000000000000000000000000000000000000000000000000000001", Role: "repeater", Name: "collideA"},
	{PublicKey: "a4ef4b0000000000000000000000000000000000000000000000000000000002", Role: "repeater", Name: "collideB"},
	{PublicKey: "bb11220000000000000000000000000000000000000000000000000000000003", Role: "repeater", Name: "unique"},
}

const (
	dhCollideA = "a433ec0000000000000000000000000000000000000000000000000000000001"
	dhUnique   = "bb11220000000000000000000000000000000000000000000000000000000003"
)

func dhRoute(rt int) *int { return &rt }

func dhTx(routeType int, payloadType int, decoded string) *StoreTx {
	return &StoreTx{
		RouteType:   dhRoute(routeType),
		PayloadType: dhRoute(payloadType),
		DecodedJSON: decoded,
	}
}

func TestLastPathHop(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty array", "[]", ""},
		{"empty string", "", ""},
		{"single hop", `["A4"]`, "A4"},
		{"two hops", `["A4","F1"]`, "F1"},
		{"two-byte hops", `["A433","1403"]`, "1403"},
		{"long path", `["66","E8","EA","DE","7C","CA"]`, "CA"},
		{"unterminated", `["A4`, ""},
		{"not json", "garbage", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lastPathHop(tc.in); got != tc.want {
				t.Fatalf("lastPathHop(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDirectHeardNode(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	advert := `{"type":"ADVERT","pubKey":"` + dhUnique + `"}`

	cases := []struct {
		name     string
		tx       *StoreTx
		pathJSON string
		want     string
	}{
		{
			name:     "flood, unique two-byte last hop, credits that node",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `["A433","BB11"]`,
			want:     dhUnique,
		},
		{
			name:     "transport flood counts as flood",
			tx:       dhTx(RouteTransportFlood, PayloadTXT_MSG, ""),
			pathJSON: `["BB11"]`,
			want:     dhUnique,
		},
		{
			name:     "flood, node is an earlier hop, not the last one, credits nobody here",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `["BB11","A433"]`,
			want:     dhCollideA,
		},
		{
			name:     "ambiguous one-byte last hop credits nobody",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `["66","E8","A4"]`,
			want:     "",
		},
		{
			name:     "unknown last hop credits nobody",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `["9999"]`,
			want:     "",
		},
		{
			name:     "direct route never credits, even when the node is the last entry",
			tx:       dhTx(RouteDirect, PayloadTXT_MSG, ""),
			pathJSON: `["A433","BB11"]`,
			want:     "",
		},
		{
			name:     "transport direct never credits",
			tx:       dhTx(RouteTransportDirect, PayloadTXT_MSG, ""),
			pathJSON: `["BB11"]`,
			want:     "",
		},
		{
			// Mesh::sendZeroHop sets ROUTE_TYPE_DIRECT and path_len = 0, and
			// repeaters send their periodic local advert that way. An ADVERT
			// arriving direct with an empty path cannot have been forwarded,
			// so the observer heard the advertiser itself.
			name:     "zero-hop advert on a direct route credits the advertiser",
			tx:       dhTx(RouteDirect, PayloadADVERT, advert),
			pathJSON: "",
			want:     dhUnique,
		},
		{
			name:     "zero-hop advert on a transport-direct route credits the advertiser",
			tx:       dhTx(RouteTransportDirect, PayloadADVERT, advert),
			pathJSON: `[]`,
			want:     dhUnique,
		},
		{
			// The zero-hop exception is only about adverts. Any other payload
			// arriving direct with an empty path still identifies nobody.
			name:     "direct route, empty path, not an advert, credits nobody",
			tx:       dhTx(RouteDirect, PayloadTXT_MSG, ""),
			pathJSON: "",
			want:     "",
		},
		{
			// A direct route with a path is the REMAINING route, so the last
			// entry is where the packet is going, not who transmitted it.
			name:     "direct advert with a non-empty path credits nobody",
			tx:       dhTx(RouteDirect, PayloadADVERT, advert),
			pathJSON: `["A433","BB11"]`,
			want:     "",
		},
		{
			name:     "flood advert with empty path credits the originator",
			tx:       dhTx(RouteFlood, PayloadADVERT, advert),
			pathJSON: `[]`,
			want:     dhUnique,
		},
		{
			name:     "flood non-advert with empty path credits nobody: originator unknown",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `[]`,
			want:     "",
		},
		{
			name:     "missing route type credits nobody",
			tx:       &StoreTx{PayloadType: dhRoute(PayloadTXT_MSG)},
			pathJSON: `["BB11"]`,
			want:     "",
		},
		{
			name:     "unique one-byte last hop credits nobody",
			tx:       dhTx(RouteFlood, PayloadTXT_MSG, ""),
			pathJSON: `["66","BB"]`,
			want:     "",
		},
		{
			name:     "TRACE flood with a unique two-byte last hop credits nobody",
			tx:       dhTx(RouteFlood, PayloadTRACE, ""),
			pathJSON: `["BB11"]`,
			want:     "",
		},
		{
			name:     "zero-hop advert with a failed signature credits nobody",
			tx:       dhTx(RouteFlood, PayloadADVERT, `{"type":"ADVERT","pubKey":"`+dhUnique+`","signatureValid":false}`),
			pathJSON: `[]`,
			want:     "",
		},
		{
			name:     "zero-hop advert with a valid signature credits the advertiser",
			tx:       dhTx(RouteFlood, PayloadADVERT, `{"type":"ADVERT","pubKey":"`+dhUnique+`","signatureValid":true}`),
			pathJSON: `[]`,
			want:     dhUnique,
		},
		{
			name:     "missing payload type credits nobody",
			tx:       &StoreTx{RouteType: dhRoute(RouteFlood)},
			pathJSON: `["BB11"]`,
			want:     "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs := &StoreObs{ObserverID: "obs1", PathJSON: tc.pathJSON}
			if got := directHeardNode(tc.tx, obs, pm); got != tc.want {
				t.Fatalf("directHeardNode = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDirectHeardNode_AmbiguousPrefixRegression pins the reported case: a
// long 868 MHz flood path whose one-byte "A4" hop matches two repeaters must
// not credit either of them, however plausible the geo/affinity tiers of
// resolveWithContext would find one.
func TestDirectHeardNode_AmbiguousPrefixRegression(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	obs := &StoreObs{
		ObserverID: "obs868",
		PathJSON:   `["A4","F1","AE","6A","77","5C","29","ED","4D","3F","6A","E7","6A","C2","68"]`,
	}
	if got := directHeardNode(tx, obs, pm); got != "" {
		t.Fatalf("ambiguous A4 hop credited %q; the prefix has %d candidates and must credit nobody",
			got, len(pm.relayCandidates("a4")))
	}
}

// TestDirectHeardNode_ListenerNeverCredited: an observer that reported
// repeat:off cannot have retransmitted the packet, so it must not survive as
// a last-hop candidate (#1290 parity — relayCandidates already filters it).
func TestDirectHeardNode_ListenerNeverCredited(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	pm.markNonRelay([]string{dhUnique})
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	obs := &StoreObs{ObserverID: "obs1", PathJSON: `["BB11"]`}
	if got := directHeardNode(tx, obs, pm); got != "" {
		t.Fatalf("listener-only node credited as last hop: %q", got)
	}
}

func TestComputeDirectHeardAggregates(t *testing.T) {
	snr := func(v float64) *float64 { return &v }
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	tx.Observations = []*StoreObs{
		{ObserverID: "obsA", ObserverName: "A", PathJSON: `["BB11"]`, SNR: snr(10), RSSI: snr(-50)},
		{ObserverID: "obsA", ObserverName: "A", PathJSON: `["BB11"]`, SNR: snr(20), RSSI: snr(-70)},
		{ObserverID: "obsB", ObserverName: "B", PathJSON: `["BB11","A433"]`, SNR: snr(5)},
		// Ambiguous last hop: contributes to nobody.
		{ObserverID: "obsC", ObserverName: "C", PathJSON: `["A4"]`, SNR: snr(1)},
	}

	idx := buildDirectHeardIndex([]*StoreTx{tx}, buildPrefixMap(directHeardNodes))

	byObs := idx[dhUnique]
	if len(byObs) != 1 {
		t.Fatalf("unique node has %d direct observers, want 1: %#v", len(byObs), byObs)
	}
	a := byObs["obsA"]
	if a == nil || a.Count != 2 {
		t.Fatalf("obsA aggregate = %#v, want Count 2", a)
	}
	if a.SNRCount != 2 || a.SNRSum != 30 {
		t.Fatalf("obsA SNR = %v over %d, want 30 over 2", a.SNRSum, a.SNRCount)
	}
	if a.RSSICount != 2 || a.RSSISum != -120 {
		t.Fatalf("obsA RSSI = %v over %d, want -120 over 2", a.RSSISum, a.RSSICount)
	}

	if got := len(idx[dhCollideA]); got != 1 {
		t.Fatalf("collideA has %d direct observers, want 1 (obsB heard it as last hop)", got)
	}
	for pk, m := range idx {
		if _, ok := m["obsC"]; ok {
			t.Fatalf("observer with an ambiguous last hop was credited to %s", pk)
		}
	}
}

func TestBuildDirectObserverRowsSortedAndAveraged(t *testing.T) {
	byObs := map[string]*directHeardAgg{
		"low":  {ObserverName: "low", Count: 1, SNRSum: 3, SNRCount: 1},
		"high": {ObserverName: "high", Count: 9, SNRSum: 18, SNRCount: 2, RSSISum: -100, RSSICount: 2},
		"none": {ObserverName: "none", Count: 4},
	}
	rows := buildDirectObserverRows(byObs, nil, nil)
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	if rows[0].ObserverID != "high" || rows[1].ObserverID != "none" || rows[2].ObserverID != "low" {
		t.Fatalf("rows not sorted by packet count desc: %#v", rows)
	}
	if rows[0].AvgSNR == nil || *rows[0].AvgSNR != 9 {
		t.Fatalf("avgSnr = %v, want 9", rows[0].AvgSNR)
	}
	if rows[0].AvgRSSI == nil || *rows[0].AvgRSSI != -50 {
		t.Fatalf("avgRssi = %v, want -50", rows[0].AvgRSSI)
	}
	if rows[1].AvgSNR != nil || rows[1].AvgRSSI != nil {
		t.Fatalf("observer with no signal samples must report null, got %#v", rows[1])
	}
}

// TestBuildDirectObserverRows_CanRelayTriState mirrors the nodes.js badge:
// nil means "no repeat field ever seen", false means listener, true means
// confirmed repeater (PR #1624).
func TestBuildDirectObserverRows_CanRelayTriState(t *testing.T) {
	byObs := map[string]*directHeardAgg{
		"unknown":  {Count: 3},
		"listener": {Count: 2},
		"repeater": {Count: 1},
	}
	seen := map[string]struct{}{"listener": {}, "repeater": {}}
	nonRelay := map[string]struct{}{"listener": {}}
	rows := buildDirectObserverRows(byObs, nonRelay, seen)

	got := map[string]*bool{}
	for _, r := range rows {
		got[r.ObserverID] = r.CanRelay
	}
	if got["unknown"] != nil {
		t.Fatalf("unknown observer must report nil can_relay, got %v", *got["unknown"])
	}
	if got["listener"] == nil || *got["listener"] {
		t.Fatalf("listener must report can_relay false, got %v", got["listener"])
	}
	if got["repeater"] == nil || !*got["repeater"] {
		t.Fatalf("repeater must report can_relay true, got %v", got["repeater"])
	}
}

// #667: a "tx" observation is the observer's own radio transmitting, not a
// reception. When a repeater-observer forwards a flood it appends its own
// hash first (firmware Mesh.cpp), so the tx copy ends on the observer itself,
// and its own advert goes out with an empty path. Counted as receptions, both
// made the observer the top entry of its own "Heard By" card.
func TestBuildDirectHeardIndex_SkipsOwnTransmissions(t *testing.T) {
	forwarded := dhTx(RouteFlood, PayloadTXT_MSG, "")
	forwarded.Observations = []*StoreObs{
		{ObserverID: dhUnique, ObserverName: "self", Direction: "tx", PathJSON: `["A433","BB11"]`},
		{ObserverID: dhUnique, ObserverName: "self", Direction: "rx", PathJSON: `["A433"]`},
	}
	ownAdvert := dhTx(RouteFlood, PayloadADVERT, `{"type":"ADVERT","pubKey":"`+dhUnique+`"}`)
	ownAdvert.Observations = []*StoreObs{
		{ObserverID: dhUnique, ObserverName: "self", Direction: "tx", PathJSON: `[]`},
	}

	idx := buildDirectHeardIndex([]*StoreTx{forwarded, ownAdvert}, buildPrefixMap(directHeardNodes))

	if got := idx[dhUnique]; len(got) != 0 {
		t.Fatalf("own transmissions credited as receptions: %#v", got)
	}
	if a := idx[dhCollideA][dhUnique]; a == nil || a.Count != 1 {
		t.Fatalf("rx copy of the forwarded packet = %#v, want Count 1", a)
	}
}

// A repeater that also observes reports its own retransmissions; without a
// direction field they are not marked "tx", and the last hop is the observer
// itself. It must not appear in its own Heard By.
func TestBuildDirectHeardIndex_ObserverNotHeardByItself(t *testing.T) {
	snr := 0.0
	relayed := dhTx(RouteFlood, PayloadTXT_MSG, "")
	relayed.Observations = []*StoreObs{
		{ObserverID: "BB11220000000000000000000000000000000000000000000000000000000003", ObserverName: "self", PathJSON: `["A433","BB11"]`, SNR: &snr},
		{ObserverID: "cc00000000000000000000000000000000000000000000000000000000000004", ObserverName: "other", PathJSON: `["A433","BB11"]`, SNR: &snr},
	}
	ownAdvert := dhTx(RouteFlood, PayloadADVERT, `{"type":"ADVERT","pubKey":"`+dhUnique+`"}`)
	ownAdvert.Observations = []*StoreObs{
		{ObserverID: dhUnique, ObserverName: "self", PathJSON: `[]`, SNR: &snr},
	}

	idx := buildDirectHeardIndex([]*StoreTx{relayed, ownAdvert}, buildPrefixMap(directHeardNodes))

	if len(idx[dhUnique]) != 1 || idx[dhUnique]["cc00000000000000000000000000000000000000000000000000000000000004"] == nil {
		t.Fatalf("Heard By of the observing repeater = %#v, want only the other observer", idx[dhUnique])
	}
}

// A relay-only observer of a node received its traffic, did not hear it
// directly, is not the node itself, and for a relay its own copy must name
// the node as a certain hop.
func TestRelayOnlyCounts(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	for _, tc := range []struct {
		name    string
		decoded string
		obs     []*StoreObs
		want    int
	}{
		{"behind the node on the path", "", []*StoreObs{
			{ObserverID: "far1", PathJSON: `["BB11","9999"]`},
			{ObserverID: "far2", PathJSON: `["9999","bb11","9999"]`},
			{ObserverID: "far2", PathJSON: `["BB11","9999"]`},
		}, 2},
		{"direct listener also behind another branch", "", []*StoreObs{
			{ObserverID: "near", PathJSON: `["BB11"]`},
			{ObserverID: "near", PathJSON: `["BB11","9999"]`},
		}, 0},
		{"the node itself", "", []*StoreObs{{ObserverID: strings.ToUpper(dhUnique), PathJSON: `["BB11","9999"]`}}, 0},
		{"own transmission", "", []*StoreObs{{ObserverID: "far1", Direction: "tx", PathJSON: `["BB11","9999"]`}}, 0},
		{"branch without the node", "", []*StoreObs{{ObserverID: "far1", PathJSON: `["9999","9998"]`}}, 0},
		{"1-byte hop is not certain", "", []*StoreObs{{ObserverID: "far1", PathJSON: `["BB","99"]`}}, 0},
		{"payload destination counts on every branch", `{"destPubKey":"` + strings.ToUpper(dhUnique) + `"}`,
			[]*StoreObs{{ObserverID: "far1", PathJSON: `["9999"]`}, {ObserverID: "far2", PathJSON: `[]`}}, 2},
		{"undecodable frame is no evidence for a relay", `{"error":"too short"}`,
			[]*StoreObs{{ObserverID: "far1", PathJSON: `["BB11","9999"]`}}, 0},
		{"observation without an observer", "", []*StoreObs{{PathJSON: `["BB11","9999"]`}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := dhTx(RouteFlood, PayloadTXT_MSG, tc.decoded)
			tx.Observations = tc.obs
			packets := []*StoreTx{tx}
			got := collectTrafficReceivers(packets, pm).relayOnlyCounts(buildDirectHeardIndex(packets, pm))
			if got[dhUnique] != tc.want {
				t.Errorf("relay-only observers = %d, want %d", got[dhUnique], tc.want)
			}
		})
	}
}

// A hop that two nodes share names neither, also when the path trust setting
// accepts its size.
func TestRelayOnlyCounts_SharedPrefix(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	pm.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 1}
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	tx.Observations = []*StoreObs{{ObserverID: "far1", PathJSON: `["A4","BB","99"]`}}
	got := collectTrafficReceivers([]*StoreTx{tx}, pm).relayOnlyCounts(nil)
	if len(got) != 1 || got[dhUnique] != 1 {
		t.Fatalf("counts = %v, want only %s (BB is unique, A4 is shared)", got, dhUnique)
	}
}

// The path of a direct route is the route still to travel, and a TRACE path
// holds SNR values: neither names a relay that transmitted.
func TestRelayOnlyCounts_PathThatNamesNoRelay(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	for name, tx := range map[string]*StoreTx{
		"direct route": dhTx(RouteDirect, PayloadTXT_MSG, ""),
		"trace":        dhTx(RouteFlood, PayloadTRACE, ""),
	} {
		tx.Observations = []*StoreObs{{ObserverID: "far1", PathJSON: `["BB11","9999"]`}}
		if got := collectTrafficReceivers([]*StoreTx{tx}, pm).relayOnlyCounts(nil); len(got) != 0 {
			t.Errorf("%s: counts = %v, want none", name, got)
		}
	}
}

// More than 64 observers need a second word in a node's bit set.
func TestRelayOnlyCounts_ManyObservers(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	for i := 0; i < 130; i++ {
		path := `["9999","9998"]`
		if i%2 == 1 {
			path = `["BB11","9999"]`
		}
		tx.Observations = append(tx.Observations, &StoreObs{ObserverID: "obs" + strconv.Itoa(i), PathJSON: path})
	}
	// collideA is first received by an observer two words into the set.
	tx.Observations = append(tx.Observations, &StoreObs{ObserverID: "last", PathJSON: `["A433","9999"]`})
	got := collectTrafficReceivers([]*StoreTx{tx}, pm).relayOnlyCounts(nil)
	if got[dhUnique] != 65 || got[dhCollideA] != 1 {
		t.Fatalf("relay-only observers = %d and %d, want 65 and 1", got[dhUnique], got[dhCollideA])
	}
}

// BenchmarkBuildDirectHeardIndex_MixedHops runs the compute pass over 50,000
// transmissions with 10 observations each: mixed 1-, 2- and 3-byte last
// hops, 5% zero-hop adverts.
func BenchmarkBuildDirectHeardIndex_MixedHops(b *testing.B) {
	pm := buildPrefixMap(directHeardNodes)
	advert := `{"type":"ADVERT","pubKey":"` + dhUnique + `","signatureValid":true}`
	paths := []string{`["66","BB"]`, `["66","A4"]`, `["66","BB11"]`, `["66","A433"]`, `["66","BB1122"]`, `["9999"]`}
	packets := make([]*StoreTx, 0, 50000)
	for i := 0; i < 50000; i++ {
		var tx *StoreTx
		path := paths[i%len(paths)]
		if i%20 == 0 {
			tx = dhTx(RouteFlood, PayloadADVERT, advert)
			path = `[]`
		} else {
			tx = dhTx(RouteFlood, PayloadTXT_MSG, "")
		}
		for j := 0; j < 10; j++ {
			snr := float64((i+j)%40) - 20
			tx.Observations = append(tx.Observations, &StoreObs{ObserverID: "obs" + strconv.Itoa(j), PathJSON: path, SNR: &snr, Timestamp: benchObsTime(i*10 + j)})
		}
		packets = append(packets, tx)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buildDirectHeardIndex(packets, pm)
	}
}

// TestDirectHeardNode_ZeroHopNonAdvertLeavesDecodedCacheCold pins that the
// signature check runs for ADVERTs only: the compute pass walks every
// observation, and a zero-hop message must not parse and cache its decoded
// JSON (signatureFailed parses when the text holds a \u escape).
func TestDirectHeardNode_ZeroHopNonAdvertLeavesDecodedCacheCold(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	tx := dhTx(RouteFlood, PayloadTXT_MSG, `{"type":"TXT_MSG","text":"caf\u00e9"}`)
	obs := &StoreObs{ObserverID: "obs1", PathJSON: `[]`}
	if got := directHeardNode(tx, obs, pm); got != "" {
		t.Fatalf("directHeardNode = %q, want \"\"", got)
	}
	if tx.decodedCache.Load() != nil {
		t.Fatalf("decoded JSON was parsed for a zero-hop non-advert")
	}
}

// TestDirectHeardNode_RetiredPrefixCreditsNobody: a hop whose prefix a
// retired repeater (moved to inactive_nodes, still able to relay) shares is
// no proof the one active candidate transmitted, as in uniqueHopPrefix.
func TestDirectHeardNode_RetiredPrefixCreditsNobody(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	pm.retired = map[string]struct{}{"bb11": {}}
	tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
	if got := directHeardNode(tx, &StoreObs{ObserverID: "obs1", PathJSON: `["66","BB11"]`}, pm); got != "" {
		t.Fatalf("directHeardNode = %q, want \"\" for a hop shared with a retired node", got)
	}
	if got := directHeardNode(tx, &StoreObs{ObserverID: "obs1", PathJSON: `["66","BB1122"]`}, pm); got != dhUnique {
		t.Fatalf("directHeardNode = %q, want %q: the 3-byte hop is not retired", got, dhUnique)
	}
}

// TestBuildDirectHeardIndex_HoursAndRecent: the pass keeps hourly SNR
// histograms and a ring of the newest receptions per (node, observer).
func TestBuildDirectHeardIndex_HoursAndRecent(t *testing.T) {
	pm := buildPrefixMap(directHeardNodes)
	h := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	snr := func(v float64) *float64 { return &v }
	mk := func(at time.Time, s *float64) *StoreTx {
		tx := dhTx(RouteFlood, PayloadTXT_MSG, "")
		tx.Observations = []*StoreObs{{ObserverID: "obs1", PathJSON: `["BB11"]`, SNR: s, Timestamp: at.Format(time.RFC3339)}}
		return tx
	}
	packets := []*StoreTx{
		mk(h.Add(5*time.Minute), snr(-4.5)),
		mk(h.Add(10*time.Minute), snr(-4.5)),
		mk(h.Add(70*time.Minute), snr(2)),
		mk(h.Add(80*time.Minute), nil),
	}
	agg := buildDirectHeardIndex(packets, pm)[dhUnique]["obs1"]
	if agg == nil {
		t.Fatal("no aggregate for obs1")
	}
	if len(agg.Hours) != 2 {
		t.Fatalf("hours = %d, want 2", len(agg.Hours))
	}
	var n uint32
	var hist snrHist
	for _, x := range agg.Hours {
		n += x.N
		hist.addHour(x)
	}
	if n != 4 || hist.total != 3 {
		t.Fatalf("receptions %d (want 4), SNR samples %d (want 3)", n, hist.total)
	}
	if len(agg.Recent) != 4 || agg.Recent[3].T != uint32(h.Add(80*time.Minute).Unix()) {
		t.Fatalf("recent = %+v, want 4 entries, newest last", agg.Recent)
	}

	packets = packets[:0]
	for i := 0; i < 600; i++ {
		packets = append(packets, mk(h.Add(time.Duration(i)*time.Second), snr(1)))
	}
	agg = buildDirectHeardIndex(packets, pm)[dhUnique]["obs1"]
	if len(agg.Recent) != heardRecentMax || agg.Recent[0].T != uint32(h.Add(100*time.Second).Unix()) || agg.Recent[len(agg.Recent)-1].T != uint32(h.Add(599*time.Second).Unix()) {
		t.Fatalf("ring holds %d entries from %d to %d, want the newest 500", len(agg.Recent), agg.Recent[0].T, agg.Recent[len(agg.Recent)-1].T)
	}
}

// directAvgSNR is the node-level SNR the health endpoints report: the mean
// over every direct reception that carried an SNR, across all observers.
func TestDirectAvgSNR(t *testing.T) {
	if got := directAvgSNR(nil); got != nil {
		t.Fatalf("no direct observers: avgSnr = %v, want nil", *got)
	}
	noSignal := map[string]*directHeardAgg{"a": {Count: 4}}
	if got := directAvgSNR(noSignal); got != nil {
		t.Fatalf("direct observers without SNR samples: avgSnr = %v, want nil", *got)
	}
	byObs := map[string]*directHeardAgg{
		"a": {Count: 3, SNRSum: 30, SNRCount: 3}, // 10 dB x3
		"b": {Count: 1, SNRSum: -2, SNRCount: 1}, // -2 dB x1
		"c": {Count: 5},                          // no samples, no weight
	}
	got := directAvgSNR(byObs)
	if got == nil || *got != 7 {
		t.Fatalf("avgSnr = %v, want 7 (28 over 4 samples)", got)
	}
}
