package main

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/users"
)

func claimReqPath(pk string, uid int64, what string) string {
	return "/api/repeaters/" + pk + "/claim-requests/" + strconv.FormatInt(uid, 10) + "/" + what
}

func boolField(t *testing.T, name string, p *bool) bool {
	t.Helper()
	if p == nil {
		t.Fatalf("%s missing", name)
	}
	return *p
}

func TestClaimApprovalOpenUnchanged(t *testing.T) {
	f := repeaterFixture(t)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	w := f.do("POST", repPath(rpkA, "claim"), nil, as(bob))
	expectStatus(t, w, http.StatusOK)
	got := decode[repeaterInfoJSON](t, w)
	if !boolField(t, "claimedByMe", got.ClaimedByMe) || boolField(t, "claimPending", got.ClaimPending) ||
		boolField(t, "claimNeedsApproval", got.ClaimNeedsApproval) || len(got.Claimers) != 2 {
		t.Fatalf("open policy: %+v", got)
	}
}

func TestClaimRequestApproveFlow(t *testing.T) {
	f := repeaterFixture(t)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	carol := f.registerAndActivate(t, "carol@example.org", "Carol", pw)

	// The first claim is immediate.
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)

	got := decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(bob)))
	if !boolField(t, "claimNeedsApproval", got.ClaimNeedsApproval) {
		t.Fatal("claimNeedsApproval false for a claimed repeater under claimers")
	}

	w := f.do("POST", repPath(rpkA, "claim"), nil, as(bob))
	expectStatus(t, w, http.StatusAccepted)
	got = decode[repeaterInfoJSON](t, w)
	if boolField(t, "claimedByMe", got.ClaimedByMe) || !boolField(t, "claimPending", got.ClaimPending) ||
		boolField(t, "canEdit", got.CanEdit) || boolField(t, "claimNeedsApproval", got.ClaimNeedsApproval) ||
		len(got.Claimers) != 1 || got.ClaimRequests != nil {
		t.Fatalf("after request: %+v", got)
	}
	if rows := auditOf(t, f, bob.me.ID, "repeater.claim.request"); len(rows) != 1 || rows[0].Detail["pubkey"] != rpkA {
		t.Fatalf("request audit = %+v", rows)
	}
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	if rows := auditOf(t, f, bob.me.ID, "repeater.claim.request"); len(rows) != 1 {
		t.Fatalf("a repeat request wrote another audit row: %d", len(rows))
	}
	expectStatus(t, f.do("PUT", repPath(rpkA, "info"), map[string]any{"heightM": 20}, as(bob)), http.StatusForbidden)

	// The claimer sees the request; nobody else does.
	got = decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(alice)))
	if len(got.ClaimRequests) != 1 || got.ClaimRequests[0].UserID != bob.me.ID || got.ClaimRequests[0].DisplayName != "Bob" {
		t.Fatalf("claimer's view of requests = %+v", got.ClaimRequests)
	}
	if got = decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(carol))); got.ClaimRequests != nil {
		t.Fatalf("a non-claimer sees requests: %+v", got.ClaimRequests)
	}
	if got = decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil)); got.ClaimRequests != nil || got.ClaimPending != nil {
		t.Fatalf("the public view leaks request fields: %+v", got)
	}

	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(carol)), http.StatusForbidden)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(bob)), http.StatusForbidden)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(alice)), http.StatusOK)
	if rows := auditOf(t, f, alice.me.ID, "repeater.claim.approve"); len(rows) != 1 || rows[0].Detail["pubkey"] != rpkA ||
		rows[0].TargetUserID == nil || *rows[0].TargetUserID != bob.me.ID {
		t.Fatalf("approve audit = %+v", rows)
	}
	got = decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(bob)))
	if !boolField(t, "claimedByMe", got.ClaimedByMe) || !boolField(t, "canEdit", got.CanEdit) || boolField(t, "claimPending", got.ClaimPending) {
		t.Fatalf("after approval: %+v", got)
	}
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(alice)), http.StatusNotFound)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, carol.me.ID, "decline"), nil, as(alice)), http.StatusNotFound)
}

func TestClaimRequestDeclineCooldown(t *testing.T) {
	f := repeaterFixture(t)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "decline"), nil, as(alice)), http.StatusOK)
	if rows := auditOf(t, f, alice.me.ID, "repeater.claim.decline"); len(rows) != 1 {
		t.Fatalf("decline audit = %+v", rows)
	}
	w := f.do("POST", repPath(rpkA, "claim"), nil, as(bob))
	// 409, never 429: a client must not read a decline as a rate limit.
	expectStatus(t, w, http.StatusConflict)
	if ra := w.Header().Get("Retry-After"); ra != "" {
		t.Fatalf("Retry-After = %q on a declined request", ra)
	}
	body := decode[claimDeclinedJSON](t, w)
	retry, err := time.Parse(time.RFC3339, body.RetryAt)
	if err != nil || !retry.After(time.Now()) || time.Until(retry) > users.ClaimRequestCooldown {
		t.Fatalf("retryAt = %q (%v)", body.RetryAt, err)
	}
	if !strings.Contains(body.Error, "declined") || !strings.Contains(body.Error, body.RetryAt) {
		t.Fatalf("error = %q", body.Error)
	}
	// A declined request cannot be withdrawn to skip the wait.
	expectStatus(t, f.do("DELETE", repPath(rpkA, "claim"), nil, as(bob)), http.StatusNotFound)

	later := time.Now().Add(users.ClaimRequestCooldown + time.Minute)
	f.st.SetClock(func() time.Time { return later })
	f.srv.auth.now = func() time.Time { return later }
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
}

