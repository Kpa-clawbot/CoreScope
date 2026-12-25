package users

// Push relay state shared by every server replica (#2396). Before this, the
// server kept it in files next to users.db (<users.db>.push-relay.json,
// -lifecycle.json, -pending-<hash>.json) and in memory, which only works
// with one server process. These tables (schema v17) hold it for both
// backends; cmd/server imports the old files once on SQLite.
//
// Invariants (the tests in relay_state_test.go pin each one):
//   - push_relay_state has at most one row (id 1). RelayState on an empty
//     table returns the zero RelayState (Revision 0, no enrollment).
//   - SetRelayState is compare-and-set on Revision: it writes only when the
//     stored revision is still expect (0 = no row yet), stores expect+1, and
//     otherwise returns ErrRelayStateChanged and writes nothing.
//   - When SetRelayState changes the enrolled analyzer ID (a new one, or
//     none), it prunes the push state of every other analyzer in the same
//     transaction (PrunePushState semantics, keep = the new analyzer ID),
//     so no replica prunes on its own view.
//   - Credentials (SenderCredential, ProofSeed) are stored sealed with the
//     store's SecretBox (SetSecretBox). Without a box they are stored as
//     "plain:" + value on SQLite; on Postgres a write that carries a
//     credential returns ErrRelayKeyRequired. Reads accept both forms on
//     SQLite; on Postgres a plain value (only a manual edit makes one) is
//     an error. A sealed value without a box, or one that fails to open, is
//     ErrRelayCredentialUnreadable: RelayState, RelayPendingFor and
//     RelayProofSigner return it and nothing else (fail closed).
//     RelayStateSealed reads the same row without opening the credential,
//     and SetRelayState and DeleteRelayPending never open a stored one, so
//     an enrollment whose key is lost can still be shown and cleared.
//     ResealRelaySecrets seals the plain values once a key is
//     configured. Snapshot copies leave the secrets out (snapshot.go).
//   - ApplyNotifyChanges queues out.PushEvents only when, inside its
//     transaction, push_relay_state.revision == out.PushRelayRevision and
//     phase is RelayActive (the row is read FOR SHARE on Postgres, and
//     SetRelayState locks it FOR UPDATE). Otherwise the push events alone
//     are dropped; states and Pushover messages are still written.

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RelayPhase mirrors cmd/server's relayDeliveryPhase; the values are stored.
type RelayPhase int

const (
	RelayActive        RelayPhase = 0
	RelayPaused        RelayPhase = 1
	RelayDisconnecting RelayPhase = 2
	RelayRevoked       RelayPhase = 3
)

// RelayEnrollment is what enrollment with a push relay gave this analyzer.
type RelayEnrollment struct {
	PublicOrigin     string
	RelayOrigin      string
	AnalyzerID       string
	SenderCredential string
	Platforms        []string // empty: the relay's default (iOS and Android)
}

// RelayState is the shared push relay state.
type RelayState struct {
	Enrollment *RelayEnrollment // nil: not enrolled
	Phase      RelayPhase
	Revision   int64 // 0 when there is no row; each SetRelayState adds 1
	UpdatedAt  time.Time
}

// RelayPending is an enrollment in progress with one relay: the credential
// offered to it (kept across retries and restarts), and, only while an
// admin's Enable request is in flight, the Ed25519 seed that answers the
// relay's proof challenge on any replica.
type RelayPending struct {
	RelayOrigin      string
	PublicOrigin     string
	SenderCredential string
	ProofSeed        []byte    // nil when no request is in flight
	ProofUntil       time.Time // zero when no request is in flight
	CreatedAt        time.Time
}

var (
	// ErrRelayStateChanged: another replica wrote the relay state since
	// the caller read it. Read it again and decide again.
	ErrRelayStateChanged = errors.New("users: push relay state changed meanwhile")
	// ErrRelayKeyRequired: on Postgres a push relay credential is only
	// stored sealed, and no encryption key is configured.
	ErrRelayKeyRequired = errors.New("users: storing a push relay credential needs userManagement.encryptionKey (CORESCOPE_ACCOUNTS_KEY)")
	// ErrRelayCredentialUnreadable: a stored push relay credential is
	// sealed and this store's key does not open it (another key, or none).
	// RelayStateSealed still reads the rest of the row.
	ErrRelayCredentialUnreadable = errors.New("users: push relay credential cannot be read with the current encryption key")
)

