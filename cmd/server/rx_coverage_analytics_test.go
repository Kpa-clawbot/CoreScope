package main

import (
	"math"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

const (
	rxSumPK    = "bb11220000000000000000000000000000000000000000000000000000000001"
	rxSumTwin  = "bb11ff0000000000000000000000000000000000000000000000000000000002"
	rxSumOther = "5a5a5a0000000000000000000000000000000000000000000000000000000003"
)

func TestCertainHeardKeys(t *testing.T) {
	db := seedCoverageDB(t)
	mustExecDB(t, db, `CREATE TABLE inactive_nodes (public_key TEXT PRIMARY KEY, role TEXT, last_seen TEXT)`)
	for _, pk := range []string{rxSumPK, rxSumTwin, rxSumOther} {
		insNode(t, db, pk, "repeater")
	}
	comp := "5a5a5a1100000000000000000000000000000000000000000000000000000009"
	insNode(t, db, comp, "companion")
	check := func(name, node string, trust int, want ...string) {
		t.Helper()
		cfg := &Config{PathTrust: &packetpath.TrustConfig{MinHashBytesForMapping: trust}}
		srv := &Server{db: db, cfg: cfg, store: NewPacketStore(db, nil)}
		srv.store.config = cfg
		if got := srv.certainHeardKeys(node); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	check("bb11 is shared", rxSumPK, 1, rxSumPK, rxSumPK[:16], "bb1122")
	check("a companion does not relay", rxSumOther, 1, rxSumOther, rxSumOther[:16], "5a5a5a", "5a5a")
	check("a path hash is never the companion", comp, 1, comp, comp[:16])
	check("pathTrust of 3 bytes", rxSumOther, 3, rxSumOther, rxSumOther[:16], "5a5a5a")
	check("a short prefix asked for stays", "bb11", 1, "bb11")
	srv := &Server{db: db, store: NewPacketStore(db, nil), cfg: &Config{}}
	_, pm := srv.store.getCachedNodesAndPM()
	pm.markNonRelay([]string{rxSumTwin})
	if got := srv.certainHeardKeys(rxSumPK); !slices.Contains(got, "bb11") {
		t.Errorf("a listener (repeat:off) cannot share bb11: %v", got)
	}
	if got := srv.certainHeardKeys(rxSumTwin); len(got) != 2 {
		t.Errorf("no path hash is the listener's: %v", got)
	}
	if got := (&Server{db: db, cfg: &Config{}}).certainHeardKeys(rxSumOther); len(got) != 2 {
		t.Errorf("without a packet store no path hash is certain: %v", got)
	}
	mustExecDB(t, db, `INSERT INTO inactive_nodes VALUES ('5a5aff`+rxSumOther[6:]+`','repeater','`+time.Now().UTC().Format(time.RFC3339)+`')`)
	check("5a5a had a second repeater last week", rxSumOther, 1, rxSumOther, rxSumOther[:16], "5a5a5a")
}

func TestMobileReceptionsSummary(t *testing.T) {
	db := seedCoverageDB(t)
	mustExecDB(t, db, `INSERT INTO client_receptions (rx_pubkey,heard_key,heard_keylen,snr,lat,lon,rx_at,ingested_at,src) VALUES
		('rx1','bb1122',3,-3,51.00,4.00,'2026-11-10T10:00:00Z','x','rxlog'),
		('rx1','`+rxSumPK[:16]+`',8,1,51.10,4.00,'2026-11-10T11:00:00Z','x','discover'),
		('rx2','bb1122',3,4,51.00,4.00,'2026-11-11T10:00:00Z','x','rxlog'),
		('rx3','bb11',2,9,52.00,4.00,'2026-11-11T10:00:00Z','x','rxlog'),
		('rx4','bb1122',3,9,52.00,4.00,'2026-11-01T10:00:00Z','x','rxlog')`)
	insNode(t, db, rxSumPK, "repeater")
	insNode(t, db, rxSumTwin, "repeater")
	srv := &Server{db: db, store: NewPacketStore(db, nil), cfg: &Config{ClientRxCoverage: &ClientRxCoverageConfig{Enabled: true}}}
	lat, lon := 51.0, 4.0

	got := srv.mobileReceptionsSummary(rxSumPK, "2026-11-05T00:00:00Z", &lat, &lon)
	if got == nil || got.Receptions != 3 || got.Receivers != 2 || got.MedianSNR == nil || *got.MedianSNR != 1 {
		t.Fatalf("summary = %+v, want 3 receptions, 2 receivers, median 1", got)
	}
	if got.MaxDistanceKm == nil || math.Abs(*got.MaxDistanceKm-11.12) > 0.05 {
		t.Fatalf("max distance = %v, want about 11.12 km", got.MaxDistanceKm)
	}

	got = srv.mobileReceptionsSummary(rxSumPK, "2026-11-05T00:00:00Z", nil, nil)
	if got == nil || got.MaxDistanceKm != nil {
		t.Fatalf("no node position: summary = %+v, want no distance", got)
	}

	if got = srv.mobileReceptionsSummary(rxSumTwin, "2026-11-05T00:00:00Z", nil, nil); got != nil {
		t.Fatalf("node without receptions: summary = %+v, want nil", got)
	}
}

func TestNodeAnalytics_MobileOmittedWhenFeatureOff(t *testing.T) {
	_, router := setupTestServer(t)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/nodes/aabbccdd11223344/analytics?days=7", nil))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "mobileReceptions") {
		t.Fatal("mobileReceptions present while clientRxCoverage is off")
	}
}

func TestNodeAnalytics_MobileReceptionsWhenFeatureOn(t *testing.T) {
	srv, router := setupTestServer(t)
	srv.cfg.ClientRxCoverage = &ClientRxCoverageConfig{Enabled: true}
	mustExecDB(t, srv.db, `CREATE TABLE client_receptions (
		id INTEGER PRIMARY KEY AUTOINCREMENT, rx_pubkey TEXT, heard_key TEXT, heard_keylen INTEGER,
		rssi INTEGER, snr REAL, lat REAL, lon REAL, pos_acc_m REAL, rx_at TEXT, ingested_at TEXT, src TEXT)`)
	mustExecDB(t, srv.db, `INSERT INTO client_receptions (rx_pubkey,heard_key,heard_keylen,snr,lat,lon,rx_at,ingested_at,src)
		VALUES ('rx1','aabbccdd11223344',32,-2,51.0,4.0,'2099-01-01T00:00:00Z','x','rxlog')`)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/nodes/aabbccdd11223344/analytics?days=7", nil))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"mobileReceptions":{"receptions":1,"receivers":1,"medianSnr":-2`) {
		t.Fatalf("mobileReceptions missing or wrong: %s", w.Body.String())
	}
}
