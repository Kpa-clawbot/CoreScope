package users

import (
	"reflect"
	"testing"
	"time"
)

// The outbox triggers (migrations v11 and v12, ported to plpgsql on
// Postgres) have the same effect on both backends.

// pushTestBinding activates a binding for u on "analyzer" with
// subscription sub and watches pubkeys.
func pushTestBinding(t *testing.T, st *Store, clk *fakeClock, u *User, installation, sub string, pubkeys ...string) {
	t.Helper()
	binding, err := st.StagePushBinding("analyzer", installation, u.ID, "bind-"+installation, "proof")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ActivatePushBinding(binding, sub, clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, pk := range pubkeys {
		if err := st.AddWatch(u.ID, pk, 10); err != nil {
			t.Fatal(err)
		}
	}
}

func queuePushTestEvents(t *testing.T, st *Store, clk *fakeClock, u *User, events ...PushEvent) {
	t.Helper()
	for i := range events {
		events[i].UserID, events[i].Kind = u.ID, "node.not_heard"
		events[i].OccurredAt, events[i].ExpiresAt = clk.Now(), clk.Now().Add(time.Hour)
	}
	if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushAnalyzerID: "analyzer", PushEvents: events}); err != nil {
		t.Fatal(err)
	}
}

// pushJobRows lists the outbox as "operation subscription event_id", sorted
// (one INSERT ... SELECT fans out to bindings in no defined id order).
func pushJobRows(t *testing.T, st *Store) []string {
	t.Helper()
	rows, err := st.db.Query(`SELECT operation || ' ' || subscription_id || ' ' || event_id FROM notification_push_jobs
		ORDER BY operation, subscription_id, event_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantPushJobs(t *testing.T, st *Store, want ...string) {
	t.Helper()
	if got := pushJobRows(t, st); !reflect.DeepEqual(got, want) {
		t.Fatalf("push jobs = %q; want %q", got, want)
	}
}

// notification_push_bindings_revoke: deleting a binding drops its queued
// deliveries, leaves other subscriptions' alone, and queues one revoke; a
// second delete of the same subscription queues no second revoke.
func TestPushBindingsRevokeTrigger(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		pushTestBinding(t, st, clk, u, "phone", "sub-phone", nPkA)
		pushTestBinding(t, st, clk, u, "tablet", "sub-tablet")
		queuePushTestEvents(t, st, clk, u,
			PushEvent{Event: NotifyNodeOffline, EventID: "e1", NodePubkey: nPkA},
			PushEvent{Event: NotifyNodeOffline, EventID: "e2", NodePubkey: nPkA})
		wantPushJobs(t, st, "deliver sub-phone e1", "deliver sub-phone e2", "deliver sub-tablet e1", "deliver sub-tablet e2")

		if err := st.RevokePushBinding("analyzer", "phone", u.ID); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub-tablet e1", "deliver sub-tablet e2", "revoke sub-phone ")

		// The same subscription bound and deleted again: the revoke is
		// already queued (INSERT OR IGNORE / ON CONFLICT DO NOTHING).
		if _, err := st.db.Exec(`INSERT INTO notification_push_bindings
			(analyzer_id, installation_id, user_id, binding_id, proof_hash, subscription_id, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			"analyzer", "phone", u.ID, "again", "proof", "sub-phone", unix(clk.Now().Add(time.Hour))); err != nil {
			t.Fatal(err)
		}
		if err := st.RevokePushBinding("analyzer", "phone", u.ID); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub-tablet e1", "deliver sub-tablet e2", "revoke sub-phone ")
	})
}

// notification_push_watch_removed: removing a watch drops the user's jobs
// for that node only.
func TestPushWatchRemovedTrigger(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		pushTestBinding(t, st, clk, u, "phone", "sub", nPkA, nPkB)
		queuePushTestEvents(t, st, clk, u,
			PushEvent{Event: NotifyNodeOffline, EventID: "a", NodePubkey: nPkA},
			PushEvent{Event: NotifyNodeOffline, EventID: "b", NodePubkey: nPkB})
		wantPushJobs(t, st, "deliver sub a", "deliver sub b")
		if err := st.RemoveWatch(u.ID, nPkA); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub b")
	})
}

