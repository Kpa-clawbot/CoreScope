package users

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestPushBindingRelinkQueuesRevokeOnlyAfterActivation(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "A")
		b := activeUser(t, st, "b@example.org", "B")
		first, err := st.StagePushBinding("analyzer", "phone", a.ID, "first", "proof-a")
		if err != nil {
			t.Fatal(err)
		}
		first, err = st.ActivatePushBinding(first, "first-sub", clk.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		for _, proof := range []string{"proof-a", "renewed-proof"} {
			retry, err := st.StagePushBinding("analyzer", "phone", a.ID, "new-id", proof)
			if err != nil || retry.BindingID != first.BindingID {
				t.Fatalf("stage renewal: %+v, %v", retry, err)
			}
			if _, err := st.ActivatePushBinding(retry, "first-sub", clk.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		second, err := st.StagePushBinding("analyzer", "phone", b.ID, "second", "proof-b")
		if err != nil || second.BindingID != "second" {
			t.Fatalf("stage relink: %+v, %v", second, err)
		}
		if jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10); err != nil || len(jobs) != 0 {
			t.Fatalf("unverified relink changed active binding: %+v, %v", jobs, err)
		}
		if _, err := st.ActivatePushBinding(second, "second-sub", clk.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := st.RevokePushBinding("analyzer", "phone", a.ID); err != nil {
			t.Fatal(err)
		}
		jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10)
		if err != nil || len(jobs) != 1 || jobs[0].Operation != "revoke" || jobs[0].SubscriptionID != "first-sub" {
			t.Fatalf("jobs after relink: %+v, %v", jobs, err)
		}
		if err := st.Delete(b.ID); err != nil {
			t.Fatal(err)
		}
		// The first revoke is claimed by the call above: only the new one
		// is due until the lease runs out.
		jobs, err = st.DuePushJobs("analyzer", clk.Now(), 10)
		if err != nil || len(jobs) != 1 || jobs[0].SubscriptionID != "second-sub" {
			t.Fatalf("jobs during the lease: %+v, %v", jobs, err)
		}
		clk.Advance(JobLease)
		jobs, err = st.DuePushJobs("analyzer", clk.Now(), 10)
		if err != nil || len(jobs) != 2 || jobs[1].SubscriptionID != "second-sub" {
			t.Fatalf("jobs after account deletion: %+v, %v", jobs, err)
		}
	})
}