// relayPlainPrefix marks a credential stored unsealed (SQLite without a
// key).
const relayPlainPrefix = "plain:"

// SetSecretBox sets the box that seals relay credentials (nil: none).
// Call it once, right after opening the store.
func (s *Store) SetSecretBox(box *SecretBox) { s.box = box }

// sealRelaySecret is the stored form of a credential: "" for none, else
// sealed, or "plain:" + v on SQLite without a box.
func (s *Store) sealRelaySecret(v string) (string, error) {
	switch {
	case v == "":
		return "", nil
	case s.box != nil:
		return s.box.Seal(v)
	case s.pg:
		return "", ErrRelayKeyRequired
	}
	return relayPlainPrefix + v, nil
}

// openRelaySecret reverses sealRelaySecret. A plain value is refused on
// Postgres, which never stores one.
func (s *Store) openRelaySecret(stored string) (string, error) {
	switch {
	case stored == "":
		return "", nil
	case strings.HasPrefix(stored, relayPlainPrefix) && s.pg:
		return "", errors.New("users: push relay credential stored unsealed on PostgreSQL; run with userManagement.encryptionKey set so it is resealed")
	case strings.HasPrefix(stored, relayPlainPrefix):
		return strings.TrimPrefix(stored, relayPlainPrefix), nil
	case s.box == nil:
		return "", fmt.Errorf("%w: it is sealed and no encryption key is configured", ErrRelayCredentialUnreadable)
	}
	v, err := s.box.Open(stored)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRelayCredentialUnreadable, err)
	}
	return v, nil
}

// RelayState returns the shared relay state (the zero RelayState without a
// row). With a stored credential this store's key does not open it returns
// ErrRelayCredentialUnreadable; RelayStateSealed reads that row.
func (s *Store) RelayState() (RelayState, error) { return s.relayState(true) }

// RelayStateSealed is RelayState without the credential: the stored one is
// not opened, and Enrollment.SenderCredential is always "". For showing and
// clearing an enrollment after ErrRelayCredentialUnreadable; nothing can be
// sent with it.
func (s *Store) RelayStateSealed() (RelayState, error) { return s.relayState(false) }

func (s *Store) relayState(open bool) (RelayState, error) {
	var e RelayEnrollment
	var credential, platforms string
	var st RelayState
	var updated int64
	err := s.db.QueryRow(`SELECT public_origin, relay_origin, analyzer_id, sender_credential, platforms, phase, revision, updated_at
		FROM push_relay_state WHERE id = 1`).
		Scan(&e.PublicOrigin, &e.RelayOrigin, &e.AnalyzerID, &credential, &platforms, &st.Phase, &st.Revision, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return RelayState{}, nil
	}
	if err != nil {
		return RelayState{}, err
	}
	st.UpdatedAt = fromUnix(updated)
	if open {
		if e.SenderCredential, err = s.openRelaySecret(credential); err != nil {
			return RelayState{}, err
		}
	}
	if platforms != "" {
		e.Platforms = strings.Split(platforms, ",")
	}
	// The stored credential counts even unopened: a row holding only that
	// is still an enrollment to clear.
	if enrolled(e) || credential != "" {
		st.Enrollment = &e
	}
	return st, nil
}

// enrolled reports whether e holds an enrollment: the stored row keeps an
// unenrolled state as all-empty columns.
func enrolled(e RelayEnrollment) bool {
	return e.PublicOrigin != "" || e.RelayOrigin != "" || e.AnalyzerID != "" || e.SenderCredential != "" || len(e.Platforms) > 0
}

