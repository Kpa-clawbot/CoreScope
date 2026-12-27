package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/meshcore-analyzer/dbx"
	"github.com/meshcore-analyzer/dbx/dbxtest"
)

// fakeRetryClock is an insertRetrier clock that only moves when the retrier
// sleeps, and records each sleep.
type fakeRetryClock struct {
	at     time.Time
	sleeps []time.Duration
}

func (c *fakeRetryClock) retrier() insertRetrier {
	return insertRetrier{
		now:   func() time.Time { return c.at },
		sleep: func(d time.Duration) { c.sleeps = append(c.sleeps, d); c.at = c.at.Add(d) },
	}
}

func (c *fakeRetryClock) slept() time.Duration {
	var total time.Duration
	for _, d := range c.sleeps {
		total += d
	}
	return total
}

// errConnRefused is what a dial to a stopped Postgres returns, wrapped the way
// InsertTransmission wraps it.
func errConnRefused() error {
	return fmt.Errorf("insert transmission: %w", &net.OpError{
		Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED),
	})
}

func TestInsertRetryHoldsUntilInsertSucceeds(t *testing.T) {
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	var giveUps atomic.Int64
	calls := 0
	isNew, err := clock.retrier().hold("test", errConnRefused(), &giveUps, func() (bool, error) {
		if calls++; calls <= 3 {
			return false, errConnRefused()
		}
		return true, nil
	})
	if err != nil || !isNew {
		t.Fatalf("hold = %v, %v; want true, nil", isNew, err)
	}
	if calls != 4 || giveUps.Load() != 0 {
		t.Errorf("calls=%d giveUps=%d, want 4 and 0", calls, giveUps.Load())
	}
	want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second}
	if fmt.Sprint(clock.sleeps) != fmt.Sprint(want) {
		t.Errorf("backoff = %v, want %v", clock.sleeps, want)
	}
}

func TestInsertRetryGivesUpAfterConnectWait(t *testing.T) {
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	var giveUps atomic.Int64
	calls := 0
	isNew, err := clock.retrier().hold("test", errConnRefused(), &giveUps, func() (bool, error) {
		calls++
		return true, errConnRefused()
	})
	if isNew || !errors.Is(err, errInsertGaveUp) || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("hold = %v, %v; want false and errInsertGaveUp wrapping the last error", isNew, err)
	}
	if giveUps.Load() != 1 {
		t.Errorf("giveUps = %d, want 1", giveUps.Load())
	}
	if clock.slept() != dbx.ConnectWait {
		t.Errorf("held for %s, want exactly %s", clock.slept(), dbx.ConnectWait)
	}
	// 250ms, 500ms, 1s, 2s, 4s, then 5s four times and the 2.25s that is left.
	if calls != 10 {
		t.Errorf("attempts = %d, want 10", calls)
	}
	for _, d := range clock.sleeps {
		if d > insertRetryBackoffMax {
			t.Errorf("slept %s, over the %s cap", d, insertRetryBackoffMax)
		}
	}
}

// An attempt that itself takes long (a dial timing out) uses up the hold: the
// deadline is on the clock, not on a count of attempts.
func TestInsertRetryDeadlineCountsAttemptTime(t *testing.T) {
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	var giveUps atomic.Int64
	calls := 0
	_, err := clock.retrier().hold("test", errConnRefused(), &giveUps, func() (bool, error) {
		calls++
		clock.at = clock.at.Add(20 * time.Second)
		return false, errConnRefused()
	})
	if !errors.Is(err, errInsertGaveUp) || giveUps.Load() != 1 || calls != 2 {
		t.Fatalf("err=%v giveUps=%d calls=%d, want a give-up after 2 attempts", err, giveUps.Load(), calls)
	}
}

