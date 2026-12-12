package main

import (
	"log"
	"net/http"
	"time"

	"github.com/meshcore-analyzer/users"
)

// pushoverAdminStatus is the read-only Pushover card on Admin →
// Notifications. Pushover is configured on the server (token in the
// environment, settings in config.json) and set up by each user on their
// account page, so there is nothing for an admin to change here.
type pushoverAdminStatus struct {
	// State is configured, not_configured or notifications_disabled.
	State string `json:"state"`
	// Connect is true when users get "Connect Pushover" (a subscription
	// code is configured) rather than pasting their user key.
	Connect     bool `json:"connect,omitempty"`
	Users       int  `json:"users"`
	Queued      int  `json:"queued"`
	Sent30d     int  `json:"sent30d"`
	MaxPerMonth int  `json:"maxPerMonth,omitempty"`
	// LastSentAt is the newest send the log keeps (about 32 days).
	LastSentAt *string `json:"lastSentAt,omitempty"`
}

func (s *Server) handlePushoverAdminStatus(w http.ResponseWriter, _ *http.Request, _ *users.User, _ *users.Session) {
	w.Header().Set("Cache-Control", "no-store")
	a := s.auth
	out := pushoverAdminStatus{State: "not_configured"}
	switch ps := a.set.notify.pushover; {
	case !a.set.notify.enabled:
		out.State = "notifications_disabled"
	case ps != nil:
		sum, err := a.st.PushoverSummaryFor(a.now().Add(-30 * 24 * time.Hour))
		if err != nil {
			log.Printf("[notify] Pushover admin status: %v", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		out = pushoverAdminStatus{State: "configured", Connect: ps.subscriptionCode != "",
			Users: sum.Users, Queued: sum.Queued, Sent30d: sum.Sent, MaxPerMonth: ps.maxPerMonth,
			LastSentAt: rfc3339Ptr(sum.LastSent)}
	}
	writeJSON(w, out)
}