// SetRelayState stores next if the stored revision is still expect (see the
// invariants above) and returns what was stored.
func (s *Store) SetRelayState(expect int64, next RelayState, now time.Time) (RelayState, error) {
	var e RelayEnrollment // all empty: not enrolled
	if next.Enrollment != nil {
		e = *next.Enrollment
		e.Platforms = append([]string(nil), e.Platforms...)
		if len(e.Platforms) == 0 {
			e.Platforms = nil
		}
	}
	credential, err := s.sealRelaySecret(e.SenderCredential)
	if err != nil {
		return RelayState{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return RelayState{}, err
	}
	defer tx.Rollback()
	// Only what the compare and the prune need: the stored credential is
	// not opened.
	var curRevision int64
	var oldAnalyzer string
	err = tx.QueryRow(`SELECT revision, analyzer_id FROM push_relay_state WHERE id = 1`+s.forUpdate()).
		Scan(&curRevision, &oldAnalyzer)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RelayState{}, err
	}
	if curRevision != expect {
		return RelayState{}, ErrRelayStateChanged
	}
	args := []any{e.PublicOrigin, e.RelayOrigin, e.AnalyzerID, credential, strings.Join(e.Platforms, ","),
		next.Phase, expect + 1, unix(now)}
	if expect == 0 {
		_, err = tx.Exec(`INSERT INTO push_relay_state
			(id, public_origin, relay_origin, analyzer_id, sender_credential, platforms, phase, revision, updated_at)
			VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
		if isUniqueViolation(err) {
			// Another replica inserted the first row meanwhile.
			return RelayState{}, ErrRelayStateChanged
		}
	} else {
		var res sql.Result
		res, err = tx.Exec(`UPDATE push_relay_state SET public_origin = ?, relay_origin = ?, analyzer_id = ?,
			sender_credential = ?, platforms = ?, phase = ?, revision = ?, updated_at = ?
			WHERE id = 1 AND revision = ?`, append(args, expect)...)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return RelayState{}, ErrRelayStateChanged
			}
		}
	}
	if err != nil {
		return RelayState{}, err
	}
	if oldAnalyzer != e.AnalyzerID {
		if _, err := prunePushStateTx(tx, e.AnalyzerID); err != nil {
			return RelayState{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return RelayState{}, err
	}
	stored := RelayState{Phase: next.Phase, Revision: expect + 1, UpdatedAt: fromUnix(unix(now))}
	if enrolled(e) {
		stored.Enrollment = &e
	}
	return stored, nil
}

// pushRelayAccepts reports, inside tx, whether push events staged under
// revision may be queued: the stored revision is still revision and the
// phase is RelayActive. The row stays locked (shared) until tx ends.
func (s *Store) pushRelayAccepts(tx *sql.Tx, revision int64) (bool, error) {
	var cur, phase int64
	err := tx.QueryRow(`SELECT revision, phase FROM push_relay_state WHERE id = 1`+s.forShare()).Scan(&cur, &phase)
	if errors.Is(err, sql.ErrNoRows) {
		cur, phase = 0, int64(RelayActive) // the zero RelayState
	} else if err != nil {
		return false, err
	}
	return cur == revision && RelayPhase(phase) == RelayActive, nil
}

const relayPendingColumns = `relay_origin, public_origin, sender_credential, proof_seed, proof_until, created_at`

func (s *Store) scanRelayPending(row rowScanner) (RelayPending, error) {
	var p RelayPending
	var credential, seed string
	var until, created int64
	if err := row.Scan(&p.RelayOrigin, &p.PublicOrigin, &credential, &seed, &until, &created); err != nil {
		return RelayPending{}, err
	}
	var err error
	if p.SenderCredential, err = s.openRelaySecret(credential); err != nil {
		return RelayPending{}, err
	}
	b64, err := s.openRelaySecret(seed)
	if err != nil {
		return RelayPending{}, err
	}
	if b64 != "" {
		if p.ProofSeed, err = base64.StdEncoding.DecodeString(b64); err != nil {
			return RelayPending{}, fmt.Errorf("users: push relay proof seed: %w", err)
		}
	}
	if until != 0 {
		p.ProofUntil = fromUnix(until)
	}
	p.CreatedAt = fromUnix(created)
	return p, nil
}

// RelayPendingFor returns the pending enrollment with relayOrigin.
func (s *Store) RelayPendingFor(relayOrigin string) (RelayPending, bool, error) {
	p, err := s.scanRelayPending(s.db.QueryRow(`SELECT `+relayPendingColumns+`
		FROM push_relay_pending WHERE relay_origin = ?`, relayOrigin))
	if errors.Is(err, sql.ErrNoRows) {
		return RelayPending{}, false, nil
	}
	if err != nil {
		return RelayPending{}, false, err
	}
	return p, true, nil
}

// PutRelayPending inserts or replaces the pending enrollment with
// p.RelayOrigin.
func (s *Store) PutRelayPending(p RelayPending) error {
	credential, err := s.sealRelaySecret(p.SenderCredential)
	if err != nil {
		return err
	}
	var seed string
	if len(p.ProofSeed) > 0 {
		if seed, err = s.sealRelaySecret(base64.StdEncoding.EncodeToString(p.ProofSeed)); err != nil {
			return err
		}
	}
	var until int64
	if !p.ProofUntil.IsZero() {
		until = unix(p.ProofUntil)
	}
	_, err = s.db.Exec(`INSERT INTO push_relay_pending (`+relayPendingColumns+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (relay_origin) DO UPDATE SET public_origin = excluded.public_origin,
			sender_credential = excluded.sender_credential, proof_seed = excluded.proof_seed,
			proof_until = excluded.proof_until, created_at = excluded.created_at`,
		p.RelayOrigin, p.PublicOrigin, credential, seed, until, unix(p.CreatedAt))
	return err
}

// DeleteRelayPending removes the pending enrollment with relayOrigin (none
// is not an error).
func (s *Store) DeleteRelayPending(relayOrigin string) error {
	_, err := s.db.Exec(`DELETE FROM push_relay_pending WHERE relay_origin = ?`, relayOrigin)
	return err
}

// RelayProofSigner returns the pending enrollment whose proof window is
// open at now (ProofUntil after now), if any. At most one is open: the
// Enable request holds the cluster lock "push-relay-enroll". Should there
// be several, the one open longest wins.
func (s *Store) RelayProofSigner(now time.Time) (RelayPending, bool, error) {
	p, err := s.scanRelayPending(s.db.QueryRow(`SELECT `+relayPendingColumns+`
		FROM push_relay_pending WHERE proof_until > ? ORDER BY proof_until DESC, relay_origin LIMIT 1`, unix(now)))
	if errors.Is(err, sql.ErrNoRows) {
		return RelayPending{}, false, nil
	}
	if err != nil {
		return RelayPending{}, false, err
	}
	return p, true, nil
}

// StartPushoverSubscription records a "Connect Pushover" token (its SHA-256,
// hex) for userID until expires, deleting the user's earlier tokens and
// every expired one: one round trip per user at a time.
func (s *Store) StartPushoverSubscription(userID int64, tokenHash string, expires, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Two concurrent starts for one user would otherwise both insert.
	if err := s.lockUser(tx, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM notification_pushover_subscriptions WHERE user_id = ? OR expires_at <= ?`,
		userID, unix(now)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO notification_pushover_subscriptions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash, userID, unix(expires)); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishPushoverSubscription consumes tokenHash and reports whether userID
// started it and it is still valid at now. The token is gone afterwards
// either way, so a second use on any replica fails.
func (s *Store) FinishPushoverSubscription(tokenHash string, userID int64, now time.Time) (bool, error) {
	var owner, expires int64
	err := s.db.QueryRow(`DELETE FROM notification_pushover_subscriptions WHERE token_hash = ? RETURNING user_id, expires_at`,
		tokenHash).Scan(&owner, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return owner == userID && expires > unix(now), nil
}

// ResealRelaySecrets seals every "plain:" credential and proof seed in
// push_relay_state and push_relay_pending with the store's box, in one
// transaction, and returns how many it sealed. Without a box it does
// nothing. Run it at startup once a key is configured: values written
// before then (SQLite without a key) stay readable either way.
func (s *Store) ResealRelaySecrets() (int, error) {
	if s.box == nil {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	type plainValue struct {
		update, key, value string
	}
	var plain []plainValue
	collect := func(query, update string) error {
		rows, err := tx.Query(query + s.forUpdate())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				return err
			}
			if strings.HasPrefix(value, relayPlainPrefix) {
				plain = append(plain, plainValue{update, key, strings.TrimPrefix(value, relayPlainPrefix)})
			}
		}
		return rows.Err()
	}
	for _, c := range []struct{ query, update string }{
		// At most one row (id 1): relay_origin, even empty, picks it.
		{`SELECT relay_origin, sender_credential FROM push_relay_state`,
			`UPDATE push_relay_state SET sender_credential = ? WHERE relay_origin = ?`},
		{`SELECT relay_origin, sender_credential FROM push_relay_pending`,
			`UPDATE push_relay_pending SET sender_credential = ? WHERE relay_origin = ?`},
		{`SELECT relay_origin, proof_seed FROM push_relay_pending`,
			`UPDATE push_relay_pending SET proof_seed = ? WHERE relay_origin = ?`},
	} {
		if err := collect(c.query, c.update); err != nil {
			return 0, err
		}
	}
	for _, p := range plain {
		sealed, err := s.box.Seal(p.value)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(p.update, sealed, p.key); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(plain), nil
}
