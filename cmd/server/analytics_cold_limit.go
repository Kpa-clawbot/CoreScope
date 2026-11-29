package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Cold Reach reports and observer comparisons share half the SQLite read
// pool. Only their distinct cache misses need admission. Followers wait on
// the existing computation and queued leaders hold no database connection.
//
// Design and tests by dborup (dborup/CoreScope@195ec4c3), reviewing #2127.
const (
	coldScanLimit             = 2
	coldScanQueueWait         = 3 * time.Second
	coldScanRetryAfterSeconds = 2
	coldScanWaiterLimit       = 8
)

// errColdScanBusy is returned by coldScanLimiter.acquire when the limiter
// has a full queue or stayed saturated for the whole queue wait. The handler
// maps it to 429.
// singleflight does not keep errors, so the next request recomputes.
var errColdScanBusy = errors.New("analytics readers are busy")

// coldScanLimiter is a counting semaphore with a bounded queue count/wait, plus
// counters read by the tests. Usable as a zero value: the slot channel is
// built on first use, so every Server (including the ones tests assemble by
// hand) gets the limit without a constructor.
type coldScanLimiter struct {
	mu       sync.Mutex
	sem      chan struct{} // buffered to the limit; one slot per in-flight scan
	admitted chan struct{} // one admission per active or queued leader
	lim      int           // <=0 → coldScanLimit
	wait     time.Duration // <=0 → coldScanQueueWait
	hook     func()        // test injection, run just after a slot is taken

	inflight atomic.Int64  // slots currently held
	peak     atomic.Int64  // high-water mark of inflight
	acquired atomic.Uint64 // slots handed out
	rejected atomic.Uint64 // requests shed with errColdScanBusy
	canceled atomic.Uint64 // waiters whose context ended while queued
}

// configure replaces the limiter's capacity, queue wait and acquire hook.
// Test setup only: call it before any request can acquire, since holders
// release into the channel it installs. limit <= 0 and wait <= 0 fall back to
// the package defaults; hook is nil in production.
func (l *coldScanLimiter) configure(limit int, wait time.Duration, hook func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lim, l.wait, l.hook, l.sem, l.admitted = limit, wait, hook, nil, nil
}

// slots returns the lazily built slot and queue channels, wait and hook.
func (l *coldScanLimiter) slots() (chan struct{}, chan struct{}, time.Duration, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sem == nil {
		n := l.lim
		if n <= 0 {
			n = coldScanLimit
		}
		l.sem = make(chan struct{}, n)
		l.admitted = make(chan struct{}, n+coldScanWaiterLimit)
	}
	w := l.wait
	if w <= 0 {
		w = coldScanQueueWait
	}
	return l.sem, l.admitted, w, l.hook
}

// reserve bounds active and waiting work before a comparison publishes its
// per-reference flight or spawns a worker. The flight keeps its reservation
// until its entry is removed, including when its wait times out.
func (l *coldScanLimiter) reserve() bool {
	_, admitted, _, _ := l.slots()
	select {
	case admitted <- struct{}{}:
		return true
	default:
		l.rejected.Add(1)
		return false
	}
}

func (l *coldScanLimiter) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !l.reserve() {
		return errColdScanBusy
	}
	err := l.waitForSlot(ctx)
	if err != nil {
		l.finish(false)
	}
	return err
}

func (l *coldScanLimiter) waitForSlot(ctx context.Context) error {
	sem, _, wait, hook := l.slots()
	// Fast path: a free slot is taken without arming a timer.
	select {
	case sem <- struct{}{}:
		l.took(hook)
		return nil
	default:
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case sem <- struct{}{}:
		l.took(hook)
		return nil
	case <-ctx.Done():
		l.canceled.Add(1)
		return ctx.Err()
	case <-t.C:
		l.rejected.Add(1)
		return errColdScanBusy
	}
}

// took records a handed-out slot and runs the test hook, if any, outside the
// limiter's mutex.
func (l *coldScanLimiter) took(hook func()) {
	l.acquired.Add(1)
	n := l.inflight.Add(1)
	for {
		p := l.peak.Load()
		if n <= p || l.peak.CompareAndSwap(p, n) {
			break
		}
	}
	if hook != nil {
		hook()
	}
}

// release returns a slot obtained by acquire.
func (l *coldScanLimiter) release() {
	l.finish(true)
}

// finish returns a reservation and, if its wait succeeded, the scan slot.
func (l *coldScanLimiter) finish(hasSlot bool) {
	sem, admitted, _, _ := l.slots()
	if hasSlot {
		l.inflight.Add(-1)
		<-sem
	}
	<-admitted
}

func (l *coldScanLimiter) peakInflight() int64   { return l.peak.Load() }
func (l *coldScanLimiter) acquiredCount() uint64 { return l.acquired.Load() }
func (l *coldScanLimiter) rejectedCount() uint64 { return l.rejected.Load() }
func (l *coldScanLimiter) canceledCount() uint64 { return l.canceled.Load() }

// writeReachColdBusy429 sheds a cold reach request that could not get a slot.
// 429 (not 503) because the server is healthy and the work is rate-limited;
// Retry-After tells a well-behaved client how long to back off.
func writeReachColdBusy429(w http.ResponseWriter) {
	ra := strconv.Itoa(coldScanRetryAfterSeconds)
	w.Header().Set("Retry-After", ra)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"error":"reach is busy computing other reports","retryAfter":` + ra + `}`))
}
