package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mattn/go-sqlite3"
)

// The scalar subquery in the view runs once per real aggregate. A test can
// hold that scan open while other requests share the production-sized pool.
func comparisonCacheFixture(t *testing.T, scan func() int) *Server {
	t.Helper()
	conn, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "comparison.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(4)
	for range 4 {
		c, err := conn.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.Raw(func(driver any) error {
			return driver.(*sqlite3.SQLiteConn).RegisterFunc("comparison_scan", scan, false)
		}); err != nil {
			t.Fatal(err)
		}
	}
	return &Server{db: &DB{conn: conn, isV3: true}, cfg: &Config{}}
}

func seedComparisonCache(t *testing.T, s *Server) {
	t.Helper()
	mustExec(t, s.db, `CREATE TABLE observers(idx INTEGER PRIMARY KEY, id TEXT UNIQUE, name TEXT, iata TEXT, inactive INTEGER);
		CREATE TABLE receptions(transmission_id INTEGER, observer_idx INTEGER, timestamp INTEGER, direction TEXT, snr REAL, rssi REAL);
		CREATE VIEW observations AS SELECT * FROM receptions WHERE (SELECT comparison_scan())=1;
		INSERT INTO observers VALUES (1,'pin','Reference','PIN',0),(2,'east','East','  aaa ',0),
			(3,'west','West','BBB',0),(4,'unknown','Unknown',NULL,0);
		INSERT INTO receptions VALUES (1,1,?,'rx',3,-90),(1,2,?,'rx',7,-95)`, time.Now().Unix(), time.Now().Unix())
}

func getComparison(ctx context.Context, s *Server, ref, region string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/analytics/observer-comparison?ref="+url.QueryEscape(ref)+"&region="+url.QueryEscape(region), nil)
	s.handleObserverComparison(w, r.WithContext(ctx))
	return w
}

func checkCachedComparison(t *testing.T, w *httptest.ResponseRecorder, total int, peers ...string) {
	t.Helper()
	var got observerComparisonResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("comparison response: %d %s", w.Code, w.Body)
	}
	ids := make([]string, 0, len(got.Peers))
	for _, peer := range got.Peers {
		ids = append(ids, peer.ID)
	}
	if got.ReferenceTotal != total || got.Peers == nil || !slices.Equal(ids, peers) {
		t.Errorf("want reference total %d, peers %v; got %s", total, peers, w.Body)
	}
}

func TestObserverComparisonCacheRegionExpiryAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var scans atomic.Int32
		s := comparisonCacheFixture(t, func() int { scans.Add(1); return 1 })
		seedComparisonCache(t, s)
		get := func(ref, region string) *httptest.ResponseRecorder {
			return getComparison(context.Background(), s, ref, region)
		}
		checkCachedComparison(t, get("pin", " aaA "), 1, "east")
		mustExec(t, s.db, "INSERT INTO receptions VALUES (2,1,?,'rx',2,-90)", time.Now().Unix())
		checkCachedComparison(t, get("pin", "All"), 1, "east", "unknown", "west")
		checkCachedComparison(t, get("pin", "bbb, aaA"), 1, "east", "west")
		checkCachedComparison(t, get("pin", "missing"), 1)
		checkCachedComparison(t, get("pin", ""), 1, "east", "unknown", "west")
		if n := scans.Load(); n != 1 {
			t.Errorf("region toggles executed %d aggregates, want 1", n)
		}
		s.cfg = &Config{ObserverBlacklist: []string{"EAST"}}
		checkCachedComparison(t, get("pin", ""), 1, "unknown", "west")
		s.cfg = &Config{ObserverBlacklist: []string{"PIN"}}
		if w := get("pin", ""); w.Code != http.StatusNotFound {
			t.Fatalf("blacklisted cached reference: %d %s", w.Code, w.Body)
		}
		s.cfg = &Config{}
		mustExec(t, s.db, "UPDATE observers SET inactive=1 WHERE id='pin'")
		if w := get("pin", ""); w.Code != http.StatusNotFound {
			t.Fatalf("inactive cached reference: %d %s", w.Code, w.Body)
		}
		mustExec(t, s.db, "UPDATE observers SET inactive=0 WHERE id='pin'")
		time.Sleep(time.Minute)
		mustExec(t, s.db, "DROP VIEW observations")
		if w := get("pin", "aaa"); w.Code != http.StatusInternalServerError {
			t.Fatalf("expired aggregate failure: %d %s", w.Code, w.Body)
		}
		mustExec(t, s.db, "CREATE VIEW observations AS SELECT * FROM receptions WHERE (SELECT comparison_scan())=1")
		checkCachedComparison(t, get("pin", "aaa"), 2, "east")
		for i := range 32 {
			ref := fmt.Sprintf("receiver%02d", i)
			mustExec(t, s.db, "INSERT INTO observers(id) VALUES (?)", ref)
			if w := get(ref, ""); w.Code != http.StatusOK {
				t.Fatalf("fill %s: %d %s", ref, w.Code, w.Body)
			}
			time.Sleep(time.Millisecond)
		}
		before := scans.Load()
		get("receiver31", "")
		if scans.Load() != before {
			t.Error("inserting references evicted the newest result")
		}
		before = scans.Load()
		get("pin", "")
		if scans.Load() != before+1 {
			t.Error("old reference survived 32 newer fills")
		}
	})
}

