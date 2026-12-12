package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A slow request is listed with the status its handler wrote, not a fixed 200.
func TestPerfMiddlewareSlowQueryRecordsStatus(t *testing.T) {
	srv := NewServer(nil, &Config{}, nil)
	h := srv.perfMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(110 * time.Millisecond)
		if r.URL.Path == "/api/slow-fail" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	for _, p := range []string{"/api/slow-fail", "/api/slow-ok"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", p, nil))
	}
	got := map[string]int{}
	for _, q := range srv.perfStats.SlowQueries {
		got[q.Path] = q.Status
	}
	if got["/api/slow-fail"] != http.StatusServiceUnavailable {
		t.Errorf("/api/slow-fail status = %d, want 503", got["/api/slow-fail"])
	}
	if got["/api/slow-ok"] != http.StatusOK {
		t.Errorf("/api/slow-ok status = %d, want 200 (no WriteHeader call)", got["/api/slow-ok"])
	}
	if srv.perfStats.SlowTotal != 2 {
		t.Errorf("SlowTotal = %d, want 2", srv.perfStats.SlowTotal)
	}
}

// /api/perf lists the newest 20 slow requests and says how many there were.
func TestPerfEndpointReportsSlowQueriesTotal(t *testing.T) {
	srv := NewServer(nil, &Config{}, nil)
	for i := 0; i < 50; i++ {
		srv.perfStats.SlowQueries = append(srv.perfStats.SlowQueries, SlowQuery{Path: "/api/x", Ms: 150, Status: 200})
	}
	srv.perfStats.SlowTotal = 75

	w := httptest.NewRecorder()
	srv.handlePerf(w, httptest.NewRequest("GET", "/api/perf", nil))
	var resp PerfResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.SlowQueries) != 20 {
		t.Errorf("slowQueries len = %d, want 20", len(resp.SlowQueries))
	}
	if resp.SlowQueriesTotal != 75 {
		t.Errorf("slowQueriesTotal = %d, want 75", resp.SlowQueriesTotal)
	}

	srv.handlePerfReset(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/perf/reset", nil))
	if srv.perfStats.SlowTotal != 0 {
		t.Errorf("SlowTotal after reset = %d, want 0", srv.perfStats.SlowTotal)
	}
}

// "Live Inserts" counts transmissions the DB poll adds to the store: not the
// startup load, and not observations merged into a transmission already held.
func TestIngestNewFromDBCountsInserts(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	seedTestData(t, db)
	store := NewPacketStore(db, nil)
	store.Load()

	if n := atomic.LoadInt64(&store.insertCount); n != 0 {
		t.Fatalf("inserts after Load = %d, want 0", n)
	}
	initialMax := store.MaxTransmissionID()

	now := time.Now().UTC().Format(time.RFC3339)
	db.conn.Exec(`INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, decoded_json)
		VALUES ('EEFF', 'insertcount00001', ?, 1, 4, '{"pubKey":"aabbccdd11223344","type":"ADVERT"}')`, now)
	var newTxID int
	db.conn.QueryRow("SELECT MAX(id) FROM transmissions").Scan(&newTxID)
	db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		VALUES (?, 1, 10.0, -92, '["cc"]', ?)`, newTxID, time.Now().Unix())
	db.conn.Exec(`INSERT INTO observations (transmission_id, observer_idx, snr, rssi, path_json, timestamp)
		VALUES (?, 2, 9.0, -95, '["dd"]', ?)`, newTxID, time.Now().Unix())

	_, newMax := store.IngestNewFromDB(initialMax, 100)
	if n := atomic.LoadInt64(&store.insertCount); n != 1 {
		t.Errorf("inserts after one new transmission = %d, want 1", n)
	}
	store.IngestNewFromDB(newMax, 100)
	if got := store.GetPerfStoreStatsTyped().Inserts; got != 1 {
		t.Errorf("packetStore.inserts = %d, want 1", got)
	}
}

// readFromWriter records whether io.Copy reached its ReadFrom.
type readFromWriter struct {
	*httptest.ResponseRecorder
	usedReadFrom bool
}

func (w *readFromWriter) ReadFrom(src io.Reader) (int64, error) {
	w.usedReadFrom = true
	return io.Copy(w.ResponseRecorder, src)
}

// io.Copy through the recorder still reaches the real writer's ReadFrom
// (sendfile for backup downloads), and an informational 1xx header is not
// taken as the final status.
func TestStatusRecorderKeepsReadFromAndIgnores1xx(t *testing.T) {
	inner := &readFromWriter{ResponseRecorder: httptest.NewRecorder()}
	rec := &statusRecorder{ResponseWriter: inner, status: http.StatusOK}
	// A reader without WriteTo, so io.Copy asks the destination (as for a file).
	if _, err := io.Copy(rec, io.LimitReader(strings.NewReader("backup"), 6)); err != nil {
		t.Fatal(err)
	}
	if !inner.usedReadFrom {
		t.Error("io.Copy did not use the underlying writer's ReadFrom")
	}

	// httptest.ResponseRecorder does not model 1xx, so the 1xx check uses a
	// writer that only records headers.
	hw := &headerOnlyWriter{header: http.Header{}}
	rec = &statusRecorder{ResponseWriter: hw, status: http.StatusOK}
	rec.WriteHeader(http.StatusEarlyHints)
	rec.WriteHeader(http.StatusNotFound)
	if rec.status != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (the 103 is informational)", rec.status)
	}
}

// /api/health reports the real number of slow requests, not the kept list.
func TestHealthSlowQueriesIsTheTotal(t *testing.T) {
	srv := NewServer(nil, &Config{}, nil)
	for i := 0; i < 50; i++ {
		srv.perfStats.SlowQueries = append(srv.perfStats.SlowQueries, SlowQuery{Path: "/api/x", Ms: 150, Status: 200})
	}
	srv.perfStats.SlowTotal = 75
	w := httptest.NewRecorder()
	srv.handleHealth(w, httptest.NewRequest("GET", "/api/health", nil))
	var resp struct {
		Perf struct {
			SlowQueries int `json:"slowQueries"`
		} `json:"perf"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Perf.SlowQueries != 75 {
		t.Errorf("health perf.slowQueries = %d, want 75", resp.Perf.SlowQueries)
	}
}

type headerOnlyWriter struct{ header http.Header }

func (w *headerOnlyWriter) Header() http.Header         { return w.header }
func (w *headerOnlyWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *headerOnlyWriter) WriteHeader(int)             {}