func TestPushOutboxTracksWatchAndIgnoresEmailOptOut(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		binding, err := st.StagePushBinding("analyzer", "phone", u.ID, "bind", "proof")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ActivatePushBinding(binding, "sub", clk.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := st.AddWatch(u.ID, nPkA, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetNotifyPrefs(u.ID, false, []string{NotifyNodeOffline}); err != nil {
			t.Fatal(err)
		}
		event := PushEvent{UserID: u.ID, Event: NotifyNodeOffline, EventID: "event", Kind: "node.not_heard",
			NodePubkey: nPkA, NodeName: "Milliways 1W", OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}
		states := []NotifyState{nState(u.ID, NotifyNodeOffline, nPkA, NotifyBad, clk.Now())}
		for range 2 {
			if err := st.ApplyNotifyChanges(nil, states, NotifyOutbox{PushAnalyzerID: "analyzer", PushEvents: []PushEvent{event}}); err != nil {
				t.Fatal(err)
			}
		}
		jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10)
		if err != nil || len(jobs) != 1 || jobs[0].EventID != "event" || jobs[0].Operation != "deliver" || jobs[0].NodeName != event.NodeName {
			t.Fatalf("due jobs: %+v, %v", jobs, err)
		}
		job := jobs[0]
		if got := statesByKey(t, st)[states[0].NotifyKey].State; got != NotifyBad {
			t.Fatalf("state = %q", got)
		}
		if ok, err := st.PushJobEligible(job, clk.Now()); err != nil || !ok {
			t.Fatalf("delivery eligible = %v, %v", ok, err)
		}
		if err := st.RetryPushJob(job.ID, clk.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10); err != nil || len(jobs) != 0 {
			t.Fatalf("retry already due: %+v, %v", jobs, err)
		}
		clk.Advance(time.Minute)
		if jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10); err != nil || len(jobs) != 1 || jobs[0].Attempts != 1 || jobs[0].NodeName != event.NodeName {
			t.Fatalf("retry missing: %+v, %v", jobs, err)
		}
		if err := st.SetStatus(u.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		if ok, err := st.PushJobEligible(job, clk.Now()); err != nil || ok {
			t.Fatalf("disabled user's delivery eligible = %v, %v", ok, err)
		}
		if err := st.SetStatus(u.ID, StatusActive); err != nil {
			t.Fatal(err)
		}
		if err := st.RemoveWatch(u.ID, nPkA); err != nil {
			t.Fatal(err)
		}
		if err := st.AddWatch(u.ID, nPkA, 10); err != nil {
			t.Fatal(err)
		}
		if ok, err := st.PushJobEligible(job, clk.Now()); err != nil || ok {
			t.Fatalf("old delivery eligible after rewatch = %v, %v", ok, err)
		}
		if err := st.CompletePushJob(job.ID); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPushOutboxRollbackKeepsPriorNotifyState(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		prior := nState(u.ID, NotifyNodeOffline, nPkA, NotifyGood, clk.Now())
		if err := st.WriteNotifyStates([]NotifyState{prior}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`DROP TABLE notification_push_jobs`); err != nil {
			t.Fatal(err)
		}
		next := nState(u.ID, NotifyNodeOffline, nPkA, NotifyBad, clk.Now())
		event := PushEvent{UserID: u.ID, Event: NotifyNodeOffline, EventID: "event", Kind: "node.not_heard",
			NodePubkey: nPkA, OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}
		if err := st.ApplyNotifyChanges(nil, []NotifyState{next}, NotifyOutbox{PushAnalyzerID: "analyzer", PushEvents: []PushEvent{event}}); err == nil {
			t.Fatal("missing outbox unexpectedly committed")
		}
		if got := statesByKey(t, st)[prior.NotifyKey].State; got != NotifyGood {
			t.Fatalf("state advanced without outbox: %q", got)
		}
	})
}

func TestCancelledPushBindingCannotActivate(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		binding, err := st.StagePushBinding("analyzer", "phone", u.ID, "bind", "proof")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.CancelPushBinding(binding); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ActivatePushBinding(binding, "sub", clk.Now().Add(time.Hour)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("cancelled activation error: %v", err)
		}
	})
}

func TestPushOutboxSurvivesReopenAndPrunesExpiredWork(t *testing.T) {
	// Reopening needs the same database, which a storeFactory doesn't give:
	// each backend returns an opener for one database of its own.
	for _, backend := range []struct {
		name   string
		opener func(t *testing.T) func() (*Store, error)
	}{
		{"sqlite", func(t *testing.T) func() (*Store, error) {
			path := filepath.Join(t.TempDir(), "users.db")
			return func() (*Store, error) { return Open(path) }
		}},
		{"postgres", func(t *testing.T) func() (*Store, error) {
			dsn, schema := newPostgresTestTarget(t)
			return func() (*Store, error) { return openPostgres(dsn, schema) }
		}},
	} {
		t.Run(backend.name, func(t *testing.T) {
			open := backend.opener(t)
			st, err := open()
			if err != nil {
				t.Fatal(err)
			}
			clk := &fakeClock{t: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)}
			st.SetClock(clk.Now)
			t.Cleanup(func() { st.Close() })
			user := activeUser(t, st, "a@example.org", "A")
			binding, err := st.StagePushBinding("analyzer", "phone", user.ID, "bind", "proof")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ActivatePushBinding(binding, "sub", clk.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := st.RevokePushBinding("analyzer", "phone", user.ID); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}

			st, err = open()
			if err != nil {
				t.Fatal(err)
			}
			st.SetClock(clk.Now)
			jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10)
			if err != nil || len(jobs) != 1 || jobs[0].SubscriptionID != "sub" || !jobs[0].ExpiresAt.Equal(clk.Now().Add(time.Hour)) {
				t.Fatalf("durable revocation: %+v, %v", jobs, err)
			}
			clk.Advance(time.Hour)
			if got, err := st.DuePushJobs("analyzer", clk.Now(), 10); err != nil || len(got) != 0 {
				t.Fatalf("expired jobs returned: %+v, %v", got, err)
			}
			if ok, err := st.PushJobEligible(jobs[0], clk.Now().Add(-time.Minute)); err != nil || ok {
				t.Fatalf("expired job stayed in storage: %v, %v", ok, err)
			}
		})
	}
}

