package main

// Database health for /api/healthz.
//
// The server keeps answering from memory while its database is down, so the
// endpoint keeps its 200 and reports the database in a field instead. That
// field is the result of a probe run here, in the background, every
// dbHealthInterval: a request reads the last result and never asks the
// database for it, so the field costs the database the same (one trivial
// statement per interval) at any request rate and never delays the answer.
//
// The probe goes through the main pool, as requests do, so it reports what
// they would meet: a database that answers, one that cannot be reached, or a
// pool with no connection to spare. It has no connection of its own. That
// would take one of the pool's connections away from requests for good (or
// be a third Postgres open, which the read-only invariant forbids), and a
// single long-lived connection fails in ways that are not an outage (an idle
// timeout, a terminated session), so its failures would have to be checked
// through the pool anyway.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// Values of the db field of /api/healthz: fixed words, never an error text.
const (
	// dbStateOK: the database answered the last probe.
	dbStateOK = "ok"
	// dbStateBusy: every connection of the pool stayed in use for the whole
	// probe, so the database was not asked. Requests that need the database
	// are waiting for a connection too: it is slow, or it has stopped
	// answering the queries that hold the connections (askDatabase).
	dbStateBusy = "busy"
	// dbStateUnreachable: the probe failed (no connection could be made, or
	// it was lost) or got no answer within dbHealthTimeout. Also reported
	// while no probe result is recent enough to go by (healthState).
	dbStateUnreachable = "unreachable"
)

// Timing of the probe. Variables so tests can shorten them.
var (
	// dbHealthInterval is how often the database is probed. Monitors poll
	// every 10 to 60 seconds, so 5 gives each of them a state from its own
	// polling period, for 12 trivial statements a minute.
	dbHealthInterval = 5 * time.Second
	// dbHealthTimeout bounds one probe: the wait for a pool connection, a
	// new connection (TLS and authentication included) and the answer. It is
	// the bound the endpoint's other database read already has
	// (pgIngestorStatsTimeout), and leaves each probe done well before the
	// next is due.
	dbHealthTimeout = 2 * time.Second
	// dbHealthLogEvery rate-limits the log line of a failing probe.
	dbHealthLogEvery = time.Minute
)

// dbHealthMaxAge is how long a probe's result is reported. A healthy probe
// refreshes it every interval, a failing one within an interval and a
// timeout; the second interval lets one late tick pass.
func dbHealthMaxAge() time.Duration { return 2*dbHealthInterval + dbHealthTimeout }

// dbHealth is the result of the last probe of a DB. The zero value is a
// database that has not been probed.
type dbHealth struct {
	mu      sync.Mutex
	state   string    // of the last finished probe; "" before the first
	checked time.Time // when that probe finished
	lastOK  time.Time // when the database last answered a probe
	probes  int       // probes started; read by tests

	failedAt time.Time // when the current run of failed probes began
	loggedAt time.Time // when a failed probe was last logged
	logged   bool      // a probe of the current run was logged, so its end will be
}

// healthState returns the db field of /api/healthz and when the database last
// answered a probe (zero: not since the server started). It only reads the
// last result.
//
// A result older than dbHealthMaxAge is not reported: the probe that should
// have replaced it is stuck in the driver (SQLite on storage that hangs), or
// none runs. Without a recent answer the database is unreachable as far as
// this server knows, and that covers a DB that was never probed, or is nil.
func (db *DB) healthState() (state string, lastOK time.Time) {
	if db == nil {
		return dbStateUnreachable, time.Time{}
	}
	h := &db.health
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state == "" || time.Since(h.checked) > dbHealthMaxAge() {
		return dbStateUnreachable, h.lastOK
	}
	return h.state, h.lastOK
}

// runHealthProbe probes the database once before it returns, so the server
// has a state when it starts to serve, and then every dbHealthInterval until
// ctx is done. The returned channel is closed when the last probe has ended.
func (db *DB) runHealthProbe(ctx context.Context) <-chan struct{} {
	db.probeHealth(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(dbHealthInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				db.probeHealth(ctx)
			}
		}
	}()
	return done
}

