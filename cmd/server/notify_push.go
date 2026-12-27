package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/meshcore-analyzer/users"
)

// NotifyRelayConfig configures the push relay. With analyzerId it enables a
// pre-enrolled sender (manual enrollment); with only an origin it locks
// self-service enrollment to that relay. The credential
// comes from the environment so it never appears in the public configuration.
type NotifyRelayConfig struct {
	Origin     string   `json:"origin"`
	AnalyzerID string   `json:"analyzerId"`
	Platforms  []string `json:"platforms"`
}

func validRelayPlatforms(platforms []string) error {
	if len(platforms) < 1 || len(platforms) > 2 {
		return errors.New("pushRelay.platforms must contain ios or android")
	}
	seen := make(map[string]bool, len(platforms))
	for _, platform := range platforms {
		if (platform != "ios" && platform != "android") || seen[platform] {
			return errors.New("pushRelay.platforms must contain distinct ios or android entries")
		}
		seen[platform] = true
	}
	return nil
}

// resolveSelfEnrollRelay reads a pushRelay block without an analyzerId: the
// admin enrolls from the admin page, but only with this relay. Platforms
// default to the matching preset's, or iOS and Android.
func resolveSelfEnrollRelay(cfg *NotifyRelayConfig) (string, []string, error) {
	origin, err := canonicalRelayOrigin(cfg.Origin)
	if err != nil {
		return "", nil, fmt.Errorf("pushRelay.origin: %w", err)
	}
	platforms := cfg.Platforms
	if len(platforms) == 0 {
		platforms = defaultRelayPlatforms
		if preset, ok := relayPresetFor(origin); ok {
			platforms = preset.Platforms
		}
	}
	if err := validRelayPlatforms(platforms); err != nil {
		return "", nil, err
	}
	return origin, append([]string(nil), platforms...), nil
}

func (ns *notifySettings) configureRelay(cfg *NotifyRelayConfig, getenv func(string) string) error {
	if cfg == nil {
		return nil
	}
	credential := strings.TrimSpace(getenv("CORESCOPE_PUSH_RELAY_CREDENTIAL"))
	if credential == "" || strings.TrimSpace(cfg.AnalyzerID) == "" {
		return errors.New("pushRelay requires analyzerId and CORESCOPE_PUSH_RELAY_CREDENTIAL")
	}
	if err := validRelayPlatforms(cfg.Platforms); err != nil {
		return err
	}
	origin := strings.TrimSuffix(strings.TrimSpace(cfg.Origin), "/")
	client, err := newNotifyRelayClient(origin, nil)
	if err != nil {
		return fmt.Errorf("pushRelay.origin: %w", err)
	}
	ns.relay, ns.relayOrigin = client, origin
	ns.relayAnalyzerID, ns.relayCredential = cfg.AnalyzerID, credential
	ns.relayPlatforms = append([]string(nil), cfg.Platforms...)
	return nil
}

// pruneUnconfiguredPushState removes the push state of every analyzer but
// analyzerID ("": all), logging what it removed.
func pruneUnconfiguredPushState(st *users.Store, analyzerID string) error {
	counts, err := st.PrunePushState(analyzerID)
	if err != nil {
		return fmt.Errorf("prune push state for unconfigured analyzers: %w", err)
	}
	if counts.Bindings != 0 || counts.Intents != 0 || counts.Jobs != 0 {
		log.Printf("[notify] removed %d push binding(s), %d intent(s), %d job(s) for analyzers no longer configured",
			counts.Bindings, counts.Intents, counts.Jobs)
	}
	return nil
}

func notifyPushKind(event, state string) string {
	switch event {
	case users.NotifyNodeOffline:
		switch state {
		case users.NotifyBad:
			return "node.not_heard"
		case users.NotifyGood:
			return "node.heard_again"
		}
	case users.NotifyNodeBattery:
		switch state {
		case users.NotifyBad:
			return "node.battery_low"
		case users.NotifyGood:
			return "node.battery_recovered"
		}
	}
	return ""
}

func notifyPushEvents(changes map[int64][]notifyChange, accounts map[int64]users.User, nodes map[string]notifyNode) []users.PushEvent {
	var events []users.PushEvent
	for uid, transitions := range changes {
		if accounts[uid].Status != users.StatusActive {
			continue
		}
		for _, change := range transitions {
			kind := notifyPushKind(change.Event, change.To)
			if kind == "" || !notifyPubkeyRE.MatchString(change.Subject) {
				continue
			}
			at := change.At.UTC()
			events = append(events, users.PushEvent{
				EventID: rand.Text(), UserID: uid, Event: change.Event,
				Kind: kind, NodePubkey: change.Subject, NodeName: mailSafeText(nodes[change.Subject].Name),
				OccurredAt: at, ExpiresAt: at.Add(time.Hour),
			})
		}
	}
	return events
}

func notifyPushRetry(err error, attempts int) time.Duration {
	if err == nil {
		return 0
	}
	var relayErr *notifyRelayError
	if errors.As(err, &relayErr) {
		switch {
		case relayErr.Status == http.StatusTooManyRequests, relayErr.Status >= 500:
			if relayErr.RetryAfter > 0 {
				return relayErr.RetryAfter
			}
		default:
			return 0
		}
	}
	if attempts >= 6 {
		return 5 * time.Minute
	}
	return (5 * time.Second) << attempts
}

// relayDestination queues push jobs for the enrolled relay with each
// evaluation's states, and drains that queue on its own loop (run).
type relayDestination struct {
	a   *authService
	now func() time.Time
	// tick is the relay state read when the current tick began; nil when
	// that read failed. readFailing keeps that failure's log to one line
	// per streak. Only the notifier loop goroutine touches them.
	tick        *relaySnapshot
	readFailing bool
	// job is the push queue's cluster lock, so one replica drains it. Only
	// the run loop touches it; dispatch names it on first use.
	job exclusiveJob
}

