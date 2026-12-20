package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/meshcore-analyzer/packetpath"
)

// Issue #1812: per-node hop count, as the repeater's own flood.max check sees
// it. The firmware compares getPathHashCount() (the number of hashes already in
// the path when the packet arrives) against the limits before appending its own
// hash, so the target's zero-based index in an observed flood path is exactly
// that count.

const (
	hopTarget    = "ab12cd34ef567890"
	hopOther     = "77aa88bb99cc0011"
	hopCollider  = "ab99ffee00112233" // shares the 1-byte prefix "ab" with hopTarget
	hopListener  = "ab12ffff00000000" // shares the 2-byte prefix "ab12", listener only
	hopTimestamp = "2026-09-10T10:00:00Z"
	hopPayload   = "00112233445566778899AABBCCDDEEFF0011"
)

func hopTx(id int, hash string, routeType, payloadType int, paths ...string) *StoreTx {
	rt, pt := routeType, payloadType
	tx := &StoreTx{ID: id, Hash: hash, FirstSeen: hopTimestamp, RouteType: &rt, PayloadType: &pt}
	for i, p := range paths {
		tx.Observations = append(tx.Observations, &StoreObs{ID: id*10 + i, TransmissionID: id, PathJSON: p})
	}
	return tx
}

func hopPM() *prefixMap {
	return buildPrefixMap([]nodeInfo{
		{PublicKey: hopTarget, Role: "repeater"},
		{PublicKey: hopOther, Role: "repeater"},
		{PublicKey: hopCollider, Role: "repeater"},
	})
}

func hopsOf(packets []NodeHopPacket) []int {
	out := make([]int, 0, len(packets))
	for _, p := range packets {
		out = append(out, p.Hops)
	}
	return out
}

func hashesOf(packets []NodeHopPacket) []string {
	out := make([]string, 0, len(packets))
	for _, p := range packets {
		out = append(out, p.Hash)
	}
	return out
}

func TestNodeHopPackets_IndexIsHopCountAtDifferentPositions(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "h1", RouteFlood, PayloadGRP_TXT, `["AB12"]`),
		hopTx(2, "h2", RouteFlood, PayloadGRP_TXT, `["77AA","AB12"]`),
		hopTx(3, "h3", RouteTransportFlood, PayloadGRP_TXT, `["77AA","77AA","77AA","AB12","77AA"]`),
	}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if got, want := hopsOf(packets), []int{0, 1, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hops = %v, want %v (zero-based index of the node in the path, no +1)", got, want)
	}
	if ambiguous != 0 {
		t.Errorf("ambiguous = %d, want 0", ambiguous)
	}
	if packets[1].Hash != "h2" || packets[1].Timestamp != hopTimestamp {
		t.Errorf("packet[1] = %+v, want hash h2 and timestamp %s", packets[1], hopTimestamp)
	}
}

func TestNodeHopPackets_Tags(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "unscoped", RouteFlood, PayloadGRP_TXT, `["AB12"]`),
		hopTx(2, "scoped", RouteTransportFlood, PayloadGRP_TXT, `["AB12"]`),
		hopTx(3, "advert", RouteFlood, PayloadADVERT, `["AB12"]`),
		hopTx(4, "scoped-advert", RouteTransportFlood, PayloadADVERT, `["AB12"]`),
	}
	packets, _ := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	want := map[string][]string{
		"unscoped":      {"flood", "unscoped"},
		"scoped":        {"flood", "scoped"},
		"advert":        {"flood", "unscoped", "advert"},
		"scoped-advert": {"flood", "scoped", "advert"},
	}
	if len(packets) != len(want) {
		t.Fatalf("got %d packets, want %d", len(packets), len(want))
	}
	for _, p := range packets {
		if !reflect.DeepEqual(p.Tags, want[p.Hash]) {
			t.Errorf("%s tags = %v, want %v", p.Hash, p.Tags, want[p.Hash])
		}
	}
}

