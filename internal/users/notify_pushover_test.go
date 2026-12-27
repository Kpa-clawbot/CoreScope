package users

import (
	"errors"
	"testing"
	"time"
)

func pushoverMessage(userID int64, text string, expires time.Time) PushoverMessage {
	return PushoverMessage{UserID: userID, Title: "CoreScope", Message: text, URL: "https://example.org/#/nodes/x",
		URLTitle: "Open", ExpiresAt: expires}
}

func TestPushoverKeyLifecycleDropsQueuedMessages(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		if _, ok, err := st.PushoverFor(u.ID); err != nil || ok {
			t.Fatalf("no key yet: ok=%v, %v", ok, err)
		}
		if _, err := st.SetPushoverEnabled(u.ID, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("enable without a key: %v", err)
		}
		p, err := st.SetPushoverKey(u.ID, "ukey1")
		if err != nil || !p.Enabled || p.UserKey != "ukey1" || p.ValidatedAt.IsZero() {
			t.Fatalf("set key: %+v, %v", p, err)
		}
		queue := func(text string) {
			t.Helper()
			out := NotifyOutbox{PushoverMessages: []PushoverMessage{pushoverMessage(u.ID, text, clk.Now().Add(time.Hour))}}
			if err := st.ApplyNotifyChanges(nil, nil, out); err != nil {
				t.Fatal(err)
			}
		}
		due := func() []PushoverJob {
			t.Helper()
			jobs, err := st.DuePushoverJobs(clk.Now(), 10)
			if err != nil {
				t.Fatal(err)
			}
			return jobs
		}
		queue("first")
		if jobs := due(); len(jobs) != 1 || jobs[0].UserKey != "ukey1" || jobs[0].Message != "first" {
			t.Fatalf("queued: %+v", jobs)
		}
		if _, err := st.SetPushoverEnabled(u.ID, false); err != nil {
			t.Fatal(err)
		}
		if jobs := due(); len(jobs) != 0 {
			t.Fatalf("turning off kept %d message(s)", len(jobs))
		}
		queue("while off")
		if jobs := due(); len(jobs) != 0 {
			t.Fatal("queued a message for a user with Pushover off")
		}
		if _, err := st.SetPushoverEnabled(u.ID, true); err != nil {
			t.Fatal(err)
		}
		queue("second")
		if _, err := st.SetPushoverKey(u.ID, "ukey2"); err != nil {
			t.Fatal(err)
		}
		if jobs := due(); len(jobs) != 0 {
			t.Fatal("a new key kept messages queued for the old one")
		}
		queue("third")
		if err := st.DeletePushover(u.ID); err != nil {
			t.Fatal(err)
		}
		if jobs := due(); len(jobs) != 0 {
			t.Fatal("removing the key kept queued messages")
		}
	})
}

func TestPushoverQueueOnlyForActiveUsersAndExpires(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "A")
		b := activeUser(t, st, "b@example.org", "B")
		for _, u := range []*User{a, b} {
			if _, err := st.SetPushoverKey(u.ID, "key-"+u.Email); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.SetStatus(b.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		out := NotifyOutbox{PushoverMessages: []PushoverMessage{
			pushoverMessage(a.ID, "a", clk.Now().Add(time.Hour)),
			pushoverMessage(b.ID, "b", clk.Now().Add(time.Hour)),
			pushoverMessage(a.ID, "already expired", clk.Now()),
		}}
		if err := st.ApplyNotifyChanges(nil, nil, out); err != nil {
			t.Fatal(err)
		}
		jobs, err := st.DuePushoverJobs(clk.Now(), 10)
		if err != nil || len(jobs) != 1 || jobs[0].UserID != a.ID {
			t.Fatalf("due: %+v, %v", jobs, err)
		}
		if err := st.RetryPushoverJob(jobs[0].ID, clk.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if jobs, _ := st.DuePushoverJobs(clk.Now(), 10); len(jobs) != 0 {
			t.Fatal("a retried job was due before its time")
		}
		clk.Advance(2 * time.Minute)
		if jobs, _ := st.DuePushoverJobs(clk.Now(), 10); len(jobs) != 1 || jobs[0].Attempts != 1 {
			t.Fatalf("retry not due: %+v", jobs)
		}
		clk.Advance(time.Hour)
		if jobs, _ := st.DuePushoverJobs(clk.Now(), 10); len(jobs) != 0 {
			t.Fatal("an expired message was due")
		}
		var queued int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM notification_pushover_jobs`).Scan(&queued); err != nil || queued != 1 {
			t.Fatalf("before pruning: %d queued, %v", queued, err)
		}
		if err := st.PrunePushoverJobs(clk.Now()); err != nil {
			t.Fatal(err)
		}
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM notification_pushover_jobs`).Scan(&queued); err != nil || queued != 0 {
			t.Fatalf("after pruning: %d queued, %v", queued, err)
		}
	})
}

