package users

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func mustClaim(t *testing.T, st *Store, uid int64, pk string, approval bool, want ClaimResult) ClaimOutcome {
	t.Helper()
	o, err := st.ClaimOrRequestRepeater(uid, pk, approval)
	if err != nil {
		t.Fatalf("ClaimOrRequestRepeater(%d): %v", uid, err)
	}
	if o.Result != want {
		t.Fatalf("ClaimOrRequestRepeater(%d) = %d, want %d", uid, o.Result, want)
	}
	return o
}

func claimerIDs(t *testing.T, st *Store, pk string) []int64 {
	t.Helper()
	cs, err := st.RepeaterClaims(pk)
	if err != nil {
		t.Fatalf("RepeaterClaims: %v", err)
	}
	var out []int64
	for _, c := range cs {
		out = append(out, c.UserID)
	}
	return out
}

func pendingIDs(t *testing.T, st *Store, pk string) []int64 {
	t.Helper()
	rs, err := st.PendingClaimRequests(pk)
	if err != nil {
		t.Fatalf("PendingClaimRequests: %v", err)
	}
	var out []int64
	for _, r := range rs {
		out = append(out, r.UserID)
	}
	return out
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestClaimWithoutApprovalJoinsAtOnce(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, false, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, false, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, false, ClaimAlready)
		if got := claimerIDs(t, st, rpk); !sameIDs(got, []int64{a.ID, b.ID}) {
			t.Fatalf("claimers = %v", got)
		}
	})
}

func TestClaimWithApprovalRequestsWhenClaimed(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded) // first claim is immediate
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequestPending)
		mustClaim(t, st, a.ID, rpk, true, ClaimAlready)
		if got := claimerIDs(t, st, rpk); !sameIDs(got, []int64{a.ID}) {
			t.Fatalf("a pending request counted as a claim: claimers = %v", got)
		}
		if got := pendingIDs(t, st, rpk); !sameIDs(got, []int64{b.ID}) {
			t.Fatalf("pending = %v", got)
		}
		// The requester has no edit rights while pending.
		if can, err := st.CanEditRepeater(b, rpk); err != nil || can {
			t.Fatalf("CanEditRepeater(pending requester) = %v, %v", can, err)
		}
	})
}

func TestFirstClaimIsAtomic(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		results := make(chan ClaimResult, 2)
		errs := make(chan error, 2)
		for _, id := range []int64{a.ID, b.ID} {
			go func(id int64) {
				o, err := st.ClaimOrRequestRepeater(id, rpk, true)
				errs <- err
				results <- o.Result
			}(id)
		}
		got := map[ClaimResult]int{}
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
			got[<-results]++
		}
		if got[ClaimAdded] != 1 || got[ClaimRequested] != 1 {
			t.Fatalf("two first claims: %v, want one added and one requested", got)
		}
		if n := len(claimerIDs(t, st, rpk)); n != 1 {
			t.Fatalf("claimers = %d, want 1", n)
		}
	})
}

func TestFirstClaimIsAtomicUnderManyRacers(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		const n = 12
		ids := make([]int64, n)
		for i := range ids {
			ids[i] = activeUser(t, st, fmt.Sprintf("racer%d@example.org", i), fmt.Sprintf("Racer %d", i)).ID
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		results := make([]ClaimOutcome, n)
		errs := make([]error, n)
		for i := range ids {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				results[i], errs[i] = st.ClaimOrRequestRepeater(ids[i], rpk, true)
			}(i)
		}
		close(start)
		wg.Wait()
		got := map[ClaimResult]int{}
		for i := range ids {
			if errs[i] != nil {
				t.Fatalf("racer %d: %v", i, errs[i])
			}
			got[results[i].Result]++
		}
		if got[ClaimAdded] != 1 || got[ClaimRequested] != n-1 {
			t.Fatalf("%d first claims: %v, want one added and %d requested", n, got, n-1)
		}
		if c := len(claimerIDs(t, st, rpk)); c != 1 {
			t.Fatalf("claimers = %d, want 1", c)
		}
		if p := len(pendingIDs(t, st, rpk)); p != n-1 {
			t.Fatalf("pending = %d, want %d", p, n-1)
		}
	})
}

func TestDisabledClaimerLeavesRepeaterOpen(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		if err := st.SetStatus(a.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		mustClaim(t, st, b.ID, rpk, true, ClaimAdded)
	})
}