func TestNodeHopPackets_DirectRoutesExcluded(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "direct", RouteDirect, PayloadTXT_MSG, `["77AA","AB12"]`),
		hopTx(2, "tdirect", RouteTransportDirect, PayloadTXT_MSG, `["AB12"]`),
	}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if len(packets) != 0 || ambiguous != 0 {
		t.Fatalf("direct packets must be skipped: packets=%v ambiguous=%d", packets, ambiguous)
	}
}

func TestNodeHopPackets_OneEventPerPacketAcrossObservations(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "h1", RouteFlood, PayloadGRP_TXT, `["77AA","AB12"]`, `["77AA","AB12","77AA"]`, `["77AA"]`),
	}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if got := hopsOf(packets); !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("hops = %v, want [1] (one event per packet hash)", got)
	}
	if ambiguous != 0 {
		t.Errorf("ambiguous = %d, want 0", ambiguous)
	}
}

// A forwarding observer appends its own hash after the hops it heard.
func TestNodeHopPackets_ObserverFloodTX(t *testing.T) {
	for _, tc := range []struct {
		name, path, raw string
		want            []int
		ambiguous       int
	}{
		{name: "Observer", path: `["77AA","AB12"]`, raw: "154277AAAB12", want: []int{1}},
		{name: "EarlierHop", path: `["AB12","77AA"]`, raw: "1542AB1277AA", want: []int{0}},
		{name: "SharedPrefix", path: `["AB","77"]`, raw: "1502AB77", want: []int{}, ambiguous: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := hopTx(1, "h", RouteFlood, PayloadGRP_TXT, tc.path)
			tx.RawHex, tx.PathJSON = tc.raw+hopPayload, tc.path
			sent := tx.Observations[0]
			sent.Direction = "tx"
			sent.relayHopHexLen, sent.reception = observedFrameEvidence(tx.RawHex, sent.PathJSON, sent.Direction)
			packets, ambiguous := computeNodeHopPackets(hopTarget, []*StoreTx{tx}, "", hopPM())
			if got := hopsOf(packets); !reflect.DeepEqual(got, tc.want) || ambiguous != tc.ambiguous {
				t.Errorf("computeNodeHopPackets(%s) hops=%v ambiguous=%d, want %v and %d", tc.path, got, ambiguous, tc.want, tc.ambiguous)
			}
		})
	}
}

// Only another observed flood hop can conflict with the TX at index zero.
// DIRECT copies share the payload hash, but their hops are still to come.
func TestNodeHopPackets_ObservedRouteWithFloodTX(t *testing.T) {
	for _, tc := range []struct {
		name, node, direction, raw string
		want                       []int
		ambiguous                  int
	}{
		{name: "DirectRX", node: hopTarget, direction: "rx", raw: "164277AAAB12" + hopPayload, want: []int{0}},
		{name: "DirectTX", node: hopTarget, direction: "tx", raw: "164277AAAB12" + hopPayload, want: []int{0}},
		{name: "OnlyOnDirectPath", node: hopOther, direction: "rx", raw: "164277AAAB12" + hopPayload, want: []int{}},
		{name: "MismatchedPath", node: hopTarget, direction: "rx", raw: "154277AAAB99" + hopPayload, want: []int{0}},
		{name: "ConflictingFloodRX", node: hopTarget, direction: "rx", raw: "154277AAAB12" + hopPayload, want: []int{}, ambiguous: 1},
		{name: "ConflictingLegacyRX", node: hopTarget, direction: "rx", want: []int{}, ambiguous: 1},
		{name: "OnlyOnLegacyRX", node: hopOther, direction: "rx", want: []int{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := hopTx(1, "h", RouteFlood, PayloadGRP_TXT, `["AB12"]`, `["77AA","AB12"]`)
			sent, other := tx.Observations[0], tx.Observations[1]
			tx.RawHex, tx.PathJSON = "1541AB12"+hopPayload, sent.PathJSON
			sent.Direction, other.Direction = "tx", tc.direction
			sent.relayHopHexLen, sent.reception = observedFrameEvidence(tx.RawHex, sent.PathJSON, sent.Direction)
			other.relayHopHexLen, other.reception = observedFrameEvidence(tc.raw, other.PathJSON, other.Direction)
			packets, ambiguous := computeNodeHopPackets(tc.node, []*StoreTx{tx}, "", hopPM())
			if got := hopsOf(packets); !reflect.DeepEqual(got, tc.want) || ambiguous != tc.ambiguous {
				t.Errorf("computeNodeHopPackets(%s) hops=%v ambiguous=%d, want %v and %d", tc.node, got, ambiguous, tc.want, tc.ambiguous)
			}
		})
	}
}