// notification_push_events_changed: dropping an event type from the
// preferences drops the user's queued jobs of that type; keeping it keeps
// them, and another user's jobs are untouched.
func TestPushEventsChangedTrigger(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		v := activeUser(t, st, "b@example.org", "B")
		pushTestBinding(t, st, clk, u, "phone", "sub-u", nPkA)
		pushTestBinding(t, st, clk, v, "tablet", "sub-v", nPkA)
		for _, user := range []*User{u, v} {
			if _, err := st.SetNotifyPrefs(user.ID, true, []string{NotifyNodeOffline, NotifyNodeBattery}); err != nil {
				t.Fatal(err)
			}
			queuePushTestEvents(t, st, clk, user,
				PushEvent{Event: NotifyNodeOffline, EventID: "off", NodePubkey: nPkA},
				PushEvent{Event: NotifyNodeBattery, EventID: "bat", NodePubkey: nPkA})
		}
		wantPushJobs(t, st, "deliver sub-u bat", "deliver sub-u off", "deliver sub-v bat", "deliver sub-v off")

		if _, err := st.SetNotifyPrefs(u.ID, false, []string{NotifyNodeOffline, NotifyNodeBattery}); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub-u bat", "deliver sub-u off", "deliver sub-v bat", "deliver sub-v off")
		if _, err := st.SetNotifyPrefs(u.ID, true, []string{NotifyNodeOffline}); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub-u off", "deliver sub-v bat", "deliver sub-v off")
		if _, err := st.SetNotifyPrefs(u.ID, true, nil); err != nil {
			t.Fatal(err)
		}
		wantPushJobs(t, st, "deliver sub-v bat", "deliver sub-v off")
	})
}

// notification_pushover_changed fires only when Pushover is turned off or
// the key changes (its WHEN clause): saving the same key again or turning
// it on keeps the queue. notification_pushover_removed and the off/new-key
// cases are TestPushoverKeyLifecycleDropsQueuedMessages; this also checks
// that another user's queue is untouched.
func TestPushoverChangedTriggerOnlyOnOffOrNewKey(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		v := activeUser(t, st, "b@example.org", "B")
		for _, user := range []*User{u, v} {
			if _, err := st.SetPushoverKey(user.ID, "key-"+user.Email); err != nil {
				t.Fatal(err)
			}
		}
		queued := func(user *User) int {
			t.Helper()
			var n int
			if err := st.db.QueryRow(`SELECT COUNT(*) FROM notification_pushover_jobs WHERE user_id = ?`, user.ID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		queue := func() {
			t.Helper()
			out := NotifyOutbox{PushoverMessages: []PushoverMessage{
				pushoverMessage(u.ID, "u", clk.Now().Add(time.Hour)), pushoverMessage(v.ID, "v", clk.Now().Add(time.Hour))}}
			if err := st.ApplyNotifyChanges(nil, nil, out); err != nil {
				t.Fatal(err)
			}
		}
		queue()
		if _, err := st.SetPushoverKey(u.ID, "key-"+u.Email); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetPushoverEnabled(u.ID, true); err != nil {
			t.Fatal(err)
		}
		if queued(u) != 1 || queued(v) != 1 {
			t.Fatalf("an unchanged key dropped messages: u=%d v=%d", queued(u), queued(v))
		}
		if _, err := st.SetPushoverKey(u.ID, "other"); err != nil {
			t.Fatal(err)
		}
		if queued(u) != 0 || queued(v) != 1 {
			t.Fatalf("after a new key: u=%d v=%d; want 0 and 1", queued(u), queued(v))
		}
		queue()
		if _, err := st.SetPushoverEnabled(u.ID, false); err != nil {
			t.Fatal(err)
		}
		if queued(u) != 0 || queued(v) != 2 {
			t.Fatalf("after turning off: u=%d v=%d; want 0 and 2", queued(u), queued(v))
		}
		if err := st.DeletePushover(v.ID); err != nil {
			t.Fatal(err)
		}
		if queued(v) != 0 {
			t.Fatalf("after removing the key: v=%d", queued(v))
		}
	})
}