func TestInsertRetryStopsOnNonTransientError(t *testing.T) {
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	var giveUps atomic.Int64
	refused := errors.New("permission denied for table transmissions")
	calls := 0
	_, err := clock.retrier().hold("test", errConnRefused(), &giveUps, func() (bool, error) {
		calls++
		return false, refused
	})
	if !errors.Is(err, refused) || errors.Is(err, errInsertGaveUp) {
		t.Fatalf("err = %v, want the non-transient error itself", err)
	}
	if calls != 1 || giveUps.Load() != 0 {
		t.Errorf("calls=%d giveUps=%d, want 1 and 0", calls, giveUps.Load())
	}
}

// SQLite's errors are never held: none is a connection error, including one
// that carries a system errno.
func TestInsertRetryNeverHoldsSQLiteErrors(t *testing.T) {
	for _, err := range []error{
		sqlite3.Error{Code: sqlite3.ErrBusy},
		sqlite3.Error{Code: sqlite3.ErrLocked},
		sqlite3.Error{Code: sqlite3.ErrIoErr, SystemErrno: syscall.ECONNRESET},
		sqlite3.Error{Code: sqlite3.ErrCantOpen, SystemErrno: syscall.ECONNREFUSED},
		errors.New("sql: database is closed"),
	} {
		if dbx.IsTransientConnError(fmt.Errorf("insert transmission: %w", err)) {
			t.Errorf("%v is classified as a transient connection error", err)
		}
	}

	// And through handleMessage: a store whose insert fails returns at once.
	store := newTestStore(t)
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	swapInsertRetry(t, clock.retrier())
	store.db.Close()
	handleMessage(store, "test", MQTTSource{Name: "test"}, retryTestPacket(), nil, nil, &Config{})
	if len(clock.sleeps) != 0 || store.Stats.InsertRetryGiveUps.Load() != 0 {
		t.Errorf("sqlite insert error was held: sleeps=%v giveUps=%d", clock.sleeps, store.Stats.InsertRetryGiveUps.Load())
	}
}

func swapInsertRetry(t *testing.T, r insertRetrier) {
	t.Helper()
	old := insertRetry
	insertRetry = r
	t.Cleanup(func() { insertRetry = old })
}

// retryTestPacket is an ADVERT, so that handleMessage also has node writes to
// do after the insert.
func retryTestPacket() *mockMessage {
	rawHex := "120046D62DE27D4C5194D7821FC5A34A45565DCC2537B300B9AB6275255CEFB65D840CE5C169C94C9AED39E8BCB6CB6EB0335497A198B33A1A610CD3B03D8DCFC160900E5244280323EE0B44CACAB8F02B5B38B91CFA18BD067B0B5E63E94CFC85F758A8530B9240933402E0E6B8F84D5252322D52"
	return &mockMessage{topic: "meshcore/SJC/obs1/packets", payload: []byte(`{"raw":"` + rawHex + `","origin":"myobs"}`)}
}

// cuttableProxy forwards TCP to target and can be cut (listener closed, open
// connections dropped: what a stopped Postgres looks like to its clients) and
// restored on the same port.
type cuttableProxy struct {
	t      *testing.T
	addr   string
	target string

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]struct{}
}

func newCuttableProxy(t *testing.T, target string) *cuttableProxy {
	t.Helper()
	p := &cuttableProxy{t: t, target: target, conns: map[net.Conn]struct{}{}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.addr = ln.Addr().String()
	p.serve(ln)
	t.Cleanup(p.cut)
	return p
}

func (p *cuttableProxy) serve(ln net.Listener) {
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.forward(ln, c)
		}
	}()
}

func (p *cuttableProxy) forward(ln net.Listener, client net.Conn) {
	upstream, err := net.DialTimeout("tcp", p.target, 5*time.Second)
	if err != nil {
		client.Close()
		return
	}
	p.mu.Lock()
	if p.ln != ln { // cut while dialing
		p.mu.Unlock()
		client.Close()
		upstream.Close()
		return
	}
	p.conns[client] = struct{}{}
	p.conns[upstream] = struct{}{}
	p.mu.Unlock()
	go func() { io.Copy(upstream, client); upstream.Close() }()
	io.Copy(client, upstream)
	client.Close()
}

func (p *cuttableProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
	for c := range p.conns {
		c.Close()
		delete(p.conns, c)
	}
}