// probeHealth asks the database once and records the answer. The reason for
// a failure goes to the log only, at most once per dbHealthLogEvery.
func (db *DB) probeHealth(ctx context.Context) {
	h := &db.health
	h.mu.Lock()
	h.probes++
	h.mu.Unlock()

	state, err := db.askDatabase(ctx)
	if ctx.Err() != nil {
		return // the server is stopping: this says nothing about the database
	}
	if line := h.record(state, err, time.Now()); line != "" {
		log.Print(line)
	}
}

// askDatabase runs one trivial statement through the pool, giving up after
// dbHealthTimeout. On Postgres any statement needs the server. On SQLite the
// statement reads the schema table, because one without a table reads nothing
// of the database. It reads through a connection the pool already holds,
// which keeps its file open: a database file that is moved or deleted under
// the server still answers, and is not reported.
func (db *DB) askDatabase(ctx context.Context) (state string, err error) {
	ctx, cancel := context.WithTimeout(ctx, dbHealthTimeout)
	defer cancel()
	query := db.sqlFor(`SELECT COUNT(*) FROM sqlite_master`, `SELECT 1`)
	ask := func() error {
		var n int
		return db.conn.QueryRowContext(ctx, query).Scan(&n)
	}

	pool := db.conn.Stats()
	full := pool.MaxOpenConnections > 0 && pool.InUse >= pool.MaxOpenConnections
	err = ask()
	// A pooled connection can have died since its last use (a session
	// terminated on the server, Postgres restarted): its next statement fails
	// once, and the pool drops it. One dead connection is not an outage, so a
	// failure that came back at once on a pooled connection is asked again,
	// on the next one or a new one.
	if err != nil && pool.Idle > 0 && ctx.Err() == nil {
		err = ask()
	}
	switch {
	case err == nil:
		return dbStateOK, nil
	case full && errors.Is(err, context.DeadlineExceeded):
		// The probe queued for a connection and none came free, so it did
		// not ask. That is a busy pool. It is also all that can be seen of a
		// database that stopped answering once every connection hangs on it:
		// most queries carry no deadline, and a dial that hangs counts as a
		// connection in use. Without a connection the probe cannot tell the
		// two apart, which is why monitors alert on anything but ok.
		return dbStateBusy, fmt.Errorf("all %d pool connections stayed in use for %s, so the database was not asked", pool.MaxOpenConnections, dbHealthTimeout)
	default:
		return dbStateUnreachable, err
	}
}

// record stores a probe's result and returns the line to log for it, if any.
//
// An unreachable database stays unreachable until it answers: during an
// outage the pool fills up with requests that wait for it, and a probe that
// then finds no free connection has not learned that the outage is over.
//
// Failures are logged when a run of them starts and at most once per
// dbHealthLogEvery, so a database that flaps cannot flood the log; the end of
// a run is logged only if the run was.
func (h *dbHealth) record(state string, err error, now time.Time) (line string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if state == dbStateBusy && h.state == dbStateUnreachable {
		state = dbStateUnreachable
	}
	wasOK := h.state == dbStateOK || h.state == ""
	h.state, h.checked = state, now

	if state == dbStateOK {
		h.lastOK = now
		if !h.logged {
			return ""
		}
		h.logged = false
		return fmt.Sprintf("[db] health: ok again after %s", now.Sub(h.failedAt).Round(time.Second))
	}
	if wasOK {
		h.failedAt = now
	}
	if !h.loggedAt.IsZero() && now.Sub(h.loggedAt) < dbHealthLogEvery {
		return ""
	}
	h.loggedAt, h.logged = now, true
	line = fmt.Sprintf("[db] health: %s: %v", state, err)
	if since := now.Sub(h.failedAt).Round(time.Second); since > 0 {
		line += fmt.Sprintf(" (not ok for %s)", since)
	}
	return line
}
