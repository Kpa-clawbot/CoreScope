package main

// Push relay delivery state, shared by every server replica through the
// accounts store (users.RelayState, #2396): the enrollment made from the
// admin page and the delivery phase (paused, disconnecting, revoked) of the
// relay this analyzer uses, whether enrolled there or configured manually in
// config.json. Each replica caches one read of it (relaySnapshot). The cache
// is reloaded by reloadRelayState at startup, when a notification tick
// begins, at the start of every push dispatch pass, by the admin and device
// handlers, and after this replica's own writes.
//
// Invariants:
//   - Every transition is a compare-and-set on the stored revision from a
//     fresh read (writeRelayState); a lost race answers errRelayStateChanged.
//   - A tick's push events are queued only if the revision read when the
//     tick began is still stored and active when its states commit (the
//     store checks it inside that transaction), so a pause or disconnect on
//     any replica stops what a tick evaluated before it.
//   - A dispatch pass sends only under the revision it read when it began,
//     and stops as soon as this replica's cache holds another one.
//   - Push state of the analyzer the shared state or the configuration
//     names is never pruned: the store prunes the others only when the
//     enrolled analyzer changes, and the manual-relay cleanup at startup
//     skips when the shared state names another analyzer.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/meshcore-analyzer/users"
)

var (
	errRelayNoEnrollment      = errors.New("the push relay has no active enrollment")
	errRelayManualEnrollment  = errors.New("push relay enrollment is configured on the server")
	errRelayDisconnectPending = errors.New("push relay disconnect is pending")
	errRelayRevoke            = errors.New("could not revoke the enrollment at the relay")
	// errRelayStateChanged: another replica changed the push relay state
	// between this replica's read and its write. The cache holds the new
	// state; the admin decides again.
	errRelayStateChanged = errors.New("the push relay state was changed by another server meanwhile")
)

type relayDeliveryPhase = users.RelayPhase

const (
	relayDeliveryActive        = users.RelayActive
	relayDeliveryPaused        = users.RelayPaused
	relayDeliveryDisconnecting = users.RelayDisconnecting
	relayDeliveryRevoked       = users.RelayRevoked
)

// relaySnapshot is one read of the shared relay state as this replica uses
// it. Never modified after it is cached.
type relaySnapshot struct {
	state users.RelayState
	// settings is state's enrollment in the form this replica sends with:
	// nil when there is none, when notifications are off, when config.json
	// configures a manual relay, or when it was made for another public
	// origin. relaySettings then falls back to the configuration.
	settings *notifySettings
	// failed: the last read failed. Delivery stays paused on this replica
	// until a read succeeds.
	failed bool
}

// relayDeliveryState caches the shared relay state. mu is held for writing
// only while the cached snapshot is replaced, so a reader holding it for
// reading sees relaySettings and the phase from one snapshot
// (notify_handlers.go). reloadMu serializes reads and stores, so an older
// read never replaces a newer one.
type relayDeliveryState struct {
	mu       sync.RWMutex
	reloadMu sync.Mutex
	snap     atomic.Pointer[relaySnapshot]
	// hold pauses delivery on this replica alone: set at startup when the
	// legacy state files could not be imported (fail closed), cleared by a
	// pause or resume from the admin page.
	hold atomic.Bool
}

// relaySnap is the cached snapshot; before the first read, the zero state
// (no row: revision 0, active, not enrolled).
func (a *authService) relaySnap() *relaySnapshot {
	if s := a.relayDelivery.snap.Load(); s != nil {
		return s
	}
	return &relaySnapshot{}
}

// relayPausedIn reports whether s (or this replica's hold) stops delivery.
func (a *authService) relayPausedIn(s *relaySnapshot) bool {
	return s.failed || s.state.Phase != relayDeliveryActive || a.relayDelivery.hold.Load()
}

func (a *authService) relayDeliveryPaused() bool { return a.relayPausedIn(a.relaySnap()) }

func (a *authService) relayDisconnectPending() bool {
	return a.relaySnap().state.Phase >= relayDeliveryDisconnecting
}

func (a *authService) relayRevoked() bool {
	return a.relaySnap().state.Phase == relayDeliveryRevoked
}

// exclusive is a.tryExclusive, or the store's for an authService built
// without newAuthService.
func (a *authService) exclusive() func(context.Context, string) (func(), bool, error) {
	if a.tryExclusive != nil {
		return a.tryExclusive
	}
	return a.st.TryExclusive
}

// reloadRelayState reads the shared relay state and caches it. On failure
// the cache keeps its last enrollment but is marked failed (delivery
// paused here), and the error is returned for the caller to report.
func (a *authService) reloadRelayState() (*relaySnapshot, error) {
	d := &a.relayDelivery
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	prev := d.snap.Load()
	st, err := a.st.RelayState()
	if err != nil {
		failed := &relaySnapshot{failed: true}
		if prev != nil {
			failed.state, failed.settings = prev.state, prev.settings
		}
		d.store(failed)
		return nil, err
	}
	if prev != nil && !prev.failed && prev.state.Revision == st.Revision {
		return prev, nil // unchanged since the last read
	}
	next := a.relaySnapshotFor(st, prev)
	d.store(next)
	return next, nil
}