func TestObserverComparisonCacheCoalescesOverlappingRegions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		entered := make(chan struct{})
		var scans atomic.Int32
		s := comparisonCacheFixture(t, func() int {
			if scans.Add(1) == 1 {
				close(entered)
			}
			<-release
			return 1
		})
		seedComparisonCache(t, s)
		ctx, cancel := context.WithCancel(context.Background())
		leader := make(chan struct{})
		go func() { getComparison(ctx, s, "pin", "AAA"); close(leader) }()
		<-entered
		regions := []string{"BBB", "AAA", "", "BBB", "AAA", "", "BBB"}
		responses := make([]*httptest.ResponseRecorder, len(regions))
		var followers sync.WaitGroup
		for i, region := range regions {
			followers.Go(func() { responses[i] = getComparison(context.Background(), s, "pin", region) })
		}
		// Every follower is now waiting while the initiating scan is blocked.
		synctest.Wait()
		cancel()
		close(release)
		followers.Wait()
		<-leader
		for i, region := range regions {
			switch region {
			case "AAA":
				checkCachedComparison(t, responses[i], 1, "east")
			case "BBB":
				checkCachedComparison(t, responses[i], 1, "west")
			default:
				checkCachedComparison(t, responses[i], 1, "east", "unknown", "west")
			}
		}
		if n := scans.Load(); n != 1 {
			t.Errorf("8 overlapping regional requests executed %d aggregates, want 1", n)
		}
	})
}

func TestObserverComparisonCacheReservesPoolForOtherReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var scans atomic.Int32
		s := comparisonCacheFixture(t, func() int { scans.Add(1); <-release; return 1 })
		seedComparisonCache(t, s)
		var group sync.WaitGroup
		responses := make([]*httptest.ResponseRecorder, 8)
		for i := range responses {
			ref := fmt.Sprintf("receiver%d", i)
			mustExec(t, s.db, "INSERT INTO observers(id) VALUES (?)", ref)
		}
		for i := range responses {
			group.Go(func() { responses[i] = getComparison(context.Background(), s, fmt.Sprintf("receiver%d", i), "") })
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var n int
		if inUse := s.db.conn.Stats().InUse; inUse >= 4 {
			t.Errorf("all %d readers held by comparison scans; unrelated read has no connection", inUse)
		} else if err := s.db.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM observers").Scan(&n); err != nil || n != 12 {
			t.Errorf("unrelated read during 8 distinct cold requests: count=%d, err=%v", n, err)
		}
		// All eight distinct requests fit in the shared queue and a slot
		// becomes available before the queue deadline.
		close(release)
		group.Wait()
		for _, w := range responses {
			if w.Code != http.StatusOK {
				t.Errorf("cold comparison with room to wait: %d %s", w.Code, w.Body)
			}
		}
		if n := scans.Load(); int(n) != len(responses) {
			t.Errorf("distinct requests ran %d scans, want %d", n, len(responses))
		}
	})
}