func TestApproveClaimRequest(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if err := st.ApproveClaimRequest(rpk, b.ID, false); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if got := claimerIDs(t, st, rpk); !sameIDs(got, []int64{a.ID, b.ID}) {
			t.Fatalf("claimers = %v", got)
		}
		if got := pendingIDs(t, st, rpk); len(got) != 0 {
			t.Fatalf("pending after approve = %v", got)
		}
		if err := st.ApproveClaimRequest(rpk, b.ID, false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("second approve = %v, want ErrNotFound", err)
		}
	})
}

func TestApproveOverrulesDecline(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if err := st.DeclineClaimRequest(rpk, b.ID, a.ID); err != nil {
			t.Fatal(err)
		}
		if err := st.ApproveClaimRequest(rpk, b.ID, true); err != nil {
			t.Fatalf("overrule: %v", err)
		}
		if got := claimerIDs(t, st, rpk); !sameIDs(got, []int64{a.ID, b.ID}) {
			t.Fatalf("claimers = %v", got)
		}
		if err := st.ApproveClaimRequest(rpk, b.ID, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("overrule with no request left = %v, want ErrNotFound", err)
		}
	})
}

func TestDeclineCooldown(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if err := st.DeclineClaimRequest(rpk, b.ID, a.ID); err != nil {
			t.Fatalf("Decline: %v", err)
		}
		if got := pendingIDs(t, st, rpk); len(got) != 0 {
			t.Fatalf("declined request still pending: %v", got)
		}
		if err := st.DeclineClaimRequest(rpk, b.ID, a.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("second decline = %v, want ErrNotFound", err)
		}
		if err := st.ApproveClaimRequest(rpk, b.ID, false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("approve after decline = %v, want ErrNotFound", err)
		}
		// A declined request cannot be withdrawn to dodge the cooldown.
		if err := st.WithdrawClaimRequest(b.ID, rpk); !errors.Is(err, ErrNotFound) {
			t.Fatalf("withdraw declined = %v, want ErrNotFound", err)
		}
		declinedAt := clk.Now()
		clk.Advance(ClaimRequestCooldown - time.Second)
		o := mustClaim(t, st, b.ID, rpk, true, ClaimDeclinedRecently)
		if want := declinedAt.Add(ClaimRequestCooldown); !o.RetryAt.Equal(want) {
			t.Fatalf("RetryAt = %v, want %v", o.RetryAt, want)
		}
		clk.Advance(time.Second)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if got := pendingIDs(t, st, rpk); !sameIDs(got, []int64{b.ID}) {
			t.Fatalf("pending after re-request = %v", got)
		}
	})
}

func TestWithdrawClaimRequest(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		if err := st.WithdrawClaimRequest(b.ID, rpk); !errors.Is(err, ErrNotFound) {
			t.Fatalf("withdraw with none = %v", err)
		}
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if err := st.WithdrawClaimRequest(b.ID, rpk); err != nil {
			t.Fatalf("withdraw: %v", err)
		}
		if got := pendingIDs(t, st, rpk); len(got) != 0 {
			t.Fatalf("pending after withdraw = %v", got)
		}
		// Withdrawing is not a decline: asking again works at once.
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
	})
}

func TestRequestsStayPendingWhenLastClaimerLeaves(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		c := activeUser(t, st, "c@example.org", "Carol")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		if err := st.UnclaimRepeater(a.ID, rpk); err != nil {
			t.Fatal(err)
		}
		// Nothing is approved on its own.
		if got := claimerIDs(t, st, rpk); len(got) != 0 {
			t.Fatalf("claimers = %v, want none", got)
		}
		if got := pendingIDs(t, st, rpk); !sameIDs(got, []int64{b.ID}) {
			t.Fatalf("pending = %v", got)
		}
		// The repeater is unclaimed, so a new claim is immediate again, and the
		// new claimer can then review the old request.
		mustClaim(t, st, c.ID, rpk, true, ClaimAdded)
		if ok, err := st.CanReviewClaimRequests(c, rpk, false); err != nil || !ok {
			t.Fatalf("new claimer CanReview = %v, %v", ok, err)
		}
	})
}

func TestClaimRemovesOwnRequestRow(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		// The policy is switched back to open: the requester's claim lands, and
		// their request goes with it.
		mustClaim(t, st, b.ID, rpk, false, ClaimAdded)
		if got := pendingIDs(t, st, rpk); len(got) != 0 {
			t.Fatalf("pending = %v", got)
		}
		if rs, err := st.ClaimRequestsByUser(b.ID); err != nil || len(rs) != 0 {
			t.Fatalf("ClaimRequestsByUser = %v, %v", rs, err)
		}
	})
}

