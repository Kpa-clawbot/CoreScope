package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbx"
)

// failingConnector is a database/sql driver whose every statement fails with
// err. A statement prepared on it stands in for one of the store's prepared
// statements, so a test can fail exactly one step of InsertTransmission.
type failingConnector struct{ err error }

func (c failingConnector) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c failingConnector) Driver() driver.Driver                        { return c }
func (c failingConnector) Open(string) (driver.Conn, error)             { return c, nil }
func (c failingConnector) Prepare(string) (driver.Stmt, error)          { return c, nil }
func (c failingConnector) Begin() (driver.Tx, error)                    { return nil, c.err }
func (c failingConnector) Close() error                                 { return nil }
func (c failingConnector) NumInput() int                                { return -1 }
func (c failingConnector) Exec([]driver.Value) (driver.Result, error)   { return nil, c.err }
func (c failingConnector) Query([]driver.Value) (driver.Rows, error)    { return nil, c.err }

// failingStmt returns a prepared statement that fails with err.
func failingStmt(t *testing.T, err error) *sql.Stmt {
	t.Helper()
	db := sql.OpenDB(failingConnector{err: err})
	stmt, perr := db.Prepare("fails")
	if perr != nil {
		t.Fatal(perr)
	}
	t.Cleanup(func() { stmt.Close(); db.Close() })
	return stmt
}

// breakObservationInsert makes the store's observation insert fail with err
// and returns the function that puts the real statement back.
func breakObservationInsert(t *testing.T, s *Store, err error) (restore func()) {
	t.Helper()
	real := s.stmtInsertObservation
	s.stmtInsertObservation = failingStmt(t, err)
	restore = func() { s.stmtInsertObservation = real }
	t.Cleanup(restore)
	return restore
}

// retrierRestoringAfter is clock's retrier, calling restore when it has slept
// sleeps times: the database comes back during the hold.
func retrierRestoringAfter(clock *fakeRetryClock, sleeps int, restore func()) insertRetrier {
	r := clock.retrier()
	sleep := r.sleep
	r.sleep = func(d time.Duration) {
		sleep(d)
		if len(clock.sleeps) == sleeps {
			restore()
		}
	}
	return r
}

func observationRetryPacket() *PacketData {
	return &PacketData{
		Timestamp:   "2026-01-02T03:04:05Z",
		Hash:        "0bse7va710nre7ry",
		RouteType:   1,
		PayloadType: 5,
		PathJSON:    "[]",
		DecodedJSON: `{"type":"CHAN"}`,
	}
}

func countPacketRows(t *testing.T, s *Store) (tx, obs int) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM transmissions`).Scan(&tx); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM observations`).Scan(&obs); err != nil {
		t.Fatal(err)
	}
	return tx, obs
}

// The connection dying between the transmission insert and the observation
// insert must not leave a transmission without its observation: the insert
// reports the error, the hold retries, and the result still says the
// transmission is new.
func TestInsertRetryHoldsAfterTransientObservationFailure(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		restore := breakObservationInsert(t, s, io.ErrUnexpectedEOF)
		clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}

		isNew, err := retrierRestoringAfter(clock, 2, restore).insertTransmissionHolding(s, "test", observationRetryPacket(), nil)
		if err != nil || !isNew {
			t.Fatalf("insertTransmissionHolding = %v, %v; want true, nil", isNew, err)
		}
		if tx, obs := countPacketRows(t, s); tx != 1 || obs != 1 {
			t.Errorf("transmissions=%d observations=%d, want 1 and 1", tx, obs)
		}
		if len(clock.sleeps) != 2 {
			t.Errorf("retries = %d, want 2", len(clock.sleeps))
		}
		if n := s.Stats.TransmissionsInserted.Load(); n != 1 {
			t.Errorf("TransmissionsInserted = %d, want 1", n)
		}
		if n := s.Stats.ObservationsInserted.Load(); n != 1 {
			t.Errorf("ObservationsInserted = %d, want 1", n)
		}
		if n := s.Stats.WriteErrors.Load(); n != 2 {
			t.Errorf("WriteErrors = %d, want 2 (one per failed attempt)", n)
		}
	})
}