func (p *cuttableProxy) restore() {
	p.t.Helper()
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		p.t.Errorf("proxy: listening on %s again: %v", p.addr, err)
		return
	}
	p.serve(ln)
}

// openProxiedPostgresStore opens a Postgres store, in a throwaway schema,
// whose connections go through a cuttableProxy. Skips without
// $CORESCOPE_TEST_PG_DSN.
func openProxiedPostgresStore(t *testing.T) (*Store, *cuttableProxy) {
	t.Helper()
	scoped := dbxtest.OpenPostgres(t) // direct connection; owns the schema
	var schema string
	if err := scoped.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("CORESCOPE_TEST_PG_DSN"))
	if err != nil || !dbx.IsPostgresURL(u.String()) {
		t.Fatal("CORESCOPE_TEST_PG_DSN must be a postgres:// URL for this test")
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	proxy := newCuttableProxy(t, net.JoinHostPort(u.Hostname(), port))
	u.Host = proxy.addr
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := OpenPostgresStore(u.String(), filepath.Join(t.TempDir(), "meshcore.db"), 300)
	if err != nil {
		t.Fatalf("OpenPostgresStore through the proxy: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, proxy
}

// A packet that arrives while Postgres is unreachable is held and stored once
// Postgres is back, with its observer and node.
func TestHandleMessageHoldsPacketWhilePostgresIsDown(t *testing.T) {
	store, proxy := openProxiedPostgresStore(t)
	proxy.cut()

	done := make(chan struct{})
	go func() {
		defer close(done)
		handleMessage(store, "test", MQTTSource{Name: "test"}, retryTestPacket(), nil, nil, &Config{})
	}()
	select {
	case <-done:
		t.Fatal("handleMessage returned while Postgres was unreachable: the packet was not held")
	case <-time.After(1500 * time.Millisecond):
	}
	proxy.restore()
	select {
	case <-done:
	case <-time.After(dbx.ConnectWait + 10*time.Second):
		t.Fatal("handleMessage did not return after Postgres came back")
	}

	var tx, obsWithObserver, nodes int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&tx); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM observations WHERE observer_idx IS NOT NULL`).Scan(&obsWithObserver); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&nodes); err != nil {
		t.Fatal(err)
	}
	if tx != 1 || obsWithObserver != 1 || nodes != 1 {
		t.Errorf("after the outage: transmissions=%d observations with an observer=%d nodes=%d, want 1 of each", tx, obsWithObserver, nodes)
	}
	if n := store.Stats.InsertRetryGiveUps.Load(); n != 0 {
		t.Errorf("InsertRetryGiveUps = %d, want 0", n)
	}
}

// Postgres staying down for the whole hold drops the packet, counts it, and
// leaves the ingestor able to store the next one.
func TestHandleMessageGivesUpWhenPostgresStaysDown(t *testing.T) {
	store, proxy := openProxiedPostgresStore(t)
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	swapInsertRetry(t, clock.retrier())
	proxy.cut()

	handleMessage(store, "test", MQTTSource{Name: "test"}, retryTestPacket(), nil, nil, &Config{})
	if n := store.Stats.InsertRetryGiveUps.Load(); n != 1 {
		t.Errorf("InsertRetryGiveUps = %d, want 1", n)
	}
	if clock.slept() != dbx.ConnectWait {
		t.Errorf("held for %s, want %s", clock.slept(), dbx.ConnectWait)
	}

	proxy.restore()
	var tx int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&tx); err != nil {
		t.Fatal(err)
	}
	if tx != 0 {
		t.Errorf("transmissions = %d after a give-up, want 0", tx)
	}
	handleMessage(store, "test", MQTTSource{Name: "test"}, retryTestPacket(), nil, nil, &Config{})
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&tx); err != nil {
		t.Fatal(err)
	}
	if tx != 1 || store.Stats.InsertRetryGiveUps.Load() != 1 {
		t.Errorf("after recovery: transmissions=%d giveUps=%d, want 1 and 1", tx, store.Stats.InsertRetryGiveUps.Load())
	}
}