// A user gets at most perUserPerDay messages in 24 hours: sent ones plus
// queued ones count, so one user can't use up the instance's monthly cap.
func TestPushoverPerUserDailyLimit(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "A")
		b := activeUser(t, st, "b@example.org", "B")
		for _, u := range []*User{a, b} {
			if _, err := st.SetPushoverKey(u.ID, "key-"+u.Email); err != nil {
				t.Fatal(err)
			}
		}
		queue := func(limit int, ids ...int64) {
			t.Helper()
			out := NotifyOutbox{PushoverPerUserPerDay: limit}
			for _, id := range ids {
				out.PushoverMessages = append(out.PushoverMessages, pushoverMessage(id, "m", clk.Now().Add(time.Hour)))
			}
			if err := st.ApplyNotifyChanges(nil, nil, out); err != nil {
				t.Fatal(err)
			}
		}
		count := func(uid int64) int {
			t.Helper()
			var n int
			if err := st.db.QueryRow(`SELECT COUNT(*) FROM notification_pushover_jobs WHERE user_id = ?`, uid).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		queue(3, a.ID, a.ID, a.ID, a.ID, b.ID)
		if count(a.ID) != 3 || count(b.ID) != 1 {
			t.Fatalf("queued a=%d b=%d; want 3 and 1", count(a.ID), count(b.ID))
		}
		// Two sent and one still queued: still 3 in the window.
		jobs, _ := st.DuePushoverJobs(clk.Now(), 10)
		sent := 0
		for _, j := range jobs {
			if j.UserID == a.ID && sent < 2 {
				if err := st.CompletePushoverJob(j.ID, true); err != nil {
					t.Fatal(err)
				}
				sent++
			}
		}
		queue(3, a.ID)
		if count(a.ID) != 1 {
			t.Fatalf("queued past the limit: %d", count(a.ID))
		}
		if n, err := st.PushoverSentToUserSince(a.ID, clk.Now().Add(-time.Hour)); err != nil || n != 2 {
			t.Fatalf("sent to a = %d, %v", n, err)
		}
		if err := st.RecordPushoverSend(a.ID); err != nil { // a test message counts too
			t.Fatal(err)
		}
		clk.Advance(23 * time.Hour)
		queue(3, a.ID) // the queued message expired: 2 sent + 1 test = 3
		if count(a.ID) != 1 {
			t.Fatal("a test message did not count toward the limit")
		}
		clk.Advance(2 * time.Hour) // the sends are now older than 24 hours
		queue(3, a.ID)
		if count(a.ID) != 2 {
			t.Fatalf("after 24 hours: %d queued; want 2", count(a.ID))
		}
		queue(0, b.ID, b.ID, b.ID, b.ID) // 0: no per-user limit
		if count(b.ID) != 5 {
			t.Fatalf("without a limit: %d queued; want 5", count(b.ID))
		}
		// A deleted user's sends still count toward the instance's cap.
		before, _ := st.PushoverSentSince(time.Unix(0, 0))
		if err := st.Delete(a.ID); err != nil {
			t.Fatal(err)
		}
		if after, _ := st.PushoverSentSince(time.Unix(0, 0)); after != before {
			t.Fatalf("deleting a user changed the sent count: %d -> %d", before, after)
		}
	})
}

func TestPushoverSendsCountAndInvalidKeyDisables(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		u := activeUser(t, st, "a@example.org", "A")
		if _, err := st.SetPushoverKey(u.ID, "old"); err != nil {
			t.Fatal(err)
		}
		if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushoverMessages: []PushoverMessage{
			pushoverMessage(u.ID, "x", clk.Now().Add(time.Hour))}}); err != nil {
			t.Fatal(err)
		}
		jobs, _ := st.DuePushoverJobs(clk.Now(), 10)
		if err := st.CompletePushoverJob(jobs[0].ID, true); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordPushoverSend(u.ID); err != nil {
			t.Fatal(err)
		}
		if n, err := st.PushoverSentSince(clk.Now().Add(-time.Hour)); err != nil || n != 2 {
			t.Fatalf("sent = %d, %v; want 2", n, err)
		}
		clk.Advance(33 * 24 * time.Hour)
		if err := st.RecordPushoverSend(u.ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := st.PushoverSentSince(time.Unix(0, 0)); n != 1 {
			t.Fatalf("old sends not pruned: %d", n)
		}

		if _, err := st.SetPushoverKey(u.ID, "new"); err != nil {
			t.Fatal(err)
		}
		if done, err := st.DisablePushoverKey(u.ID, "old"); err != nil || done {
			t.Fatalf("a rejection of the old key turned off the new one: %v, %v", done, err)
		}
		if done, err := st.DisablePushoverKey(u.ID, "new"); err != nil || !done {
			t.Fatalf("rejected current key: %v, %v", done, err)
		}
		if p, _, _ := st.PushoverFor(u.ID); p.Enabled {
			t.Fatal("still enabled after the key was rejected")
		}
		if err := st.Delete(u.ID); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := st.PushoverFor(u.ID); ok {
			t.Fatal("deleting the account kept its Pushover key")
		}
	})
}

