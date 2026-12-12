package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/users"
)

// claimMailFixture: notifications on, rpkA a known repeater named
// "Hill Top", and claims needing approval under policy.
func claimMailFixture(t *testing.T, policy string) *notifyFixture {
	t.Helper()
	f := newNotifyFixture(t, defaultNotifySettings())
	f.srv.db = setupTestDB(t)
	seedNode(t, f.srv.db, rpkA, "repeater")
	f.setNode(rpkA, "Hill Top", "repeater", 0, nil)
	f.srv.auth.set.claimApproval = policy
	return f
}

// mailsTo returns the subjects of the notify mails sent to addr.
func mailsTo(f *notifyFixture, addr string) []string {
	var subjects []string
	for _, m := range f.notifyMails() {
		if m.To == addr {
			subjects = append(subjects, m.Subject)
		}
	}
	return subjects
}

func TestClaimRequestMailsClaimers(t *testing.T) {
	f := claimMailFixture(t, claimApprovalClaimers)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	dave := f.registerAndActivate(t, "dave@example.org", "Dave", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(dave)), http.StatusAccepted)
	expectStatus(t, f.do("POST", claimReqPath(rpkA, dave.me.ID, "approve"), nil, as(alice)), http.StatusOK)
	f.srv.auth.waitAudits()
	if got := mailsTo(f, "alice@example.org"); len(got) != 1 || !strings.HasSuffix(got[0], "Dave asked to help maintain Hill Top") {
		t.Fatalf("alice's mails after Dave's request = %v", got)
	}

	// Dave turns the event off; Alice keeps it.
	if _, err := f.st.SetNotifyPrefs(dave.me.ID, true, users.NodeNotifyEvents); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	f.srv.auth.waitAudits()
	if got := mailsTo(f, "alice@example.org"); len(got) != 2 {
		t.Fatalf("alice's mails after Bob's request = %v", got)
	}
	if got := mailsTo(f, "dave@example.org"); len(got) != 0 {
		t.Fatalf("dave turned the mail off but got %v", got)
	}
	if got := mailsTo(f, "bob@example.org"); len(got) != 0 {
		t.Fatalf("the requester was mailed: %v", got)
	}
	all := f.notifyMails()
	m := all[len(all)-1]
	if !strings.Contains(m.Text, "/#/nodes/"+rpkA) || m.Headers["List-Unsubscribe-Post"] == "" {
		t.Fatalf("mail lacks the review link or unsubscribe headers: %+v", m)
	}

	// Asking again while pending sends nothing new.
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	f.srv.auth.waitAudits()
	if got := mailsTo(f, "alice@example.org"); len(got) != 2 {
		t.Fatalf("a repeated request mailed again: %v", got)
	}
}

func TestClaimRequestMailsAdminsUnderAdminPolicy(t *testing.T) {
	f := claimMailFixture(t, claimApprovalAdmin)
	f.registerAndActivate(t, "admin@example.org", "Admin", pw)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	f.srv.auth.waitAudits()
	if got := mailsTo(f, "admin@example.org"); len(got) != 1 {
		t.Fatalf("admin's mails = %v", got)
	}
	if got := mailsTo(f, "alice@example.org"); len(got) != 0 {
		t.Fatalf("a claimer was mailed under the admin policy: %v", got)
	}
}

func TestClaimRequestMailNeedsNotificationsAndApproval(t *testing.T) {
	// Notifications off: the request still lands, nothing is mailed.
	off := defaultNotifySettings()
	off.enabled = false
	f := newNotifyFixture(t, off)
	f.srv.db = setupTestDB(t)
	seedNode(t, f.srv.db, rpkA, "repeater")
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	f.srv.auth.waitAudits()
	if got := f.notifyMails(); len(got) != 0 {
		t.Fatalf("mailed with notifications off: %+v", got)
	}

	// Open policy: no requests, no mails, and the event is not offered.
	g := claimMailFixture(t, claimApprovalOpen)
	carol := g.registerAndActivate(t, "carol@example.org", "Carol", pw)
	expectStatus(t, g.do("POST", repPath(rpkA, "claim"), nil, as(carol)), http.StatusOK)
	acct := decode[notifyAccountJSON](t, g.do("GET", "/api/account/notifications", nil, as(carol)))
	if slices.Contains(acct.AvailableEvents, users.NotifyRepeaterClaimRequest) || slices.Contains(acct.Events, users.NotifyRepeaterClaimRequest) {
		t.Fatalf("claim request event offered under open: %+v", acct)
	}
}

// While the event is not offered, saving the other choices keeps it, so
// switching the policy back on restores the user's choice.
func TestClaimRequestEventSurvivesOpenPolicy(t *testing.T) {
	f := claimMailFixture(t, claimApprovalClaimers)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	acct := decode[notifyAccountJSON](t, f.do("GET", "/api/account/notifications", nil, as(alice)))
	if !slices.Contains(acct.AvailableEvents, users.NotifyRepeaterClaimRequest) || !slices.Contains(acct.Events, users.NotifyRepeaterClaimRequest) {
		t.Fatalf("event not offered and chosen by default: %+v", acct)
	}
	f.srv.auth.set.claimApproval = claimApprovalOpen
	expectStatus(t, f.do("PUT", "/api/account/notifications", map[string]any{"enabled": true, "events": []string{users.NotifyNodeOffline}}, as(alice)), http.StatusOK)
	f.srv.auth.set.claimApproval = claimApprovalClaimers
	acct = decode[notifyAccountJSON](t, f.do("GET", "/api/account/notifications", nil, as(alice)))
	if !slices.Contains(acct.Events, users.NotifyRepeaterClaimRequest) || slices.Contains(acct.Events, users.NotifyNodeBattery) {
		t.Fatalf("after saving under open = %v", acct.Events)
	}
	// Under claimers, unticking it sticks.
	expectStatus(t, f.do("PUT", "/api/account/notifications", map[string]any{"enabled": true, "events": []string{users.NotifyNodeOffline}}, as(alice)), http.StatusOK)
	acct = decode[notifyAccountJSON](t, f.do("GET", "/api/account/notifications", nil, as(alice)))
	if slices.Contains(acct.Events, users.NotifyRepeaterClaimRequest) {
		t.Fatalf("unticked event still chosen: %v", acct.Events)
	}
}

// Withdrawing and asking again is a new request, but the reviewers hear
// about one requester and repeater at most once a day.
func TestClaimRequestMailOncePerDayAcrossWithdraw(t *testing.T) {
	f := claimMailFixture(t, claimApprovalClaimers)
	alice := f.registerAndActivate(t, "alice@example.org", "Alice", pw)
	bob := f.registerAndActivate(t, "bob@example.org", "Bob", pw)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(alice)), http.StatusOK)
	for i := 0; i < 5; i++ {
		expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
		f.srv.auth.waitAudits()
		expectStatus(t, f.do("DELETE", repPath(rpkA, "claim"), nil, as(bob)), http.StatusOK)
	}
	if got := mailsTo(f, "alice@example.org"); len(got) != 1 {
		t.Fatalf("five requests in a row mailed %d times: %v", len(got), got)
	}
	f.clk.Advance(claimRequestMailWindow + time.Minute)
	expectStatus(t, f.do("POST", repPath(rpkA, "claim"), nil, as(bob)), http.StatusAccepted)
	f.srv.auth.waitAudits()
	if got := mailsTo(f, "alice@example.org"); len(got) != 2 {
		t.Fatalf("a request a day later was not mailed: %v", got)
	}
}
