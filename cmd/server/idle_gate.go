package main

import (
	"sync/atomic"
	"time"
)

// idleGate is analytics.pauseWhenIdle for one background snapshot: a tick with
// no read since the previous compute is skipped and the gate is paused; the
// next read is served the existing snapshot and has the loop recompute at
// once. With pauseWhenIdle off it never pauses.
type idleGate struct {
	pauseWhenIdle    bool
	readSinceCompute atomic.Bool
	paused           atomic.Bool
	kick             chan struct{} // buffered(1): a paused snapshot was read
}

func newIdleGate(pauseWhenIdle bool) *idleGate {
	return &idleGate{pauseWhenIdle: pauseWhenIdle, kick: make(chan struct{}, 1)}
}

// idleGate returns a gate that follows the store's configuration.
func (s *PacketStore) idleGate() *idleGate {
	return newIdleGate(s.config.AnalyticsPauseWhenIdle())
}

// markRead counts a read. Never blocks; a no-op on a nil gate and when
// pauseWhenIdle is off.
func (g *idleGate) markRead() {
	if g == nil || !g.pauseWhenIdle {
		return
	}
	g.readSinceCompute.Store(true)
	if g.paused.Load() {
		select {
		case g.kick <- struct{}{}:
		default: // a refresh is already queued
		}
	}
}

// skipTick reports whether to skip a periodic compute, and pauses if so.
func (g *idleGate) skipTick() bool {
	if g.pauseWhenIdle && !g.readSinceCompute.Load() {
		g.paused.Store(true)
		return true
	}
	return false
}

// computing marks the start of a compute: reads from here on count towards
// the next tick.
func (g *idleGate) computing() {
	g.readSinceCompute.Store(false)
	g.paused.Store(false)
}

// loop runs compute every interval, once when loaded closes (nil: never) and
// when a paused snapshot is read, until stop closes.
func (g *idleGate) loop(interval time.Duration, loaded, stop <-chan struct{}, compute func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-loaded:
			loaded = nil // once
		case <-t.C:
			if g.skipTick() {
				continue
			}
		case <-g.kick:
			if !g.paused.Load() {
				continue
			}
			t.Reset(interval)
		case <-stop:
			return
		}
		g.computing()
		compute()
	}
}