// A hold that gives up after the transmission row was created still reports
// it as new: the row exists, and only this call can say so.
func TestInsertRetryKeepsIsNewWhenTheHoldGivesUp(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		breakObservationInsert(t, s, io.ErrUnexpectedEOF)
		clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}

		isNew, err := clock.retrier().insertTransmissionHolding(s, "test", observationRetryPacket(), nil)
		if !errors.Is(err, errInsertGaveUp) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want errInsertGaveUp wrapping the observation error", err)
		}
		if !isNew {
			t.Error("isNew = false, want true: the first attempt created the transmission")
		}
		if clock.slept() != dbx.ConnectWait || s.Stats.InsertRetryGiveUps.Load() != 1 {
			t.Errorf("held for %s with %d give-ups, want %s and 1", clock.slept(), s.Stats.InsertRetryGiveUps.Load(), dbx.ConnectWait)
		}
		if tx, obs := countPacketRows(t, s); tx != 1 || obs != 0 {
			t.Errorf("transmissions=%d observations=%d, want 1 and 0", tx, obs)
		}
	})
}

// An observation the database refuses (not a lost connection) stays
// non-fatal: the transmission is stored, nothing is held.
func TestInsertTransmissionNonTransientObservationErrorIsNonFatal(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		breakObservationInsert(t, s, errors.New("value too long for type character varying(8)"))
		clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}

		isNew, err := clock.retrier().insertTransmissionHolding(s, "test", observationRetryPacket(), nil)
		if err != nil || !isNew {
			t.Fatalf("insertTransmissionHolding = %v, %v; want true, nil", isNew, err)
		}
		if len(clock.sleeps) != 0 {
			t.Errorf("held for %v, want no hold", clock.sleeps)
		}
		if tx, obs := countPacketRows(t, s); tx != 1 || obs != 0 {
			t.Errorf("transmissions=%d observations=%d, want 1 and 0", tx, obs)
		}
		if n := s.Stats.WriteErrors.Load(); n != 1 {
			t.Errorf("WriteErrors = %d, want 1", n)
		}
	})
}

// companionMessages are the two companion-bridge formats handleMessage stores
// without decoding a packet.
var companionMessages = map[string]*mockMessage{
	"channel": {topic: "meshcore/message/channel/2", payload: []byte(`{"text":"Alice: hello","SNR":5.5}`)},
	"direct":  {topic: "meshcore/message/direct/abc123", payload: []byte(`{"text":"Bob: hi","SNR":5.5}`)},
}

// The companion channel and DM paths hold like the packet path does.
func TestCompanionMessagesHoldOnTransientInsertFailure(t *testing.T) {
	for name, msg := range companionMessages {
		t.Run(name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, s *Store) {
				restore := breakObservationInsert(t, s, io.ErrUnexpectedEOF)
				clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
				swapInsertRetry(t, retrierRestoringAfter(clock, 3, restore))

				handleMessage(s, "test", MQTTSource{Name: "test"}, msg, nil, nil, &Config{})
				if tx, obs := countPacketRows(t, s); tx != 1 || obs != 1 {
					t.Errorf("transmissions=%d observations=%d, want 1 and 1", tx, obs)
				}
				if len(clock.sleeps) != 3 || s.Stats.InsertRetryGiveUps.Load() != 0 {
					t.Errorf("retries=%d giveUps=%d, want 3 and 0", len(clock.sleeps), s.Stats.InsertRetryGiveUps.Load())
				}
			})
		})
	}
}