func TestNodeHopPackets_NotInPathIsNeitherCountedNorAmbiguous(t *testing.T) {
	txs := []*StoreTx{hopTx(1, "h1", RouteFlood, PayloadGRP_TXT, `["77AA"]`, `[]`)}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if len(packets) != 0 || ambiguous != 0 {
		t.Fatalf("packets=%v ambiguous=%d, want none", packets, ambiguous)
	}
}

func TestNodeHopPackets_OriginatorNeverForwardsOwnFlood(t *testing.T) {
	tx := hopTx(1, "own-advert", RouteFlood, PayloadADVERT, `["AB12"]`)
	tx.DecodedJSON = `{"pubKey":"` + hopTarget + `"}`
	packets, ambiguous := computeNodeHopPackets(hopTarget, []*StoreTx{tx}, "", hopPM())
	if len(packets) != 0 || ambiguous != 0 {
		t.Fatalf("own advert: packets=%v ambiguous=%d, want none", packets, ambiguous)
	}
}

// A prefix that does not certainly name the node counts for nobody, whatever
// the hops around it are.
func TestNodeHopPackets_UncertainPrefixIsAmbiguous(t *testing.T) {
	trusted := hopPM()
	trusted.trust = &packetpath.TrustConfig{MinHashBytesForMapping: 2}
	short := buildPrefixMap([]nodeInfo{{PublicKey: hopTarget, Role: "repeater"}, {PublicKey: hopOther, Role: "repeater"}})
	short.trust = trusted.trust
	retired := hopPM()
	retired.retired = map[string]struct{}{"ab12": {}}
	for _, tc := range []struct {
		name, path string
		pm         *prefixMap
		want       []int
		ambiguous  int
	}{
		{"shared, after a neighbor", `["77AA","AB"]`, hopPM(), []int{}, 1},
		{"unique", `["77AA","AB12"]`, hopPM(), []int{1}, 0},
		{"below pathTrust", `["77","AB"]`, short, []int{}, 1},
		{"meets pathTrust", `["77AA","AB12"]`, trusted, []int{1}, 0},
		{"retired namesake", `["77AA","AB12"]`, retired, []int{}, 1},
		{"longer than the retired prefix", `["77AA88","AB12CD"]`, retired, []int{1}, 0},
	} {
		packets, ambiguous := computeNodeHopPackets(hopTarget, []*StoreTx{hopTx(1, "h", RouteFlood, PayloadGRP_TXT, tc.path)}, "", tc.pm)
		if got := hopsOf(packets); !reflect.DeepEqual(got, tc.want) || ambiguous != tc.ambiguous {
			t.Errorf("%s: hops=%v ambiguous=%d, want %v and %d", tc.name, got, ambiguous, tc.want, tc.ambiguous)
		}
	}
}

// A frame that could not be decoded, a bad signature and a TRACE (its path
// holds SNR values) say nothing about who relayed.
func TestNodeHopPackets_NoEvidenceIsSkipped(t *testing.T) {
	broken := hopTx(1, "broken", RouteFlood, PayloadGRP_TXT, `["AB12"]`)
	broken.DecodedJSON = `{"type":"UNKNOWN","error":"too short"}`
	forged := hopTx(2, "forged", RouteFlood, PayloadADVERT, `["AB12"]`)
	forged.DecodedJSON = `{"type":"ADVERT","signatureValid":false}`
	trace := hopTx(3, "trace", RouteFlood, PayloadTRACE, `["AB12"]`)
	packets, ambiguous := computeNodeHopPackets(hopTarget, []*StoreTx{broken, forged, trace}, "", hopPM())
	if len(packets) != 0 || ambiguous != 0 {
		t.Fatalf("packets=%v ambiguous=%d, want none", packets, ambiguous)
	}
}