// An admin can overrule a claimer's decline; the claimer cannot.
func TestAdminOverrulesDecline(t *testing.T) {
	f := repeaterFixture(t, "boss@example.org")
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	boss := f.registerAndActivate(t, "boss@example.org", "Boss", pw)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "decline"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(alice)), http.StatusNotFound)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(boss)), http.StatusOK)
	got := decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(bob)))
	if !boolField(t, "claimedByMe", got.ClaimedByMe) || !boolField(t, "canEdit", got.CanEdit) {
		t.Fatalf("after the admin overruled the decline: %+v", got)
	}
	if rows := auditOf(t, f, boss.me.ID, "repeater.claim.approve"); len(rows) != 1 {
		t.Fatalf("approve audit = %+v", rows)
	}
}

func TestClaimRequestWithdraw(t *testing.T) {
	f := repeaterFixture(t)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	w := f.do("DELETE", repPath(rpkA, "claim"), nil, as(bob))
	expectStatus(t, w, http.StatusOK)
	if got := decode[repeaterInfoJSON](t, w); boolField(t, "claimPending", got.ClaimPending) {
		t.Fatal("still pending after withdraw")
	}
	if rows := auditOf(t, f, bob.me.ID, "repeater.claim.withdraw"); len(rows) != 1 {
		t.Fatalf("withdraw audit = %+v", rows)
	}
	if rows := auditOf(t, f, bob.me.ID, "repeater.unclaim"); len(rows) != 0 {
		t.Fatalf("withdraw logged as unclaim: %+v", rows)
	}
	expectStatus(t, f.do("DELETE", repPath(rpkA, "claim"), nil, as(bob)), http.StatusNotFound)
}

func TestClaimApprovalAdminPolicy(t *testing.T) {
	f := repeaterFixture(t, "boss@example.org")
	f.srv.auth.set.claimApproval = claimApprovalAdmin
	boss := f.registerAndActivate(t, "boss@example.org", "Boss", pw)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)

	// Under admin, the claimer neither sees nor reviews requests.
	if got := decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(alice))); got.ClaimRequests != nil {
		t.Fatalf("claimer sees requests under admin: %+v", got.ClaimRequests)
	}
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(alice)), http.StatusForbidden)
	my := decode[myRepeatersJSON](t, f.do("GET", "/api/account/repeaters", nil, as(alice)))
	if len(my.Repeaters) != 1 || my.Repeaters[0].ClaimRequests != nil {
		t.Fatalf("claimer's My repeaters under admin = %+v", my)
	}

	q := decode[adminClaimRequestsJSON](t, f.do("GET", "/api/admin/repeater-claim-requests", nil, as(boss)))
	if len(q.Requests) != 1 || q.Requests[0].UserID != bob.me.ID || q.Requests[0].Pubkey != rpkA {
		t.Fatalf("admin queue = %+v", q)
	}
	expectStatus(t, f.do("GET", "/api/admin/repeater-claim-requests", nil, as(alice)), http.StatusForbidden)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, as(boss)), http.StatusOK)
	// An admin's own claim lands at once.
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(boss)), http.StatusOK)
	if q = decode[adminClaimRequestsJSON](t, f.do("GET", "/api/admin/repeater-claim-requests", nil, as(boss))); len(q.Requests) != 0 {
		t.Fatalf("admin queue after approve = %+v", q)
	}
}

func TestMyRepeatersClaimRequests(t *testing.T) {
	f := repeaterFixture(t)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)

	mine := decode[myRepeatersJSON](t, f.do("GET", "/api/account/repeaters", nil, as(alice)))
	if len(mine.Repeaters) != 1 || len(mine.Repeaters[0].ClaimRequests) != 1 || mine.Repeaters[0].ClaimRequests[0].UserID != bob.me.ID {
		t.Fatalf("claimer's My repeaters = %+v", mine)
	}
	theirs := decode[myRepeatersJSON](t, f.do("GET", "/api/account/repeaters", nil, as(bob)))
	if len(theirs.Repeaters) != 0 || len(theirs.Requested) != 1 || theirs.Requested[0].Pubkey != rpkA || theirs.Requested[0].RequestedAt == "" {
		t.Fatalf("requester's My repeaters = %+v", theirs)
	}
}