// Postgres ending the session under the observation insert (57P01, what a
// restart does to a busy connection) after the transmission row is committed:
// the packet is held and its observation stored on a new connection.
func TestInsertTransmissionHoldsWhenPostgresDropsTheObservationInsert(t *testing.T) {
	s := openPostgresTestStore(t, filepath.Join(t.TempDir(), "meshcore.db"))
	for _, q := range []string{
		`CREATE FUNCTION kill_own_session() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_terminate_backend(pg_backend_pid());
				PERFORM pg_sleep(30); -- the termination interrupts it
				RETURN NEW;
			END $$`,
		`CREATE TRIGGER kill_on_observation BEFORE INSERT ON observations
			FOR EACH ROW EXECUTE FUNCTION kill_own_session()`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
	retrier := retrierRestoringAfter(clock, 1, func() {
		if _, err := s.db.Exec(`DROP TRIGGER kill_on_observation ON observations`); err != nil {
			t.Errorf("dropping the trigger: %v", err)
		}
	})

	isNew, err := retrier.insertTransmissionHolding(s, "test", observationRetryPacket(), nil)
	if err != nil || !isNew {
		t.Fatalf("insertTransmissionHolding = %v, %v; want true, nil", isNew, err)
	}
	if len(clock.sleeps) != 1 {
		t.Errorf("retries = %d, want 1: the session was not terminated under the observation insert", len(clock.sleeps))
	}
	if tx, obs := countPacketRows(t, s); tx != 1 || obs != 1 {
		t.Errorf("transmissions=%d observations=%d, want 1 and 1", tx, obs)
	}
}

// A companion message that arrives while Postgres is unreachable is held and
// stored once Postgres is back.
func TestCompanionMessagesHoldWhilePostgresIsDown(t *testing.T) {
	for name, msg := range companionMessages {
		t.Run(name, func(t *testing.T) {
			store, proxy := openProxiedPostgresStore(t)
			clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}
			swapInsertRetry(t, retrierRestoringAfter(clock, 2, proxy.restore))
			proxy.cut()

			handleMessage(store, "test", MQTTSource{Name: "test"}, msg, nil, nil, &Config{})
			if len(clock.sleeps) < 2 || store.Stats.InsertRetryGiveUps.Load() != 0 {
				t.Errorf("retries=%d giveUps=%d, want at least 2 and 0", len(clock.sleeps), store.Stats.InsertRetryGiveUps.Load())
			}
			if tx, obs := countPacketRows(t, store); tx != 1 || obs != 1 {
				t.Errorf("after the outage: transmissions=%d observations=%d, want 1 and 1", tx, obs)
			}
		})
	}
}

// The observer lookup losing the connection must not store the observation
// without its observer (a NULL observer_idx, which also defeats replay
// deduplication): the insert reports the error and the hold retries.
func TestInsertRetryHoldsAfterTransientObserverLookupFailure(t *testing.T) {
	onBothStores(t, func(t *testing.T, s *Store) {
		if err := s.UpsertObserverAt("obs-lookup", "Lookup", "", nil, ""); err != nil {
			t.Fatal(err)
		}
		real := s.stmtGetObserverIdx
		s.stmtGetObserverIdx = failingStmt(t, io.ErrUnexpectedEOF)
		restore := func() { s.stmtGetObserverIdx = real }
		t.Cleanup(restore)
		clock := &fakeRetryClock{at: time.Unix(1700000000, 0)}

		pkt := observationRetryPacket()
		pkt.ObserverID = "obs-lookup"
		isNew, err := retrierRestoringAfter(clock, 1, restore).insertTransmissionHolding(s, "test", pkt, nil)
		if err != nil || !isNew {
			t.Fatalf("insertTransmissionHolding = %v, %v; want true, nil", isNew, err)
		}
		var withObserver, total int
		if err := s.db.QueryRow(`SELECT COUNT(observer_idx), COUNT(*) FROM observations`).Scan(&withObserver, &total); err != nil {
			t.Fatal(err)
		}
		if total != 1 || withObserver != 1 {
			t.Errorf("observations=%d with observer_idx=%d, want 1 and 1", total, withObserver)
		}
		if len(clock.sleeps) != 1 {
			t.Errorf("retries = %d, want 1", len(clock.sleeps))
		}
	})
}