func TestNodeHopPackets_PrefixAtSeveralPositionsIsAmbiguous(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "same-path", RouteFlood, PayloadGRP_TXT, `["AB","77","AB"]`),
		hopTx(2, "across-obs", RouteFlood, PayloadGRP_TXT, `["AB"]`, `["77","AB"]`),
	}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if len(packets) != 0 {
		t.Fatalf("packets = %+v, want none: a node forwards a flood once, so two positions mean a collision", packets)
	}
	if ambiguous != 2 {
		t.Errorf("ambiguous = %d, want 2", ambiguous)
	}
}

func TestNodeHopPackets_ListenerDoesNotMakePrefixAmbiguous(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{PublicKey: hopTarget, Role: "repeater"},
		{PublicKey: hopListener, Role: "repeater"},
	})
	pm.markNonRelay([]string{hopListener})
	txs := []*StoreTx{hopTx(1, "h1", RouteFlood, PayloadGRP_TXT, `["AB12","77AA"]`)}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", pm)
	if got := hopsOf(packets); !reflect.DeepEqual(got, []int{0}) || ambiguous != 0 {
		t.Fatalf("hops=%v ambiguous=%d, want [0] and 0", got, ambiguous)
	}
}

// When the node itself is a listener, the only relay candidate for its prefix
// is another node: nothing may be attributed to it.
func TestNodeHopPackets_OnlyRelayCandidateIsAnotherNode(t *testing.T) {
	pm := buildPrefixMap([]nodeInfo{
		{PublicKey: hopTarget, Role: "repeater"},
		{PublicKey: hopCollider, Role: "repeater"},
	})
	pm.markNonRelay([]string{hopTarget})
	txs := []*StoreTx{hopTx(1, "h1", RouteFlood, PayloadGRP_TXT, `["AB"]`)}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", pm)
	if len(packets) != 0 || ambiguous != 1 {
		t.Fatalf("packets=%v ambiguous=%d, want none and 1", packets, ambiguous)
	}
}

// Uniqueness is per prefix: "ab" collides with hopCollider, "ab12" does not.
func TestNodeHopPackets_UniquenessIsPerPrefixLength(t *testing.T) {
	txs := []*StoreTx{
		hopTx(1, "two-byte", RouteFlood, PayloadGRP_TXT, `["AB12"]`),
		hopTx(2, "one-byte", RouteFlood, PayloadGRP_TXT, `["AB"]`),
		hopTx(3, "two-byte-again", RouteFlood, PayloadGRP_TXT, `["AB12"]`),
		hopTx(4, "one-byte-again", RouteFlood, PayloadGRP_TXT, `["AB"]`),
	}
	packets, ambiguous := computeNodeHopPackets(hopTarget, txs, "", hopPM())
	if got, want := hashesOf(packets), []string{"two-byte", "two-byte-again"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attributed = %v, want %v", got, want)
	}
	if ambiguous != 2 {
		t.Errorf("ambiguous = %d, want 2", ambiguous)
	}
}

// ─── Store level: live ingest and cold load ────────────────────────────────

