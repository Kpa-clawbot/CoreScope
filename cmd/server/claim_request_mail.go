package main

import (
	"context"
	"log"
	"net/url"
	"time"

	"github.com/meshcore-analyzer/mailer"
	"github.com/meshcore-analyzer/users"
)

// claimRequestMailWindow: the reviewers hear about one requester's requests
// for one repeater at most once in this time.
const claimRequestMailWindow = 24 * time.Hour

// claimApprovalOn: a claim on a repeater with claimers becomes a request
// (policy claimers or admin), so the repeater.claim_request mail is offered.
func (a *authService) claimApprovalOn() bool {
	return a.set != nil && a.set.claimApproval != "" && a.set.claimApproval != claimApprovalOpen
}

// mailClaimRequestAsync mails the reviewers of requester's new request to
// join pk's claimers in the background; waitAudits waits for it too.
func (a *authService) mailClaimRequestAsync(pk string, requester users.User) {
	if a.notify == nil || !a.claimApprovalOn() {
		return
	}
	a.auditWG.Add(1)
	go func() {
		defer a.auditWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*notifySendTimeout)
		defer cancel()
		a.mailClaimRequest(ctx, pk, requester)
	}()
}

// claimRequestReviewers are the active users who may approve or decline a
// request for pk: its active claimers, or under the admin policy the active
// admins. The requester is never one of them.
func (a *authService) claimRequestReviewers(pk string, requesterID int64) ([]users.User, error) {
	var list []users.User
	if a.claimReviewAdminOnly() {
		admins, err := a.st.List(users.ListFilter{Status: users.StatusActive, Role: users.RoleAdmin})
		if err != nil {
			return nil, err
		}
		list = admins
	} else {
		claims, err := a.st.RepeaterClaims(pk)
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(claims))
		for _, c := range claims {
			ids = append(ids, c.UserID)
		}
		byID, err := a.st.UsersByID(ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if u, ok := byID[id]; ok {
				list = append(list, u)
			}
		}
	}
	out := list[:0]
	for _, u := range list {
		if u.ID != requesterID && u.Status == users.StatusActive {
			out = append(out, u)
		}
	}
	return out, nil
}

// mailClaimRequest sends each reviewer who chose repeater.claim_request one
// mail, within the notification mail limits (the mails count toward them).
// It returns the number sent; failures are logged.
func (a *authService) mailClaimRequest(ctx context.Context, pk string, requester users.User) int {
	reviewers, err := a.claimRequestReviewers(pk, requester.ID)
	if err != nil {
		log.Printf("[notify] claim request %s: list reviewers, nothing mailed: %v", pk, err)
		return 0
	}
	if len(reviewers) == 0 {
		return 0
	}
	// Withdrawing and asking again makes a new request; mail about it at
	// most once a day, so one account cannot use up the mail limits.
	due, err := a.st.ClaimRequestMailDue(pk, requester.ID, claimRequestMailWindow)
	if err != nil {
		log.Printf("[notify] claim request %s: check earlier mails, nothing mailed: %v", pk, err)
		return 0
	}
	if !due {
		return 0
	}
	name := ""
	if nodes, err := a.notify.src.nodes([]string{pk}, false); err == nil {
		name = nodes[pk].Name
	}
	total, perUser, err := a.st.NotifyMailCounts(a.notify.now().Add(-24 * time.Hour))
	if err != nil {
		log.Printf("[notify] claim request %s: count mails, nothing mailed: %v", pk, err)
		return 0
	}
	sent := 0
	for i := range reviewers {
		u := reviewers[i]
		p, err := a.st.NotifyPrefsFor(u.ID)
		if err != nil {
			log.Printf("[notify] claim request %s: preferences of user #%d: %v", pk, u.ID, err)
			continue
		}
		if !p.Has(users.NotifyRepeaterClaimRequest) {
			continue
		}
		if why := notifySkipReason(u, p, perUser[u.ID], total, a.set.notify); why != "" {
			if why != notifySkipEmailOff {
				log.Printf("[notify] claim request %s: user #%d not mailed: %s", pk, u.ID, why)
			}
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
		err = a.sendMail(sendCtx, &u, users.NotifyMailPurpose, a.claimRequestMail(u, p, pk, name, requester.DisplayName))
		cancel()
		if err != nil {
			continue // logged by sendMail
		}
		total++
		perUser[u.ID]++
		sent++
	}
	return sent
}

// claimRequestMail tells u that requesterName asked to help maintain the
// repeater pk (named name, possibly empty) and links to its page, where the
// request is approved or declined.
func (a *authService) claimRequestMail(u users.User, p users.NotifyPrefs, pk, name, requesterName string) mailer.Message {
	base := a.set.baseURL.String()
	repeater := mailSafeText(name)
	if repeater == "" {
		repeater = "repeater " + pk[:12]
	}
	who := mailSafeText(requesterName)
	if who == "" {
		who = "Someone"
	}
	why := "You get this mail because you maintain this repeater on " + a.set.baseURL.Host + "."
	if a.claimReviewAdminOnly() {
		why = "You get this mail because you are an admin of " + a.set.baseURL.Host + "."
	}
	msg := a.render(u.Email, u.DisplayName, "notify", mailContent{
		subject:  who + " asked to help maintain " + repeater,
		greeting: "Hello " + u.DisplayName + ",",
		paragraphs: []string{
			who + " asked to join the maintainers of " + repeater + ". Approving lets them edit its details, like the other maintainers.",
			"Approve or decline the request on the repeater's page.",
		},
		actionLabel: "Review the request", actionURL: base + "/#/nodes/" + url.PathEscape(pk),
		footer: &mailLine{text: why + " Turn these mails off under Notifications, or turn all notification mails off with one click:",
			url: a.link("unsubscribe", p.UnsubToken)},
	})
	msg.Headers = notifyUnsubscribeHeaders(base, p.UnsubToken)
	return msg
}

// notifyUnsubscribeHeaders are the one-click unsubscribe headers of every
// notification mail.
func notifyUnsubscribeHeaders(base, token string) map[string]string {
	return map[string]string{
		"List-Unsubscribe":      "<" + base + "/api/notifications/unsubscribe?token=" + url.QueryEscape(token) + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}
}