func TestClaimRequestReviewFromApp(t *testing.T) {
	f := repeaterFixture(t)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	carol := f.registerAndActivate(t, "carol@example.org", "Carol", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	tok := f.scopedToken(t, "bob@example.org", "Phone", deviceScopeRepeaterClaim, deviceScopeRepeaterEdit)
	// A claim token can ask to join.
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, bearer(tok)), http.StatusAccepted)
	if rows := auditOf(t, f, bob.me.ID, "repeater.claim.request"); len(rows) != 1 || rows[0].Detail["via"] != "device" {
		t.Fatalf("device request audit = %+v", rows)
	}
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(carol)), http.StatusAccepted)

	// An edit-only token may not review; a claim token of a claimer may.
	editTok := f.scopedToken(t, "alice@example.org", "Laptop", deviceScopeRepeaterEdit)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, bearer(editTok)), http.StatusForbidden)
	aliceTok := f.scopedToken(t, "alice@example.org", "Tablet", deviceScopeRepeaterClaim)
	my := decode[myRepeatersJSON](t, f.do("GET", "/api/account/repeaters", nil, bearer(aliceTok)))
	if len(my.Repeaters) != 1 || len(my.Repeaters[0].ClaimRequests) != 2 {
		t.Fatalf("claimer's app sees requests: %+v", my)
	}
	w := f.do("POST", claimReqPath(rpkA, bob.me.ID, "approve"), nil, bearer(aliceTok))
	expectStatus(t, w, http.StatusOK)
	if got := decode[repeaterInfoJSON](t, w); len(got.ClaimRequests) != 1 || got.ClaimRequests[0].UserID != carol.me.ID {
		t.Fatalf("after approving from the app: %+v", got.ClaimRequests)
	}
	expectStatus(t, f.do("POST", claimReqPath(rpkA, carol.me.ID, "decline"), nil, bearer(aliceTok)), http.StatusOK)
	if rows := auditOf(t, f, alice.me.ID, "repeater.claim.approve"); len(rows) != 1 || rows[0].Detail["via"] != "device" {
		t.Fatalf("device approve audit = %+v", rows)
	}
	if rows := auditOf(t, f, alice.me.ID, "repeater.claim.decline"); len(rows) != 1 || rows[0].Detail["via"] != "device" {
		t.Fatalf("device decline audit = %+v", rows)
	}
	got := decode[repeaterInfoJSON](t, f.do("GET", repPath(rpkA, "info"), nil, as(bob)))
	if !boolField(t, "claimedByMe", got.ClaimedByMe) {
		t.Fatal("bob is not a claimer after the app approved him")
	}

	// A token of someone who may not review gets the same 403 as the browser.
	carolTok := f.scopedToken(t, "carol@example.org", "Phone", deviceScopeRepeaterClaim)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, alice.me.ID, "approve"), nil, bearer(carolTok)), http.StatusForbidden)
}

func TestRepeaterRouteReview(t *testing.T) {
	for path, want := range map[string]string{
		"/api/repeaters/" + rpkA + "/claim-requests/5/approve": "review",
		"/api/repeaters/" + rpkA + "/claim-requests/5/decline": "review",
		"/api/repeaters/" + rpkA + "/claim-requests/5/other":   "",
		"/api/repeaters/" + rpkA + "/claim-requests//approve":  "",
		"/api/repeaters/" + rpkA + "/claim-requests":           "",
		"/api/repeaters/" + rpkA + "/claim":                    "claim",
	} {
		if got := repeaterRoute(path); got != want {
			t.Errorf("repeaterRoute(%q) = %q; want %q", path, got, want)
		}
	}
	if got := bearerScopesFor(http.MethodGet, "/api/repeaters/"+rpkA+"/claim-requests/5/approve"); got != nil {
		t.Fatalf("GET on a review route takes a token: %v", got)
	}
}

func TestAdminDetailAndExportListClaimRequests(t *testing.T) {
	f := repeaterFixture(t, "boss@example.org")
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	boss := f.registerAndActivate(t, "boss@example.org", "Boss", pw)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	d := decode[adminUserDetailJSON](t, f.do("GET", "/api/admin/users/"+strconv.FormatInt(bob.me.ID, 10), nil, as(boss)))
	if len(d.RepeaterClaimRequests) != 1 || d.RepeaterClaimRequests[0].Pubkey != rpkA || d.RepeaterClaimRequests[0].DeclinedAt != nil {
		t.Fatalf("admin detail requests = %+v", d.RepeaterClaimRequests)
	}
	x := decode[accountExport](t, f.do("GET", "/api/account/export", nil, as(bob)))
	if len(x.RepeaterClaimRequests) != 1 || x.RepeaterClaimRequests[0].Pubkey != rpkA {
		t.Fatalf("export requests = %+v", x.RepeaterClaimRequests)
	}
}
