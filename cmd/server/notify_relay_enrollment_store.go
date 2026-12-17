package main

import (
	"context"
	"errors"
	"log"

	"github.com/meshcore-analyzer/users"
)

// relayEnrollLockName is the cluster lock (users.TryExclusive) every push
// relay change holds: enrollment, pause and resume, disconnect, and the
// startup import and cleanup.
const relayEnrollLockName = "push-relay-enroll"

// relaySettings is the relay this replica sends with: the enrollment in the
// cached shared state, else the configuration (a manual relay, or none).
func (a *authService) relaySettings() notifySettings { return a.relaySettingsOf(a.relaySnap()) }

func (a *authService) relaySettingsOf(s *relaySnapshot) notifySettings {
	if s.settings != nil {
		return *s.settings
	}
	return a.set.notify
}

// configuredRelayEnrollment validates an enrollment and builds the settings
// that send with it.
func (a *authService) configuredRelayEnrollment(record users.RelayEnrollment) (*notifySettings, error) {
	if !notifyPushIDPattern.MatchString(record.AnalyzerID) || !notifyLinkProofPattern.MatchString(record.SenderCredential) {
		return nil, errors.New("invalid push relay enrollment")
	}
	settings := a.set.notify
	platforms := record.Platforms
	if len(platforms) == 0 {
		platforms = defaultRelayPlatforms
	}
	cfg := &NotifyRelayConfig{Origin: record.RelayOrigin, AnalyzerID: record.AnalyzerID, Platforms: platforms}
	if err := settings.configureRelay(cfg, func(string) string { return record.SenderCredential }); err != nil {
		return nil, err
	}
	if t := a.relayEnrollment.transport; t != nil {
		settings.relay.http.Transport = t
	}
	return &settings, nil
}

// logRelayUnusable reports a stored enrollment this replica cannot send
// with. It is logged once per stored revision (reloadRelayState skips an
// unchanged one).
func logRelayUnusable(err error) {
	log.Printf("[notify] stored push relay enrollment is unusable, push stays off: %v", err)
}

// activateRelayEnrollment stores a new enrollment as the shared state. Only
// the admin enrollment handler calls it, holding the push relay change lock.
func (a *authService) activateRelayEnrollment(origin string, platforms []string, analyzerID, senderCredential string) error {
	if !a.set.notify.enabled || a.set.notify.relay != nil {
		return errors.New("push relay enrollment is not possible in this configuration")
	}
	publicOrigin := relayPublicOrigin(a.set.baseURL)
	if publicOrigin == "" {
		return errors.New("push relay enrollment requires a public HTTPS analyzer origin")
	}
	record := users.RelayEnrollment{
		PublicOrigin: publicOrigin, RelayOrigin: origin,
		AnalyzerID: analyzerID, SenderCredential: senderCredential, Platforms: platforms,
	}
	if _, err := a.configuredRelayEnrollment(record); err != nil {
		return err
	}
	cur, err := a.reloadRelayState()
	if err != nil {
		return err
	}
	if cur.settings != nil {
		return errRelayStateChanged // enrolled meanwhile
	}
	// A previous enrollment for another public origin is replaced; the
	// store prunes its push state in the same transaction.
	_, err = a.writeRelayState(cur.state.Revision, &record, relayDeliveryActive)
	return err
}

// lockRelayChange serializes push relay changes: in this process, and
// across replicas through the cluster lock (on SQLite TryExclusive always
// succeeds, so the in-process lock is what serializes there). ok is false
// when another change holds either; release is never nil.
func (a *authService) lockRelayChange(ctx context.Context) (release func(), ok bool, err error) {
	flow := &a.relayEnrollment
	if !flow.mu.TryLock() {
		return func() {}, false, nil
	}
	lockCtx, cancel := context.WithTimeout(ctx, exclusiveLockTimeout)
	unlock, ok, err := a.exclusive()(lockCtx, relayEnrollLockName)
	cancel()
	if err != nil || !ok {
		flow.mu.Unlock()
		return func() {}, false, err
	}
	return func() {
		unlock()
		flow.mu.Unlock()
	}, true, nil
}

// startRelayState runs at user management startup, before any notification
// worker: under the push relay change lock it imports the state files of
// older versions and cleans up after a manual relay, then loads the shared
// state. Without the lock (another replica is changing the relay) both are
// skipped until the next start, and leftover legacy files pause delivery
// here, as a failed import does.
func (a *authService) startRelayState(notifications *NotificationsConfig) {
	release, ok, err := a.lockRelayChange(context.Background())
	switch {
	case err != nil:
		log.Printf("[notify] push relay startup: lock: %v; legacy import and push state cleanup skipped until the next start", err)
	case !ok:
		log.Printf("[notify] push relay startup: another replica is changing the push relay; legacy import and push state cleanup skipped until the next start")
	default:
		a.importLegacyRelayState(notifications)
		a.pruneForManualRelay(notifications)
		release()
	}
	if (err != nil || !ok) && legacyRelayFilesExist(a.set.dbPath) {
		log.Printf("[notify] legacy push relay files next to %s were not imported; push delivery paused on this server", absForLog(a.set.dbPath))
		a.relayDelivery.hold.Store(true)
	}
	if _, err := a.reloadRelayState(); err != nil {
		log.Printf("[notify] load push relay state: %v; push delivery paused until it can be read", err)
	}
}

// pruneForManualRelay removes the push state of every analyzer but the one
// a manual pushRelay block configures, even with notifications off. It
// skips when the shared state names another analyzer: that enrollment's
// state stays until it is disconnected. Called holding the push relay
// change lock, so no enrollment is written meanwhile.
func (a *authService) pruneForManualRelay(notifications *NotificationsConfig) {
	if notifications == nil || notifications.PushRelay == nil || notifications.PushRelay.AnalyzerID == "" {
		// No enrollment is not evidence that the links are stale: a config
		// slip would otherwise unlink every device. Disconnect removes them.
		return
	}
	keep := notifications.PushRelay.AnalyzerID
	cur, err := a.st.RelayState()
	if err != nil {
		log.Printf("[notify] push state cleanup failed: %v; will retry on next start", err)
		return
	}
	if cur.Enrollment != nil && cur.Enrollment.AnalyzerID != keep {
		log.Printf("[notify] push state cleanup skipped: the accounts database holds an enrollment for analyzer %s, not the configured %s; disconnect it to remove its push state", cur.Enrollment.AnalyzerID, keep)
		return
	}
	if err := pruneUnconfiguredPushState(a.st, keep); err != nil {
		log.Printf("[notify] push state cleanup failed: %v; will retry on next start", err)
	}
}
