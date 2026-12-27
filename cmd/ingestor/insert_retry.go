package main

import (
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/meshcore-analyzer/dbx"
)

const (
	insertRetryBackoffStart = 250 * time.Millisecond
	insertRetryBackoffMax   = 5 * time.Second
)

// errInsertGaveUp marks an insert that was held for dbx.ConnectWait and never
// got through. The caller skips the packet's other writes: the database that
// refused the packet for that long refuses them too.
var errInsertGaveUp = errors.New("database unreachable")

// insertRetrier holds a packet whose insert failed because the database could
// not be reached (dbx.IsTransientConnError: a Postgres restart, a failover, a
// dropped network path) and retries it, instead of letting the ingest buffer
// drain its jobs into errors. now and sleep are fields so tests run on a fake
// clock.
//
// The hold blocks the ingest buffer's only consumer, which is the point: the
// packets behind this one wait in the buffer, in order, and the buffer's own
// bound (Submit drops and counts when full) limits the memory.
type insertRetrier struct {
	now   func() time.Time
	sleep func(time.Duration)
}

// insertRetry is the retrier handleMessage uses.
var insertRetry = insertRetrier{now: time.Now, sleep: time.Sleep}

// insertTransmissionHolding is store.InsertTransmission that rides out an
// unreachable database. beforeRetry, when not nil, runs before each retry: it
// redoes what the insert depends on and that failed with it.
//
// A first attempt that succeeds, or fails for any other reason, costs nothing
// beyond the call itself.
//
// The result is true when any attempt created the transmission row, also when
// the hold ends in an error. InsertTransmission can create the row and then
// lose the connection under the observation insert; the retry finds the row by
// hash and reports false, and the caller would skip what it does once per new
// transmission (the advert count). That retry also adds one to
// Stats.DuplicateTransmissions for a packet that is not a duplicate, which is
// accepted: an outage miscounts by at most the one held packet.
func (r insertRetrier) insertTransmissionHolding(store *Store, tag string, data *PacketData, beforeRetry func()) (bool, error) {
	created, err := store.InsertTransmission(data)
	if err == nil || !dbx.IsTransientConnError(err) {
		return created, err
	}
	_, err = r.hold(tag, err, &store.Stats.InsertRetryGiveUps, func() (bool, error) {
		if beforeRetry != nil {
			beforeRetry()
		}
		isNew, err := store.InsertTransmission(data)
		created = created || isNew
		return isNew, err
	})
	return created, err
}

// hold retries attempt after firstErr, a transient connection error, with
// backoff (250 ms doubling, capped at 5 s) until it succeeds, fails with an
// error that is not transient, or dbx.ConnectWait has passed since the hold
// began. The last sleep is cut short so that the final attempt runs at the
// deadline. It logs when the hold starts and when it ends, not per attempt,
// and counts a hold that ran out in giveUps.
func (r insertRetrier) hold(tag string, firstErr error, giveUps *atomic.Int64, attempt func() (bool, error)) (bool, error) {
	start := r.now()
	deadline := start.Add(dbx.ConnectWait)
	log.Printf("MQTT [%s] database unreachable, holding packet and retrying for up to %s: %v", tag, dbx.ConnectWait, firstErr)
	delay := insertRetryBackoffStart
	err := firstErr
	for attempts := 1; ; attempts++ {
		left := deadline.Sub(r.now())
		if left <= 0 {
			giveUps.Add(1)
			log.Printf("MQTT [%s] database still unreachable after %s and %d attempts, dropping held packet", tag, dbx.ConnectWait, attempts)
			return false, fmt.Errorf("%w for %s: %w", errInsertGaveUp, dbx.ConnectWait, err)
		}
		if delay > left {
			delay = left
		}
		r.sleep(delay)
		var isNew bool
		isNew, err = attempt()
		if err == nil {
			log.Printf("MQTT [%s] database reachable again after %s, held packet stored", tag, r.now().Sub(start).Round(time.Millisecond))
			return isNew, nil
		}
		if !dbx.IsTransientConnError(err) {
			log.Printf("MQTT [%s] database reachable again after %s, held packet refused", tag, r.now().Sub(start).Round(time.Millisecond))
			return false, err
		}
		if delay *= 2; delay > insertRetryBackoffMax {
			delay = insertRetryBackoffMax
		}
	}
}