// writeRelayState stores enrollment and phase if the shared state is still
// at revision expect, caches the result unless a newer state is already
// cached, and returns what was stored (for the caller's next transition).
func (a *authService) writeRelayState(expect int64, enrollment *users.RelayEnrollment, phase relayDeliveryPhase) (*relaySnapshot, error) {
	stored, err := a.st.SetRelayState(expect, users.RelayState{Enrollment: enrollment, Phase: phase}, a.now())
	if errors.Is(err, users.ErrRelayStateChanged) {
		_, _ = a.reloadRelayState() // a failure marks the cache failed: paused here
		return nil, errRelayStateChanged
	}
	if err != nil {
		return nil, err
	}
	d := &a.relayDelivery
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	prev := d.snap.Load()
	next := a.relaySnapshotFor(stored, prev)
	if prev == nil || prev.failed || stored.Revision > prev.state.Revision {
		d.store(next)
	}
	return next, nil
}

func (d *relayDeliveryState) store(s *relaySnapshot) {
	d.mu.Lock()
	d.snap.Store(s)
	d.mu.Unlock()
}

// relaySnapshotFor builds the snapshot of st. An enrollment equal to prev's
// keeps prev's settings, and with them the relay client and its pooled
// connections.
func (a *authService) relaySnapshotFor(st users.RelayState, prev *relaySnapshot) *relaySnapshot {
	next := &relaySnapshot{state: st}
	e := st.Enrollment
	if e == nil || !a.set.notify.enabled || a.set.notify.relay != nil ||
		e.PublicOrigin == "" || e.PublicOrigin != relayPublicOrigin(a.set.baseURL) {
		return next
	}
	if prev != nil && prev.settings != nil && prev.state.Enrollment != nil && sameRelayEnrollment(*prev.state.Enrollment, *e) {
		next.settings = prev.settings
		return next
	}
	settings, err := a.configuredRelayEnrollment(*e)
	if err != nil {
		logRelayUnusable(err)
		return next
	}
	next.settings = settings
	return next
}

func sameRelayEnrollment(x, y users.RelayEnrollment) bool {
	if x.PublicOrigin != y.PublicOrigin || x.RelayOrigin != y.RelayOrigin || x.AnalyzerID != y.AnalyzerID ||
		x.SenderCredential != y.SenderCredential || len(x.Platforms) != len(y.Platforms) {
		return false
	}
	for i := range x.Platforms {
		if x.Platforms[i] != y.Platforms[i] {
			return false
		}
	}
	return true
}

// setRelayDeliveryPaused pauses or resumes delivery for the relay in use.
// Resume clears any remaining deliveries before allowing dispatch again.
// The caller holds the push relay change lock (lockRelayChange).
func (a *authService) setRelayDeliveryPaused(paused bool) error {
	snap, err := a.reloadRelayState()
	if err != nil {
		return fmt.Errorf("read push relay state: %w", err)
	}
	settings := a.relaySettingsOf(snap)
	if settings.relay == nil {
		return errRelayNoEnrollment
	}
	cur := snap.state
	if cur.Phase >= relayDeliveryDisconnecting {
		return errRelayDisconnectPending
	}
	if paused {
		if cur.Phase == relayDeliveryActive {
			if snap, err = a.writeRelayState(cur.Revision, cur.Enrollment, relayDeliveryPaused); err != nil {
				return fmt.Errorf("save push pause: %w", err)
			}
		}
	} else if cur.Phase == relayDeliveryActive && !a.relayDelivery.hold.Load() {
		return nil
	}
	if err := a.st.DropPushDeliveries(settings.relayAnalyzerID); err != nil {
		return fmt.Errorf("clear queued push deliveries: %w", err)
	}
	if !paused {
		if _, err := a.writeRelayState(snap.state.Revision, snap.state.Enrollment, relayDeliveryActive); err != nil {
			return fmt.Errorf("save push resume: %w", err)
		}
	}
	a.relayDelivery.hold.Store(false)
	return nil
}

// disconnectRelayEnrollment revokes the enrollment at the relay and clears
// it. A durable disconnecting phase prevents delivery after an uncertain
// revoke response or a local failure; a retry resumes where it stopped. The
// caller holds the push relay change lock (lockRelayChange).
func (a *authService) disconnectRelayEnrollment(ctx context.Context) error {
	if a.set.notify.relay != nil {
		return errRelayManualEnrollment
	}
	snap, err := a.reloadRelayState()
	if err != nil {
		return fmt.Errorf("read push relay state: %w", err)
	}
	if snap.settings == nil {
		return errRelayNoEnrollment
	}
	settings := *snap.settings
	if snap.state.Phase < relayDeliveryDisconnecting {
		if snap, err = a.writeRelayState(snap.state.Revision, snap.state.Enrollment, relayDeliveryDisconnecting); err != nil {
			return fmt.Errorf("save pending push relay disconnect: %w", err)
		}
	}
	if snap.state.Phase != relayDeliveryRevoked {
		if err := settings.relay.RevokeAnalyzer(ctx, settings.relayCredential); err != nil {
			return fmt.Errorf("%w: %w", errRelayRevoke, err)
		}
		if snap, err = a.writeRelayState(snap.state.Revision, snap.state.Enrollment, relayDeliveryRevoked); err != nil {
			// The durable disconnecting phase still prevents delivery.
			return fmt.Errorf("save confirmed relay revocation: %w", err)
		}
	}
	if err := a.st.DeleteRelayPending(settings.relayOrigin); err != nil {
		return fmt.Errorf("remove pending relay credential: %w", err)
	}
	// Clearing the enrollment prunes every analyzer's push state in the
	// same transaction (users.SetRelayState); on failure the revoked phase
	// stays and the next Disconnect only retries this step.
	if _, err := a.writeRelayState(snap.state.Revision, nil, relayDeliveryActive); err != nil {
		return fmt.Errorf("clear push relay enrollment: %w", err)
	}
	return nil
}