func TestObserverComparisonSharesReadersWithNodeReach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var scans atomic.Int32
		s := comparisonCacheFixture(t, func() int { scans.Add(1); <-release; return 1 })
		seedComparisonCache(t, s)
		node := pk64("01fa")
		mustExec(t, s.db, `CREATE TABLE nodes(public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL, last_seen TEXT, first_seen TEXT, advert_count INTEGER);
			CREATE TABLE transmissions(id INTEGER PRIMARY KEY, from_pubkey TEXT, payload_type INTEGER, route_type INTEGER);
			CREATE TABLE neighbor_edges(node_a TEXT, node_b TEXT);
			ALTER TABLE receptions ADD COLUMN path_json TEXT DEFAULT '["01FA"]';
			INSERT INTO transmissions VALUES (1,'',5,1);
			INSERT INTO nodes(public_key,name,role) VALUES (?,'Target','repeater')`, node)
		s.store = newTestStoreWithDB(t, s.db, s.cfg)

		reach := make(chan *httptest.ResponseRecorder, 2)
		for days := 1; days <= 2; days++ {
			go func() { reach <- serveReach(s, fmt.Sprintf("/api/nodes/%s/reach?days=%d", node, days)) }()
		}
		synctest.Wait()
		if n := scans.Load(); n != 2 {
			t.Fatalf("expected two real reach scans in SQLite, got %d", n)
		}

		// A region switch cancels the first caller while another caller
		// still wants the same cold pin. Neither should take a third reader.
		ctx, cancel := context.WithCancel(context.Background())
		leader := make(chan *httptest.ResponseRecorder, 1)
		go func() { leader <- getComparison(ctx, s, "pin", "AAA") }()
		synctest.Wait()
		peer := make(chan *httptest.ResponseRecorder, 1)
		go func() { peer <- getComparison(context.Background(), s, "pin", "BBB") }()
		synctest.Wait()
		cancel()
		if w := <-leader; w.Body.Len() != 0 {
			t.Errorf("disconnected caller received %s", w.Body)
		}
		if n := scans.Load(); n != 2 {
			t.Errorf("mixed requests started %d scans while both reach readers were busy, want 2", n)
		}
		// Hold both ordinary connections simultaneously and use their real
		// indexes while the cold scans remain stopped inside SQLite.
		probe, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
		func() {
			defer stop()
			for i := 1; i <= 2; i++ {
				c, err := s.db.conn.Conn(probe)
				if err != nil {
					t.Errorf("ordinary reader %d could not acquire a connection: %v", i, err)
					return
				}
				defer c.Close()
				var id int
				if err := c.QueryRowContext(probe, "SELECT idx FROM observers WHERE id='pin'").Scan(&id); err != nil || id != 1 {
					t.Errorf("ordinary reader %d: id=%d, error=%v", i, id, err)
				}
			}
		}()
		unblock()
		for range 2 {
			if w := <-reach; w.Code != http.StatusOK {
				t.Fatalf("reach: %d %s", w.Code, w.Body)
			}
		}
		checkCachedComparison(t, <-peer, 1, "west")
		if n := scans.Load(); n != 3 {
			t.Fatalf("two reach reports and a shared reference ran %d scans, want 3", n)
		}
	})
}

func TestObserverComparisonColdQueueDeadlineAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		s := comparisonCacheFixture(t, func() int { <-release; return 1 })
		seedComparisonCache(t, s)
		var scans sync.WaitGroup
		for _, ref := range []string{"pin", "west"} {
			scans.Go(func() { getComparison(context.Background(), s, ref, "") })
		}
		synctest.Wait()
		started := time.Now()
		w := getComparison(context.Background(), s, "east", "BBB")
		if elapsed := time.Since(started); elapsed != 3*time.Second || w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" {
			t.Errorf("queued comparison: wait %v, HTTP %d, Retry-After %q", elapsed, w.Code, w.Header().Get("Retry-After"))
		}
		unblock()
		scans.Wait()
		checkCachedComparison(t, getComparison(context.Background(), s, "east", "BBB"), 1, "west")
	})
}

func TestObserverComparisonScanDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := comparisonCacheFixture(t, func() int { return 1 })
		seedComparisonCache(t, s)
		// Delay SQL on the real pool without sleeping inside a SQLite
		// callback, which the driver cannot interrupt before it returns.
		run := func(ref string, delay time.Duration) (*observerComparisonResponse, error) {
			var readers []*sql.Conn
			for range 4 {
				c, err := s.db.conn.Conn(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				readers = append(readers, c)
			}
			released := make(chan struct{})
			time.AfterFunc(delay, func() {
				for _, c := range readers {
					c.Close()
				}
				close(released)
			})
			result, err := s.cachedObserverComparison(context.Background(), ref)
			<-released
			return result, err
		}
		if got, err := run("pin", 35*time.Second); err != nil || got == nil || got.ReferenceTotal != 1 {
			t.Errorf("35-second cold scan: result %v, error %v", got, err)
		}
		if _, err := run("east", time.Minute); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("scan exceeding the server write deadline: %v", err)
		}
		checkCachedComparison(t, getComparison(context.Background(), s, "east", "BBB"), 1, "west")
	})
}

func TestObserverComparisonPanicReleasesFlightAndReader(t *testing.T) {
	s := comparisonCacheFixture(t, func() int { return 1 })
	seedComparisonCache(t, s)
	db := s.db
	s.db = nil // Fail inside the detached scan, after it takes a slot.
	for range 2 {
		if result, err := s.cachedObserverComparison(context.Background(), "pin"); err == nil || result != nil {
			t.Fatalf("panicking scan returned result %v, error %v", result, err)
		}
	}
	s.db = db
	checkCachedComparison(t, getComparison(context.Background(), s, "pin", "AAA"), 1, "east")
}