func hopInsertNode(t *testing.T, db *DB, pk, name string, adverts int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO nodes (public_key, name, role, last_seen, first_seen, advert_count)
		VALUES (?, ?, 'repeater', ?, '2026-01-01', ?)`, pk, name, time.Now().UTC().Format(time.RFC3339), adverts)
}

func hopInsertTx(t *testing.T, db *DB, id int, hash string, routeType, payloadType int, paths ...string) {
	t.Helper()
	ts := time.Now().Add(-1 * time.Hour)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type) VALUES (?, 'AA', ?, ?, ?, ?)`,
		id, hash, ts.UTC().Format(time.RFC3339), routeType, payloadType)
	for _, p := range paths {
		mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp, resolved_path) VALUES (?, NULL, ?, ?, NULL)`,
			id, p, ts.Unix())
	}
}

func hopLoadedStore(t *testing.T, db *DB) *PacketStore {
	t.Helper()
	store := NewPacketStore(db, nil)
	store.graph.Store(loadNeighborEdgesFromDB(db.conn))
	if err := store.Load(); err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	if !store.WaitIndexesReady(10 * time.Second) {
		t.Fatal("indexes not ready")
	}
	return store
}

func hopAnalytics(t *testing.T, store *PacketStore, pk string) *NodeHopAnalyticsResponse {
	t.Helper()
	resp, err := store.GetNodeHopAnalytics(pk, 7)
	if err != nil || resp == nil {
		t.Fatalf("GetNodeHopAnalytics(%s): resp=%v err=%v", pk, resp, err)
	}
	sort.Slice(resp.Packets, func(i, j int) bool { return resp.Packets[i].Hash < resp.Packets[j].Hash })
	return resp
}

// A v2 store can fold distinct reports from the same observer and path.
// Only an entirely unframed pair may rely on the stored path alone.
func TestNodeHopAnalytics_DuplicateLegacyReceptions(t *testing.T) {
	const direct = "164277AAAB12" + hopPayload
	for _, tc := range []struct {
		name         string
		newer, older any
		want         []int
	}{
		{"BothUnframed", nil, nil, []int{1}},
		{"DirectFirst", direct, nil, []int{}},
		{"DirectLast", nil, direct, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTestDBV2(t)
			defer db.Close()
			db.hasObsRawHex = true
			hopInsertNode(t, db, hopTarget, "Target", 1)
			at := time.Now().UTC().Add(-time.Hour)
			mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type)
				VALUES (1, ?, 'flood', ?, ?, ?)`, "154277AAAB12"+hopPayload, at.Format(time.RFC3339), RouteFlood, PayloadGRP_TXT)
			// Load processes the newest report first.
			mustExec(t, db, `INSERT INTO observations (id, transmission_id, observer_id, direction, path_json, raw_hex, timestamp) VALUES
				(1, 1, 'receiver', 'rx', '["77AA","AB12"]', ?, ?),
				(2, 1, 'receiver', 'rx', '["77AA","AB12"]', ?, ?)`,
				tc.older, at.Format(time.RFC3339), tc.newer, at.Add(time.Second).Format(time.RFC3339))
			store := hopLoadedStore(t, db)
			if len(store.packets) != 1 || len(store.packets[0].Observations) != 1 {
				t.Fatal("expected both reports to fold into one observation")
			}
			resp := hopAnalytics(t, store, hopTarget)
			if got := hopsOf(resp.Packets); !reflect.DeepEqual(got, tc.want) || resp.Ambiguous != 0 {
				t.Errorf("hops=%v ambiguous=%d, want %v and 0", got, resp.Ambiguous, tc.want)
			}
		})
	}
}

// Review repro: live ingest resolves a colliding hop with a tiebreak (here the
// advert count). That pick must not become a hop count.
func TestNodeHopAnalytics_LiveIngestDoesNotTrustResolverPick(t *testing.T) {
	db := setupTestDB(t)
	hopInsertNode(t, db, hopTarget, "Target", 500)
	hopInsertNode(t, db, hopCollider, "Collider", 1)
	store := hopLoadedStore(t, db)

	hopInsertTx(t, db, 1, "collides", RouteFlood, PayloadGRP_TXT, `["AB"]`)
	if _, maxID := store.IngestNewFromDB(0, 100); maxID != 1 {
		t.Fatalf("IngestNewFromDB maxID = %d, want 1", maxID)
	}

	for _, pk := range []string{hopTarget, hopCollider} {
		resp := hopAnalytics(t, store, pk)
		if len(resp.Packets) != 0 || resp.Ambiguous != 1 {
			t.Errorf("%s: packets=%+v ambiguous=%d, want none and 1", pk, resp.Packets, resp.Ambiguous)
		}
	}
}

