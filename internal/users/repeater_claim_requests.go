package users

import (
	"database/sql"
	"errors"
	"time"
)

// ClaimRequestCooldown is how long a declined requester waits before asking
// again for the same repeater.
const ClaimRequestCooldown = 7 * 24 * time.Hour

// ClaimResult is what ClaimOrRequestRepeater did.
type ClaimResult int

const (
	// ClaimAdded: the user is now a claimer.
	ClaimAdded ClaimResult = iota
	// ClaimAlready: the user was already a claimer; nothing changed.
	ClaimAlready
	// ClaimRequested: a new pending request was saved.
	ClaimRequested
	// ClaimRequestPending: the user's request was already pending.
	ClaimRequestPending
	// ClaimDeclinedRecently: a request was declined less than
	// ClaimRequestCooldown ago; ClaimOutcome.RetryAt says when to ask again.
	ClaimDeclinedRecently
)

// ClaimOutcome is the result of ClaimOrRequestRepeater.
type ClaimOutcome struct {
	Result  ClaimResult
	RetryAt time.Time // only with ClaimDeclinedRecently
}

// ClaimRequest is one request to join a repeater's claimers. DeclinedAt is
// nil while it is pending.
type ClaimRequest struct {
	Pubkey      string
	UserID      int64
	DisplayName string
	RequestedAt time.Time
	DeclinedAt  *time.Time
}

// lockRepeater serializes, on Postgres, the transactions that decide who
// holds a repeater, for the rest of tx: under READ COMMITTED two first-claim
// inserts could otherwise both see no claimer and both land. SQLite's single
// writer already does this. A no-op there.
func (s *Store) lockRepeater(tx *sql.Tx, pk string) error {
	if !s.pg {
		return nil
	}
	_, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?::text, 0))`, "repeater_claim:"+pk)
	return err
}

// ClaimOrRequestRepeater claims a repeater for the user. Without approval
// the claim is added at once, as ClaimRepeater always did. With approval it
// is added at once only while the repeater has no active claimer, decided in
// the insert itself so of two first claims exactly one wins; otherwise it
// becomes a pending request. A pending request never counts as a claim. A
// claim that lands removes the user's request row for that repeater.
func (s *Store) ClaimOrRequestRepeater(userID int64, pubkey string, approval bool) (ClaimOutcome, error) {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return ClaimOutcome{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return ClaimOutcome{}, err
	}
	defer tx.Rollback()
	if err := s.lockRepeater(tx, pk); err != nil {
		return ClaimOutcome{}, err
	}
	var one int
	err = tx.QueryRow(`SELECT 1 FROM repeater_claims WHERE pubkey = ? AND user_id = ?`, pk, userID).Scan(&one)
	if err == nil {
		return ClaimOutcome{Result: ClaimAlready}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ClaimOutcome{}, err
	}
	now := s.now()
	var res sql.Result
	if approval {
		res, err = tx.Exec(`INSERT INTO repeater_claims (pubkey, user_id, claimed_at)
			SELECT ?, ?, ? WHERE NOT EXISTS (
				SELECT 1 FROM repeater_claims c JOIN users u ON u.id = c.user_id
				WHERE c.pubkey = ? AND u.status = 'active')`, pk, userID, unix(now), pk)
	} else {
		res, err = tx.Exec(`INSERT INTO repeater_claims (pubkey, user_id, claimed_at) VALUES (?, ?, ?)`, pk, userID, unix(now))
	}
	if err != nil {
		return ClaimOutcome{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ClaimOutcome{}, err
	}
	if n == 1 {
		if _, err := tx.Exec(`DELETE FROM repeater_claim_requests WHERE pubkey = ? AND user_id = ?`, pk, userID); err != nil {
			return ClaimOutcome{}, err
		}
		return ClaimOutcome{Result: ClaimAdded}, tx.Commit()
	}
	var declined sql.NullInt64
	err = tx.QueryRow(`SELECT declined_at FROM repeater_claim_requests WHERE pubkey = ? AND user_id = ?`, pk, userID).Scan(&declined)
	switch {
	case err == nil && !declined.Valid:
		return ClaimOutcome{Result: ClaimRequestPending}, nil
	case err == nil:
		if retry := fromUnix(declined.Int64).Add(ClaimRequestCooldown); now.Before(retry) {
			return ClaimOutcome{Result: ClaimDeclinedRecently, RetryAt: retry}, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return ClaimOutcome{}, err
	}
	if _, err := tx.Exec(`INSERT INTO repeater_claim_requests (pubkey, user_id, requested_at) VALUES (?, ?, ?)
		ON CONFLICT(pubkey, user_id) DO UPDATE SET requested_at = excluded.requested_at, declined_at = NULL, declined_by = NULL`,
		pk, userID, unix(now)); err != nil {
		return ClaimOutcome{}, err
	}
	return ClaimOutcome{Result: ClaimRequested}, tx.Commit()
}

// ClaimRequestMailDue reports whether the reviewers should be mailed about
// requesterID's request for pubkey, and if so records the mail at now: true
// unless one was recorded within window. The check and the record are one
// statement, so of two requests at once only one mails. Records older than
// window are removed on the way.
func (s *Store) ClaimRequestMailDue(pubkey string, requesterID int64, window time.Duration) (bool, error) {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return false, err
	}
	now := unix(s.now())
	cutoff := now - int64(window/time.Second)
	if _, err := s.db.Exec(`DELETE FROM claim_request_mails WHERE mailed_at <= ?`, cutoff); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT INTO claim_request_mails (pubkey, requester_user_id, mailed_at) VALUES (?, ?, ?)
		ON CONFLICT (pubkey, requester_user_id) DO UPDATE SET mailed_at = excluded.mailed_at
		WHERE claim_request_mails.mailed_at <= ?`, pk, requesterID, now, cutoff)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// WithdrawClaimRequest removes the user's pending request; ErrNotFound when