// pushDispatchJobName is the push queue's single-instance lock.
const pushDispatchJobName = "push-dispatch"

// notifyDispatchBatch is how many due jobs one dispatch pass claims, for
// the push and the Pushover queue. A pass must finish within users.JobLease
// (TestDispatchBatchFitsTheJobLease), or a claimed job is due again and
// another replica could send it a second time.
const notifyDispatchBatch = 25

func (d *relayDestination) beginTick() {
	snap, err := d.a.reloadRelayState()
	switch {
	case err != nil && !d.readFailing:
		d.readFailing = true
		log.Printf("[notify] read push relay state: %v; evaluations wait until it can be read", err)
	case err == nil && d.readFailing:
		d.readFailing = false
		log.Printf("[notify] push relay state readable again; evaluations resume")
	}
	d.tick = snap
}

// skipTick reports whether the tick must not evaluate: the relay state
// could not be read while push is configured (an enrollment is cached, or
// config.json names a manual relay). Committing the states then would
// record changes whose pushes were never queued.
func (d *relayDestination) skipTick() bool {
	if d.tick != nil {
		return false
	}
	return d.a.relaySettings().relay != nil
}

// stage queues push jobs for the relay in use unless the shared state is
// paused or not active. This replica's hold (a failed legacy import) stops
// only its sending, not the queueing. The store queues them only if the
// relay state's revision is still the one this tick began with, and active,
// when the states commit; that check replaces the in-process lock that used
// to span the check and the write.
func (d *relayDestination) stage(c notifyChanges, out *users.NotifyOutbox) func() {
	snap := d.tick
	if snap == nil || snap.failed || snap.state.Phase != relayDeliveryActive {
		return nil
	}
	settings := d.a.relaySettingsOf(snap)
	if settings.relay == nil {
		return nil
	}
	out.PushAnalyzerID = settings.relayAnalyzerID
	out.PushRelayRevision = snap.state.Revision
	out.PushEvents = notifyPushEvents(c.byUser, c.accounts, c.nodes)
	return nil
}

// deliver sends nothing within the tick: run drains the queue.
func (d *relayDestination) deliver(context.Context, time.Time, notifyChanges) int { return 0 }
func (d *relayDestination) logKey() string                                        { return "" }

func (d *relayDestination) run(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.dispatch(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[notify] process push queue: %v", err)
			}
		}
	}
}

// dispatch sends a batch of due push jobs on the replica holding the push
// queue's lock. Every replica reloads the relay state first, so each acts
// on a view at most one pass old; the sending one sends only under the
// state read at the start of this pass.
func (d *relayDestination) dispatch(ctx context.Context) error {
	if d.job.name == "" {
		d.job.name = pushDispatchJobName
	}
	lockCtx, cancel := context.WithTimeout(ctx, exclusiveLockTimeout)
	release, ok := d.job.acquire(lockCtx, d.a.exclusive())
	cancel()
	defer release()
	snap, err := d.a.reloadRelayState()
	if err != nil || !ok {
		return err
	}
	settings := d.a.relaySettingsOf(snap)
	if settings.relay == nil || d.a.relayPausedIn(snap) {
		return nil
	}
	jobs, err := d.a.st.DuePushJobs(settings.relayAnalyzerID, d.now(), notifyDispatchBatch)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if sent, err := d.dispatchJob(ctx, settings, job, snap.state.Revision); err != nil || !sent {
			return err
		}
	}
	return nil
}

// dispatchJob re-reads the shared relay state and sends one job, unless
// the state changed since the pass began or stops delivery (a pause or
// disconnect on any replica): then it reports !handled and the pass ends,
// the job claimed until its lease ends. So a change on another replica
// stops a running pass after at most the send in progress.
func (d *relayDestination) dispatchJob(ctx context.Context, settings notifySettings, job users.PushJob, revision int64) (handled bool, err error) {
	cur, err := d.a.reloadRelayState()
	if err != nil {
		return false, err
	}
	if cur.state.Revision != revision || d.a.relayPausedIn(cur) {
		return false, nil
	}
	return true, d.sendJob(ctx, settings, job)
}

func (d *relayDestination) sendJob(ctx context.Context, settings notifySettings, job users.PushJob) error {
	st := d.a.st
	eligible, err := st.PushJobEligible(job, d.now())
	if err != nil {
		return err
	}
	if eligible {
		switch job.Operation {
		case "deliver":
			_, err = settings.relay.Deliver(ctx, settings.relayCredential, notifyRelayDeliveryRequest{
				EventID: job.EventID, SubscriptionID: job.SubscriptionID, Kind: job.Kind,
				NodePubkey: job.NodePubkey, NodeName: job.NodeName, OccurredAt: job.OccurredAt, ExpiresAt: job.ExpiresAt,
			})
		case "revoke":
			err = settings.relay.RevokeSubscription(ctx, settings.relayCredential, job.SubscriptionID)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := d.now()
	delay := notifyPushRetry(err, job.Attempts)
	if delay > 0 && now.Add(delay).Before(job.ExpiresAt) {
		return st.RetryPushJob(job.ID, now.Add(delay))
	}
	if err != nil {
		log.Printf("[notify] drop push %s job %d: %v", job.Operation, job.ID, err)
	}
	if eligible && job.Operation == "deliver" {
		return st.CompletePushDelivery(job.ID, settings.relayAnalyzerID, err == nil)
	}
	return st.CompletePushJob(job.ID)
}