// Live ingest and a cold load of the same DB must give the same answer: hops
// are read from every observation's raw path and attributed from the prefix
// map, not from what each load path indexed.
func TestNodeHopAnalytics_SameResultAfterRestart(t *testing.T) {
	db := setupTestDB(t)
	mustExec(t, db, `CREATE TABLE neighbor_edges (node_a TEXT NOT NULL, node_b TEXT NOT NULL,
		count INTEGER DEFAULT 1, last_seen TEXT, PRIMARY KEY (node_a, node_b))`)
	mustExec(t, db, `INSERT INTO neighbor_edges (node_a, node_b, count, last_seen) VALUES (?, ?, 50, ?)`,
		hopOther, hopTarget, time.Now().UTC().Format(time.RFC3339))
	hopInsertNode(t, db, hopTarget, "Target", 1)
	hopInsertNode(t, db, hopCollider, "Collider", 500)
	hopInsertNode(t, db, hopOther, "Other", 1)
	live := hopLoadedStore(t, db)

	hopInsertTx(t, db, 1, "after-neighbor", RouteFlood, PayloadGRP_TXT, `["77","AB"]`, `["77","AB","99"]`)
	hopInsertTx(t, db, 2, "no-previous-hop", RouteFlood, PayloadGRP_TXT, `["AB"]`)
	hopInsertTx(t, db, 3, "two-byte", RouteTransportFlood, PayloadGRP_TXT, `["77AA","AB12"]`)
	hopInsertTx(t, db, 4, "three-byte", RouteFlood, PayloadGRP_TXT, `["77AA88","77AA88","AB12CD"]`)
	// The longest observation runs through another branch of the flood.
	hopInsertTx(t, db, 5, "not-on-longest-path", RouteFlood, PayloadGRP_TXT, `["77AA","77AA","77AA"]`, `["77AA","AB12"]`)
	live.IngestNewFromDB(0, 100)
	fromLive := hopAnalytics(t, live, hopTarget)

	restarted := hopAnalytics(t, hopLoadedStore(t, db), hopTarget)

	want := []NodeHopPacket{
		{Hash: "not-on-longest-path", Hops: 1, Tags: hopTagsUnscoped},
		{Hash: "three-byte", Hops: 2, Tags: hopTagsUnscoped},
		{Hash: "two-byte", Hops: 1, Tags: hopTagsScoped},
	}
	for name, resp := range map[string]*NodeHopAnalyticsResponse{"live ingest": fromLive, "cold load": restarted} {
		got := make([]NodeHopPacket, len(resp.Packets))
		for i, p := range resp.Packets {
			got[i] = NodeHopPacket{Hash: p.Hash, Hops: p.Hops, Tags: p.Tags}
		}
		if !reflect.DeepEqual(got, want) || resp.Ambiguous != 2 {
			t.Errorf("%s: packets=%+v ambiguous=%d, want %+v and 2", name, got, resp.Ambiguous, want)
		}
	}
	if !reflect.DeepEqual(fromLive.Packets, restarted.Packets) || fromLive.Ambiguous != restarted.Ambiguous {
		t.Errorf("live ingest %+v/%d differs from cold load %+v/%d",
			fromLive.Packets, fromLive.Ambiguous, restarted.Packets, restarted.Ambiguous)
	}
}