func TestDisabledAndDeletedRequesters(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		c := activeUser(t, st, "c@example.org", "Carol")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		mustClaim(t, st, c.ID, rpk, true, ClaimRequested)
		if err := st.SetStatus(b.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		if got := pendingIDs(t, st, rpk); !sameIDs(got, []int64{c.ID}) {
			t.Fatalf("pending = %v, want only the active requester", got)
		}
		if err := st.ApproveClaimRequest(rpk, b.ID, false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("approve disabled requester = %v, want ErrNotFound", err)
		}
		if err := st.Delete(c.ID); err != nil {
			t.Fatal(err)
		}
		all, err := st.AllPendingClaimRequests()
		if err != nil || len(all) != 0 {
			t.Fatalf("AllPendingClaimRequests = %v, %v", all, err)
		}
		if rs, err := st.ClaimRequestsByUser(c.ID); err != nil || len(rs) != 0 {
			t.Fatalf("deleted requester's rows = %v, %v", rs, err)
		}
	})
}

func TestCanReviewClaimRequests(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		adm := activeUser(t, st, "admin@example.org", "Admin")
		if err := st.SetRole(adm.ID, RoleAdmin); err != nil {
			t.Fatal(err)
		}
		adm, _ = st.GetByID(adm.ID)
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		cases := []struct {
			name      string
			u         *User
			adminOnly bool
			want      bool
		}{
			{"claimer", a, false, true},
			{"claimer, admin only", a, true, false},
			{"other user", b, false, false},
			{"admin", adm, false, true},
			{"admin, admin only", adm, true, true},
			{"nobody", nil, false, false},
		}
		for _, tc := range cases {
			got, err := st.CanReviewClaimRequests(tc.u, rpk, tc.adminOnly)
			if err != nil || got != tc.want {
				t.Errorf("%s: CanReview = %v, %v; want %v", tc.name, got, err, tc.want)
			}
		}
		if err := st.SetStatus(a.ID, StatusDisabled); err != nil {
			t.Fatal(err)
		}
		a, _ = st.GetByID(a.ID)
		if got, _ := st.CanReviewClaimRequests(a, rpk, false); got {
			t.Error("disabled claimer can review")
		}
	})
}

func TestPendingClaimRequestsOfUserRepeaters(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, _ := newTestStore(t)
		a := activeUser(t, st, "a@example.org", "Alice")
		b := activeUser(t, st, "b@example.org", "Bob")
		c := activeUser(t, st, "c@example.org", "Carol")
		mustClaim(t, st, a.ID, rpk, true, ClaimAdded)
		mustClaim(t, st, c.ID, rpk2, true, ClaimAdded)
		mustClaim(t, st, b.ID, rpk, true, ClaimRequested)
		mustClaim(t, st, b.ID, rpk2, true, ClaimRequested)
		got, err := st.PendingClaimRequestsOfUserRepeaters(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got[rpk]) != 1 || got[rpk][0].UserID != b.ID || got[rpk][0].DisplayName != "Bob" {
			t.Fatalf("requests on Alice's repeaters = %+v", got)
		}
		mine, err := st.ClaimRequestsByUser(b.ID)
		if err != nil || len(mine) != 2 {
			t.Fatalf("ClaimRequestsByUser = %v, %v", mine, err)
		}
		for _, r := range mine {
			if r.DeclinedAt != nil {
				t.Fatalf("pending request has DeclinedAt: %+v", r)
			}
		}
	})
}

func TestClaimRequestMailDue(t *testing.T) {
	forEachBackend(t, func(t *testing.T, newTestStore storeFactory) {
		st, clk := newTestStore(t)
		bob := activeUser(t, st, "bob@example.org", "Bob")
		due := func() bool {
			t.Helper()
			ok, err := st.ClaimRequestMailDue(revPK, bob.ID, 24*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		if !due() {
			t.Fatal("first request not due")
		}
		clk.Advance(23 * time.Hour)
		if due() {
			t.Fatal("a second request within the window was due")
		}
		// The refused check did not move the window.
		clk.Advance(time.Hour + time.Second)
		if !due() {
			t.Fatal("a request after the window was not due")
		}
		if due() {
			t.Fatal("due twice in a row")
		}
	})
}