// Two concurrent DuePushoverJobs callers never get the same message; a
// claimed message is not due again until the lease runs out.
func TestPushoverJobsClaimedOnce(t *testing.T) {
	for _, backend := range concurrentBackends() {
		t.Run(backend.name, func(t *testing.T) {
			a, b, clk := backend.open(t)
			u := activeUser(t, a, "a@example.org", "A")
			if _, err := a.SetPushoverKey(u.ID, "ukey"); err != nil {
				t.Fatal(err)
			}
			const jobs = 40
			out := NotifyOutbox{}
			for range jobs {
				out.PushoverMessages = append(out.PushoverMessages, pushoverMessage(u.ID, "m", clk.Now().Add(time.Hour)))
			}
			if err := a.ApplyNotifyChanges(nil, nil, out); err != nil {
				t.Fatal(err)
			}
			now := clk.Now()
			claim := func(st *Store) ([]int64, error) {
				got, err := st.DuePushoverJobs(now, 3)
				ids := make([]int64, len(got))
				for i, j := range got {
					ids[i] = j.ID
				}
				return ids, err
			}
			if got := drainConcurrently(t, a, b, claim); len(got) != jobs {
				t.Fatalf("claimed %d of %d messages", len(got), jobs)
			}
			if got, err := a.DuePushoverJobs(now.Add(JobLease-time.Second), 100); err != nil || len(got) != 0 {
				t.Fatalf("due during the lease: %d, %v", len(got), err)
			}
			if got, err := b.DuePushoverJobs(now.Add(JobLease), 100); err != nil || len(got) != jobs {
				t.Fatalf("due after the lease: %d, %v", len(got), err)
			}
		})
	}
}

// The per-user daily limit holds when two replicas queue the user's last
// allowed message at once.
func TestPushoverPerUserLimitConcurrent(t *testing.T) {
	for _, backend := range concurrentBackends() {
		t.Run(backend.name, func(t *testing.T) {
			a, b, clk := backend.open(t)
			u := activeUser(t, a, "a@example.org", "A")
			if _, err := a.SetPushoverKey(u.ID, "ukey"); err != nil {
				t.Fatal(err)
			}
			const limit = 3
			queue := func(st *Store) error {
				return st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushoverPerUserPerDay: limit,
					PushoverMessages: []PushoverMessage{pushoverMessage(u.ID, "m", clk.Now().Add(time.Hour))}})
			}
			for range limit - 1 {
				if err := queue(a); err != nil {
					t.Fatal(err)
				}
			}
			for round := range 10 {
				for _, err := range runBoth(a, b, queue) {
					if err != nil {
						t.Fatal(err)
					}
				}
				var ids []int64
				rows, err := a.db.Query(`SELECT id FROM notification_pushover_jobs WHERE user_id = ? ORDER BY id`, u.ID)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					ids = append(ids, id)
				}
				rows.Close()
				if len(ids) != limit {
					t.Fatalf("round %d: %d queued; want %d", round, len(ids), limit)
				}
				// Free one slot again (unsent: it doesn't count as sent).
				if err := a.CompletePushoverJob(ids[len(ids)-1], false); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestPushoverSummaryCountsActiveUsersQueueAndSends(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		if got, err := st.PushoverSummaryFor(clk.Now()); err != nil || got.LastSent != nil {
			t.Fatalf("empty: %+v, %v", got, err)
		}
		on := activeUser(t, st, "on@example.org", "On")
		off := activeUser(t, st, "off@example.org", "Off")
		gone := activeUser(t, st, "gone@example.org", "Gone")
		for _, u := range []*User{on, off, gone} {
			if _, err := st.SetPushoverKey(u.ID, "key"+u.Email); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.SetPushoverEnabled(off.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := st.SetStatus(gone.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		if err := st.ApplyNotifyChanges(nil, nil, NotifyOutbox{PushoverMessages: []PushoverMessage{
			pushoverMessage(on.ID, "a", clk.Now().Add(time.Hour)),
			pushoverMessage(on.ID, "b", clk.Now().Add(time.Hour)),
		}}); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordPushoverSend(on.ID); err != nil {
			t.Fatal(err)
		}
		sentAt := clk.Now()
		got, err := st.PushoverSummaryFor(clk.Now().Add(-time.Hour))
		if err != nil || got.Users != 1 || got.Queued != 2 || got.Sent != 1 || got.LastSent == nil || !got.LastSent.Equal(sentAt) {
			t.Fatalf("summary = %+v, %v", got, err)
		}
		clk.Advance(2 * time.Hour)
		got, err = st.PushoverSummaryFor(clk.Now().Add(-time.Hour))
		if err != nil || got.Users != 1 || got.Queued != 0 || got.Sent != 0 {
			t.Fatalf("expired jobs and old sends still counted: %+v, %v", got, err)
		}
		if got.LastSent == nil || !got.LastSent.Equal(sentAt) {
			t.Fatalf("the last send is kept with the log, not the window: %v", got.LastSent)
		}
	})
}