// there is none. A declined request cannot be withdrawn, so the cooldown
// stays.
func (s *Store) WithdrawClaimRequest(userID int64, pubkey string) error {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return err
	}
	return expectOne(s.db.Exec(`DELETE FROM repeater_claim_requests WHERE pubkey = ? AND user_id = ? AND declined_at IS NULL`, pk, userID))
}

// ApproveClaimRequest turns a pending request of an active user into a
// claim; ErrNotFound when there is no such request. With overruleDecline
// (an admin) a declined request is approved too.
func (s *Store) ApproveClaimRequest(pubkey string, requesterID int64, overruleDecline bool) error {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.lockRepeater(tx, pk); err != nil {
		return err
	}
	if err := expectOne(tx.Exec(`DELETE FROM repeater_claim_requests
		WHERE pubkey = ? AND user_id = ? AND (declined_at IS NULL OR ?)
		AND user_id IN (SELECT id FROM users WHERE status = 'active')`, pk, requesterID, overruleDecline)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO repeater_claims (pubkey, user_id, claimed_at) VALUES (?, ?, ?)
		ON CONFLICT (pubkey, user_id) DO NOTHING`,
		pk, requesterID, unix(s.now())); err != nil {
		return err
	}
	return tx.Commit()
}

// DeclineClaimRequest marks a pending request declined by the user by;
// ErrNotFound when there is no such request.
func (s *Store) DeclineClaimRequest(pubkey string, requesterID, by int64) error {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return err
	}
	return expectOne(s.db.Exec(`UPDATE repeater_claim_requests SET declined_at = ?, declined_by = ?
		WHERE pubkey = ? AND user_id = ? AND declined_at IS NULL`, unix(s.now()), by, pk, requesterID))
}

const claimRequestsSelect = `SELECT r.pubkey, r.user_id, u.display_name, r.requested_at, r.declined_at
	FROM repeater_claim_requests r JOIN users u ON u.id = r.user_id`

func scanClaimRequests(rows *sql.Rows) ([]ClaimRequest, error) {
	defer rows.Close()
	var out []ClaimRequest
	for rows.Next() {
		var (
			r        ClaimRequest
			at       int64
			declined sql.NullInt64
		)
		if err := rows.Scan(&r.Pubkey, &r.UserID, &r.DisplayName, &at, &declined); err != nil {
			return nil, err
		}
		r.RequestedAt = fromUnix(at)
		r.DeclinedAt = fromNullUnix(declined)
		out = append(out, r)
	}
	return out, rows.Err()
}

func groupClaimRequests(list []ClaimRequest) map[string][]ClaimRequest {
	out := make(map[string][]ClaimRequest)
	for _, r := range list {
		out[r.Pubkey] = append(out[r.Pubkey], r)
	}
	return out
}

// PendingClaimRequests lists the pending requests of active users for one
// repeater, oldest first.
func (s *Store) PendingClaimRequests(pubkey string) ([]ClaimRequest, error) {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(claimRequestsSelect+` WHERE r.pubkey = ? AND r.declined_at IS NULL AND u.status = 'active'
		ORDER BY r.requested_at, r.user_id`, pk)
	if err != nil {
		return nil, err
	}
	return scanClaimRequests(rows)
}

// MaxPendingClaimRequestsListed bounds AllPendingClaimRequests.
const MaxPendingClaimRequestsListed = 500

// AllPendingClaimRequests lists the pending requests of active users, oldest
// first, at most MaxPendingClaimRequestsListed (the admin queue).
func (s *Store) AllPendingClaimRequests() ([]ClaimRequest, error) {
	rows, err := s.db.Query(claimRequestsSelect+` WHERE r.declined_at IS NULL AND u.status = 'active'
		ORDER BY r.requested_at, r.pubkey, r.user_id LIMIT ?`, MaxPendingClaimRequestsListed)
	if err != nil {
		return nil, err
	}
	return scanClaimRequests(rows)
}

// ClaimRequestsByUser lists every request of a user, pending and declined,
// regardless of their status, newest first.
func (s *Store) ClaimRequestsByUser(userID int64) ([]ClaimRequest, error) {
	rows, err := s.db.Query(claimRequestsSelect+` WHERE r.user_id = ? ORDER BY r.requested_at DESC, r.pubkey`, userID)
	if err != nil {
		return nil, err
	}
	return scanClaimRequests(rows)
}

// PendingClaimRequestsOfUserRepeaters returns the pending requests of active
// users on every repeater the user claimed, by pubkey, in one query (My
// repeaters).
func (s *Store) PendingClaimRequestsOfUserRepeaters(userID int64) (map[string][]ClaimRequest, error) {
	rows, err := s.db.Query(claimRequestsSelect+` WHERE r.declined_at IS NULL AND u.status = 'active'
		AND r.pubkey IN (SELECT pubkey FROM repeater_claims WHERE user_id = ?)
		ORDER BY r.pubkey, r.requested_at, r.user_id`, userID)
	if err != nil {
		return nil, err
	}
	list, err := scanClaimRequests(rows)
	if err != nil {
		return nil, err
	}
	return groupClaimRequests(list), nil
}

// CanReviewClaimRequests: admin always; a non-active user never; with
// adminOnly nobody else; otherwise the repeater's active claimers.
func (s *Store) CanReviewClaimRequests(u *User, pubkey string, adminOnly bool) (bool, error) {
	pk, err := NormalizePubkey(pubkey)
	if err != nil {
		return false, err
	}
	if u == nil || u.Status != StatusActive {
		return false, nil
	}
	if u.Role == RoleAdmin {
		return true, nil
	}
	if adminOnly {
		return false, nil
	}
	var one int
	err = s.db.QueryRow(`SELECT 1 FROM repeater_claims WHERE pubkey = ? AND user_id = ?`, pk, u.ID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