// End to end through the route: days window, response shape, 404.
func TestHandleNodeHopAnalytics(t *testing.T) {
	db := setupTestDB(t)
	recent := time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
	recentEpoch := time.Now().Add(-1 * time.Hour).Unix()
	old := time.Now().Add(-3 * 24 * time.Hour).Format(time.RFC3339)
	oldEpoch := time.Now().Add(-3 * 24 * time.Hour).Unix()

	hopInsertNode(t, db, hopTarget, "Target", 1)
	hopInsertNode(t, db, hopOther, "Other", 1)
	hopInsertNode(t, db, hopCollider, "Collider", 1)

	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type) VALUES (1, 'AA', 'hop_recent_2', ?, 1, 5)`, recent)
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp) VALUES (1, NULL, '["77AA","77AA","AB12"]', ?)`, recentEpoch)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type) VALUES (2, 'BB', 'hop_recent_1byte', ?, 0, 4)`, recent)
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp) VALUES (2, NULL, '["AB"]', ?)`, recentEpoch)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type) VALUES (3, 'CC', 'hop_scoped_advert', ?, 0, 4)`, recent)
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp) VALUES (3, NULL, '["AB12"]', ?)`, recentEpoch)
	mustExec(t, db, `INSERT INTO transmissions (id, raw_hex, hash, first_seen, route_type, payload_type) VALUES (4, 'DD', 'hop_old', ?, 1, 5)`, old)
	mustExec(t, db, `INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp) VALUES (4, NULL, '["AB12"]', ?)`, oldEpoch)

	srv := NewServer(db, &Config{Port: 3000}, NewHub())
	router := mux.NewRouter()
	srv.RegisterRoutes(router)
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w
	}

	srv.store = hopLoadedStore(t, db)

	w := get("/api/nodes/" + hopTarget + "/hop_analytics?days=1")
	if w.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	var resp NodeHopAnalyticsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byHash := map[string]NodeHopPacket{}
	for _, p := range resp.Packets {
		byHash[p.Hash] = p
	}
	if len(resp.Packets) != 2 {
		t.Fatalf("packets = %+v, want the two attributable packets inside the 1-day window", resp.Packets)
	}
	if p := byHash["hop_recent_2"]; p.Hops != 2 || p.Timestamp != recent || !reflect.DeepEqual(p.Tags, []string{"flood", "unscoped"}) {
		t.Errorf("hop_recent_2 = %+v, want hops 2, timestamp %s, tags [flood unscoped]", p, recent)
	}
	if p := byHash["hop_scoped_advert"]; p.Hops != 0 || !reflect.DeepEqual(p.Tags, []string{"flood", "scoped", "advert"}) {
		t.Errorf("hop_scoped_advert = %+v, want hops 0 tags [flood scoped advert]", p)
	}
	if resp.TimeRange.Days != 1 || resp.Ambiguous != 1 {
		t.Errorf("timeRange.days=%d ambiguous=%d, want 1 and 1 (colliding 1-byte prefix)", resp.TimeRange.Days, resp.Ambiguous)
	}

	if w := get("/api/nodes/" + hopTarget + "/hop_analytics?days=7"); w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("days=7: code=%d", w.Code)
	} else {
		var wide NodeHopAnalyticsResponse
		_ = json.Unmarshal(w.Body.Bytes(), &wide)
		if len(wide.Packets) != 3 {
			t.Errorf("days=7 packets = %d, want 3", len(wide.Packets))
		}
	}

	if w := get("/api/nodes/ffffffffffffffff/hop_analytics"); w.Code != http.StatusNotFound {
		t.Errorf("unknown node: code=%d, want 404", w.Code)
	}
}

// BenchmarkNodeHopPackets sizes one request for a busy repeater over 7 days,
// as counted in a 1,669-node mesh DB on 2026-09-13: 73,782 flood packets
// with 1,430,280 observations (19 per packet). A third of the packets pass the
// node under a unique 2-byte prefix, a sixth under a 1-byte prefix shared with
// another relay, the rest do not pass it; in each, half
// of the observations contain the node. Observation slices are shared between
// packets to keep the fixture small; the scan only reads them.
func BenchmarkNodeHopPackets(b *testing.B) {
	obsOf := func(self, other string) []*StoreObs {
		through := `["` + other + `","` + self + `","` + other + `","` + other + `","` + other + `","` + other + `"]`
		elsewhere := `["` + other + `","` + other + `","` + other + `","` + other + `","` + other + `","` + other + `"]`
		obs := make([]*StoreObs, 19)
		for j := range obs {
			obs[j] = &StoreObs{PathJSON: elsewhere}
			if j%2 == 0 {
				obs[j].PathJSON = through
			}
		}
		return obs
	}
	unique, colliding, elsewhere := obsOf("AB12", "77AA"), obsOf("AB", "77"), obsOf("88CC", "77AA")
	rt, pt := RouteFlood, PayloadGRP_TXT
	txs := make([]*StoreTx, 73782)
	for i := range txs {
		txs[i] = &StoreTx{ID: i, Hash: "h", FirstSeen: hopTimestamp, RouteType: &rt, PayloadType: &pt, Observations: elsewhere}
		switch i % 6 {
		case 0, 1:
			txs[i].Observations = unique
		case 2:
			txs[i].Observations = colliding
		}
	}
	pm := hopPM()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		computeNodeHopPackets(hopTarget, txs, "", pm)
	}
}