func TestPrunePushState(t *testing.T) {
	for _, tc := range []struct {
		name, keep string
		removed    int64
	}{
		{name: "unconfigured", removed: 2},
		{name: "keep configured analyzer", keep: "analyzer-a", removed: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
				st, clk := newTestStore(t)
				u := activeUser(t, st, "a@example.org", "A")
				if err := st.AddWatch(u.ID, nPkA, 10); err != nil {
					t.Fatal(err)
				}

				for _, analyzer := range []string{"analyzer-a", "analyzer-b"} {
					binding, err := st.StagePushBinding(analyzer, "phone", u.ID, "binding", "proof")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := st.ActivatePushBinding(binding, analyzer+"-sub", clk.Now().Add(time.Hour)); err != nil {
						t.Fatal(err)
					}
					if _, err := st.StagePushBinding(analyzer, "tablet", u.ID, "pending", "other-proof"); err != nil {
						t.Fatal(err)
					}
					event := PushEvent{UserID: u.ID, Event: NotifyNodeOffline, EventID: "event", Kind: "node.not_heard",
						NodePubkey: nPkA, OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(2 * time.Hour)}
					if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushAnalyzerID: analyzer, PushEvents: []PushEvent{event}}); err != nil {
						t.Fatal(err)
					}
				}
				// Startup pruning must preserve expired rows for the configured analyzer.
				clk.Advance(time.Hour)

				counts, err := st.PrunePushState(tc.keep)
				want := PushPruneCounts{Bindings: tc.removed, Intents: tc.removed, Jobs: tc.removed}
				if err != nil || counts != want {
					t.Fatalf("PrunePushState(%q) = %+v, %v; want %+v", tc.keep, counts, err, want)
				}
				for _, table := range []string{"notification_push_bindings", "notification_push_intents", "notification_push_jobs"} {
					var kept, other int
					if err := st.db.QueryRow(`SELECT COUNT(CASE WHEN analyzer_id = ? THEN 1 END),
						COUNT(CASE WHEN analyzer_id <> ? THEN 1 END) FROM `+table, tc.keep, tc.keep).Scan(&kept, &other); err != nil {
						t.Fatal(err)
					}
					if kept != 2-int(tc.removed) || other != 0 {
						t.Fatalf("%s: kept %d, other %d", table, kept, other)
					}
				}

				counts, err = st.PrunePushState(tc.keep)
				if err != nil || counts != (PushPruneCounts{}) {
					t.Fatalf("second prune = %+v, %v; want zero counts", counts, err)
				}
				if tc.keep != "" {
					// Normal unlink still uses the trigger to replace queued deliveries with a revoke job.
					if err := st.RevokePushBinding(tc.keep, "phone", u.ID); err != nil {
						t.Fatal(err)
					}
					var count int
					var operation, subscription string
					err := st.db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(operation), ''),
						COALESCE(MAX(subscription_id), '') FROM notification_push_jobs WHERE analyzer_id = ?`, tc.keep).
						Scan(&count, &operation, &subscription)
					if err != nil || count != 1 || operation != "revoke" || subscription != tc.keep+"-sub" {
						t.Fatalf("after unlink, got %d jobs, operation %q, subscription %q, err %v", count, operation, subscription, err)
					}
				}
			})
		})
	}
}

// concurrentBackend opens two handles on one fresh database, as two
// server replicas would hold, sharing one clock: on SQLite one store
// twice (its single connection makes callers take turns), on Postgres two
// pools on one schema.
type concurrentBackend struct {
	name string
	open func(t *testing.T) (*Store, *Store, *fakeClock)
}

func concurrentBackends() []concurrentBackend {
	return []concurrentBackend{
		{"sqlite", func(t *testing.T) (*Store, *Store, *fakeClock) {
			st, clk := newSQLiteTestStore(t)
			return st, st, clk
		}},
		{"postgres", twoPostgresStores},
	}
}

// runBoth runs f on a and on b at the same time and returns both errors.
func runBoth(a, b *Store, f func(st *Store) error) []error {
	errs := make([]error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, st := range []*Store{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = f(st)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// drainConcurrently has a and b take batches of claim until both come back
// empty, and returns every id handed out, failing on one handed out twice.
func drainConcurrently(t *testing.T, a, b *Store, claim func(st *Store) ([]int64, error)) map[int64]bool {
	t.Helper()
	var mu sync.Mutex
	seen := map[int64]bool{}
	var dup []int64
	errs := runBoth(a, b, func(st *Store) error {
		for {
			ids, err := claim(st)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			mu.Lock()
			for _, id := range ids {
				if seen[id] {
					dup = append(dup, id)
				}
				seen[id] = true
			}
			mu.Unlock()
		}
	})
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(dup) > 0 {
		t.Fatalf("handed out twice: %v", dup)
	}
	return seen
}

// Two concurrent DuePushJobs callers never get the same job; a claimed job
// is not due again until the lease runs out.
func TestPushJobsClaimedOnce(t *testing.T) {
	for _, backend := range concurrentBackends() {
		t.Run(backend.name, func(t *testing.T) {
			a, b, clk := backend.open(t)
			u := activeUser(t, a, "a@example.org", "A")
			pushTestBinding(t, a, clk, u, "phone", "sub", nPkA)
			const jobs = 40
			var events []PushEvent
			for i := range jobs {
				events = append(events, PushEvent{Event: NotifyNodeOffline, EventID: fmt.Sprint(i), NodePubkey: nPkA})
			}
			queuePushTestEvents(t, a, clk, u, events...)
			now := clk.Now()
			claim := func(st *Store) ([]int64, error) {
				got, err := st.DuePushJobs("analyzer", now, 3)
				ids := make([]int64, len(got))
				for i, j := range got {
					ids[i] = j.ID
				}
				return ids, err
			}
			if got := drainConcurrently(t, a, b, claim); len(got) != jobs {
				t.Fatalf("claimed %d of %d jobs", len(got), jobs)
			}
			if got, err := a.DuePushJobs("analyzer", now.Add(JobLease-time.Second), 100); err != nil || len(got) != 0 {
				t.Fatalf("due during the lease: %d, %v", len(got), err)
			}
			// The senders crashed: every job is due again after the lease.
			if got, err := b.DuePushJobs("analyzer", now.Add(JobLease), 100); err != nil || len(got) != jobs {
				t.Fatalf("due after the lease: %d, %v", len(got), err)
			}
		})
	}
}

// The device cap holds when two replicas stage the last free slot at once.
func TestPushBindingLimitConcurrent(t *testing.T) {
	for _, backend := range concurrentBackends() {
		t.Run(backend.name, func(t *testing.T) {
			a, b, _ := backend.open(t)
			u := activeUser(t, a, "a@example.org", "A")
			for i := range pushBindingLimit - 1 {
				if _, err := a.StagePushBinding("analyzer", fmt.Sprint("device-", i), u.ID, "bind", "proof"); err != nil {
					t.Fatal(err)
				}
			}
			for round := range 10 {
				var mu sync.Mutex
				var staged []PushBinding
				caller := 0
				errs := runBoth(a, b, func(st *Store) error {
					mu.Lock()
					caller++
					installation := fmt.Sprintf("new-%d-%d", round, caller)
					mu.Unlock()
					bnd, err := st.StagePushBinding("analyzer", installation, u.ID, "bind", "proof")
					if err == nil {
						mu.Lock()
						staged = append(staged, bnd)
						mu.Unlock()
					}
					return err
				})
				limited := 0
				for _, err := range errs {
					if errors.Is(err, ErrPushBindingLimit) {
						limited++
					} else if err != nil {
						t.Fatal(err)
					}
				}
				if len(staged) != 1 || limited != 1 {
					t.Fatalf("round %d: %d staged, %d refused; want 1 and 1", round, len(staged), limited)
				}
				for _, bnd := range staged {
					if err := a.CancelPushBinding(bnd); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestPushSummaryCountsLinksQueueAndSends(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		if got, err := st.PushSummaryFor("analyzer", clk.Now(), 7*24*time.Hour); err != nil || got != (PushSummary{}) {
			t.Fatalf("empty: %+v, %v", got, err)
		}
		a := activeUser(t, st, "a@example.org", "A")
		b := activeUser(t, st, "b@example.org", "B")
		gone := activeUser(t, st, "gone@example.org", "Gone")
		link := func(u *User, installation, sub string, expires time.Duration) {
			t.Helper()
			binding, err := st.StagePushBinding("analyzer", installation, u.ID, "bind-"+installation, "proof-"+installation)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ActivatePushBinding(binding, sub, clk.Now().Add(expires)); err != nil {
				t.Fatal(err)
			}
		}
		link(a, "phone-a", "sub-a", 30*24*time.Hour)
		link(a, "tablet-a", "sub-a2", 3*24*time.Hour) // ends within 7 days
		link(b, "phone-b", "sub-b", 20*24*time.Hour)
		link(gone, "phone-g", "sub-g", 20*24*time.Hour)
		if err := st.SetStatus(gone.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		if err := st.AddWatch(a.ID, nPkA, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetNotifyPrefs(a.ID, true, []string{NotifyNodeOffline}); err != nil {
			t.Fatal(err)
		}
		event := func(id string) PushEvent {
			return PushEvent{UserID: a.ID, Event: NotifyNodeOffline, EventID: id, Kind: "node.not_heard",
				NodePubkey: nPkA, OccurredAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Hour)}
		}
		if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushAnalyzerID: "analyzer",
			PushEvents: []PushEvent{event("e1"), event("e2"), event("e3")}}); err != nil {
			t.Fatal(err)
		}
		jobs, err := st.DuePushJobs("analyzer", clk.Now(), 10)
		if err != nil || len(jobs) < 3 {
			t.Fatalf("jobs: %d, %v", len(jobs), err)
		}
		got, err := st.PushSummaryFor("analyzer", clk.Now().Add(-time.Hour), 7*24*time.Hour)
		if err != nil || got.Users != 2 || got.Devices != 3 || got.ExpiringSoon != 1 || got.Queued != len(jobs) || got.LastSent != nil {
			t.Fatalf("before sends: %+v, %v", got, err)
		}
		if err := st.CompletePushDelivery(jobs[0].ID, "analyzer", true); err != nil {
			t.Fatal(err)
		}
		if err := st.CompletePushDelivery(jobs[0].ID, "analyzer", true); err != nil { // already gone: not logged twice
			t.Fatal(err)
		}
		if err := st.CompletePushDelivery(jobs[1].ID, "analyzer", false); err != nil {
			t.Fatal(err)
		}
		got, err = st.PushSummaryFor("analyzer", clk.Now().Add(-time.Hour), 7*24*time.Hour)
		if err != nil || got.Delivered != 1 || got.Failed != 1 || got.Queued != len(jobs)-2 || got.LastSent == nil || !got.LastSent.Equal(clk.Now().Truncate(time.Second)) {
			t.Fatalf("after sends: %+v, %v", got, err)
		}
		if other, _ := st.PushSummaryFor("other", clk.Now().Add(-time.Hour), 7*24*time.Hour); other != (PushSummary{}) {
			t.Fatalf("another analyzer sees this one: %+v", other)
		}
		if got, _ := st.PushSummaryFor("analyzer", clk.Now().Add(time.Second), 7*24*time.Hour); got.Delivered != 0 || got.LastSent != nil {
			t.Fatalf("last sent ignores the window: %+v", got)
		}

		// Startup cleanup removes the log of a retired enrollment and keeps the current one.
		if err := st.CompletePushDelivery(jobs[2].ID, "retired", true); err != nil {
			t.Fatal(err)
		}
		if _, err := st.PrunePushState("analyzer"); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.PushSummaryFor("retired", time.Unix(0, 0), 7*24*time.Hour); got.Delivered != 0 {
			t.Fatalf("retired log kept: %+v", got)
		}
		if got, _ := st.PushSummaryFor("analyzer", time.Unix(0, 0), 7*24*time.Hour); got.Delivered != 1 || got.Failed != 1 {
			t.Fatalf("current log pruned: %+v", got)
		}

		// The periodic prune drops rows past the retention, with no new delivery.
		clk.Advance(33 * 24 * time.Hour)
		if _, err := st.DuePushJobs("analyzer", clk.Now(), 10); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.PushSummaryFor("analyzer", time.Unix(0, 0), 7*24*time.Hour); got.Delivered != 0 || got.Failed != 0 || got.LastSent != nil {
			t.Fatalf("old deliveries not pruned: %+v", got)
		}
	})
}
