package users

import (
	"database/sql"
	"errors"
	"fmt"
)

// migrations[i] upgrades the SQLite schema from version i to i+1.
// Forward-only: never edit a shipped entry, append a new one.
//
// Every new migration goes to BOTH backends: append the SQLite statements
// here and the Postgres equivalent to pgMigrations (postgres_schema.go),
// whose types follow AGENTS.md (TEXT COLLATE "C", BIGINT). The versions
// stay equal: TestPostgresMigrationsMatchSQLite fails otherwise.
var migrations = [][]string{
	{ // v1: sub-project A
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user','admin')),
			status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','disabled')),
			created_at INTEGER NOT NULL,
			activated_at INTEGER,
			activated_by INTEGER,
			last_login_at INTEGER,
			email_bouncing INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE sessions (
			id INTEGER PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			csrf_token TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL,
			user_agent TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX sessions_user ON sessions(user_id)`,
		`CREATE TABLE tokens (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			purpose TEXT NOT NULL CHECK (purpose IN ('activate','reset','email_change')),
			new_email TEXT,
			expires_at INTEGER NOT NULL,
			used_at INTEGER
		)`,
		`CREATE INDEX tokens_user ON tokens(user_id, purpose)`,
		`CREATE TABLE audit_log (
			id INTEGER PRIMARY KEY,
			at INTEGER NOT NULL,
			actor_user_id INTEGER,
			action TEXT NOT NULL,
			target_user_id INTEGER,
			detail TEXT NOT NULL DEFAULT '{}'
		)`,
		`CREATE INDEX audit_target ON audit_log(target_user_id)`,
		`CREATE INDEX audit_actor ON audit_log(actor_user_id)`,
		`CREATE TABLE mail_log (
			id INTEGER PRIMARY KEY,
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			to_email TEXT NOT NULL,
			purpose TEXT NOT NULL,
			provider_message_id TEXT,
			sent_at INTEGER NOT NULL,
			last_event TEXT NOT NULL DEFAULT 'sent',
			last_event_at INTEGER NOT NULL,
			last_reason TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX mail_user ON mail_log(user_id)`,
		`CREATE UNIQUE INDEX mail_msgid ON mail_log(provider_message_id) WHERE provider_message_id IS NOT NULL`,
		`CREATE TABLE mail_events (
			mail_id INTEGER NOT NULL REFERENCES mail_log(id) ON DELETE CASCADE,
			event TEXT NOT NULL,
			at INTEGER NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			UNIQUE (mail_id, event, at)
		)`,
	},
	{ // v2: sub-project B, settings sync (one document per user)
		`CREATE TABLE user_settings (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			doc TEXT NOT NULL,
			revision INTEGER NOT NULL,
			generation TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
	},
	{ // v3: sub-project C, global audit list ordered and filtered by time
		`CREATE INDEX audit_at ON audit_log(at)`,
	},
	{ // v4: sub-project D, proposals (one generic table; this version ships the kind 'hashtag_channel')
		`CREATE TABLE proposals (
			id INTEGER PRIMARY KEY,
			kind TEXT NOT NULL,
			subject TEXT NOT NULL,
			status TEXT NOT NULL CHECK (status IN ('pending','approved','rejected','revoked')),
			proposer_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			reviewer_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			note TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			decided_at INTEGER
		)`,
		`CREATE UNIQUE INDEX proposals_kind_subject ON proposals(kind, subject)`,
		`CREATE INDEX proposals_status ON proposals(status)`,
	},
	{ // v5: sub-project E, node notifications
		`CREATE TABLE notification_prefs (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			enabled INTEGER NOT NULL DEFAULT 1,
			events TEXT NOT NULL DEFAULT '',
			unsub_token TEXT NOT NULL UNIQUE,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE notification_watches (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			pubkey TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, pubkey)
		)`,
		`CREATE TABLE notification_state (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			event TEXT NOT NULL,
			subject TEXT NOT NULL,
			state TEXT NOT NULL,
			changed_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, event, subject)
		)`,
	},
	{ // v6: sub-project F, companion linking (device sessions, linked companions)
		`ALTER TABLE sessions ADD COLUMN kind TEXT NOT NULL DEFAULT 'web'
			CHECK (kind IN ('web','device'))`,
		`ALTER TABLE sessions ADD COLUMN label TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sessions ADD COLUMN scopes TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE companion_links (
			pubkey TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL DEFAULT '',
			linked_at INTEGER NOT NULL
		)`,
		`CREATE INDEX companion_links_user ON companion_links(user_id)`,
		`CREATE TABLE link_challenges (
			challenge_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			pubkey TEXT NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
	},
	// v7: personal MQTT logins for observers, and the observer pubkeys bound
	// to their owners (first claim wins; NULL user_id = orphaned).
	{
		`CREATE TABLE mqtt_logins (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			password_enc TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			revoked_at INTEGER,
			last_auth_at INTEGER
		)`,
		`CREATE TABLE observer_bindings (
			pubkey TEXT PRIMARY KEY,
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			bound_at INTEGER NOT NULL,
			bound_by TEXT NOT NULL CHECK (bound_by IN ('auto','admin'))
		)`,
		`CREATE INDEX observer_bindings_user ON observer_bindings(user_id)`,
	},
	// v8: confirmed_at is set once the owner's own personal login has
	// published under the bound pubkey; 'auto' bindings are born from that
	// login, so they count as confirmed at bound_at.
	{
		`ALTER TABLE observer_bindings ADD COLUMN confirmed_at INTEGER`,
		`UPDATE observer_bindings SET confirmed_at = bound_at WHERE bound_by = 'auto'`,
	},
	// v9: repeater claims and community-maintained repeater details.
	{
		`CREATE TABLE repeater_claims (
			pubkey TEXT NOT NULL,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			claimed_at INTEGER NOT NULL,
			PRIMARY KEY (pubkey, user_id)
		)`,
		`CREATE INDEX repeater_claims_user ON repeater_claims(user_id)`,
		`CREATE TABLE repeater_info (
			pubkey TEXT PRIMARY KEY,
			height_m REAL,
			gain_dbi REAL NOT NULL DEFAULT 0,
			status TEXT CHECK (status IN ('active','maintenance','decommissioned')),
			power TEXT CHECK (power IN ('mains','battery','solar')),
			notes TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL,
			updated_by INTEGER REFERENCES users(id) ON DELETE SET NULL
		)`,
	},
	// v10: a repeater_info revision for conditional edits. It counts saves
	// from 1; a repeater without a row is at revision 0, so the rows that
	// exist start at 1.
	{
		`ALTER TABLE repeater_info ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`,
		`UPDATE repeater_info SET revision = 1`,
	},
	// v11: push relay bindings, pending link intents, and durable outbox.
	{
		`CREATE TABLE notification_push_bindings (
			analyzer_id TEXT NOT NULL,
			installation_id TEXT NOT NULL,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			binding_id TEXT NOT NULL,
			proof_hash TEXT NOT NULL,
			subscription_id TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			PRIMARY KEY (analyzer_id, installation_id),
			UNIQUE (analyzer_id, subscription_id)
		)`,
		`CREATE INDEX notification_push_bindings_user ON notification_push_bindings(user_id, analyzer_id)`,
		`CREATE INDEX notification_push_bindings_expiry ON notification_push_bindings(expires_at)`,
		`CREATE TABLE notification_push_intents (
			analyzer_id TEXT NOT NULL,
			installation_id TEXT NOT NULL,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			binding_id TEXT NOT NULL,
			proof_hash TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			PRIMARY KEY (analyzer_id, installation_id, user_id)
		)`,
		`CREATE INDEX notification_push_intents_user ON notification_push_intents(user_id, analyzer_id)`,
		`CREATE INDEX notification_push_intents_expiry ON notification_push_intents(expires_at)`,
		`CREATE TABLE notification_push_jobs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			analyzer_id TEXT NOT NULL,
			operation TEXT NOT NULL CHECK (operation IN ('deliver','revoke')),
			subscription_id TEXT NOT NULL,
			user_id INTEGER NOT NULL DEFAULT 0,
			event_id TEXT NOT NULL DEFAULT '',
			event TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT '',
			node_pubkey TEXT NOT NULL DEFAULT '',
			occurred_at INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL,
			next_at INTEGER NOT NULL DEFAULT 0,
			attempts INTEGER NOT NULL DEFAULT 0,
			node_name TEXT NOT NULL DEFAULT '',
			UNIQUE (analyzer_id, subscription_id, event_id)
		)`,
		`CREATE INDEX notification_push_jobs_due ON notification_push_jobs(analyzer_id, next_at, id)`,
		`CREATE INDEX notification_push_jobs_expiry ON notification_push_jobs(expires_at)`,
		`CREATE INDEX notification_push_jobs_watch ON notification_push_jobs(user_id, node_pubkey, event)`,
		`CREATE TRIGGER notification_push_bindings_revoke AFTER DELETE ON notification_push_bindings BEGIN
			DELETE FROM notification_push_jobs
				WHERE analyzer_id = OLD.analyzer_id AND subscription_id = OLD.subscription_id AND operation = 'deliver';
			INSERT OR IGNORE INTO notification_push_jobs (analyzer_id, operation, subscription_id, expires_at)
				VALUES (OLD.analyzer_id, 'revoke', OLD.subscription_id, OLD.expires_at);
		END`,
		`CREATE TRIGGER notification_push_watch_removed AFTER DELETE ON notification_watches BEGIN
			DELETE FROM notification_push_jobs WHERE user_id = OLD.user_id AND node_pubkey = OLD.pubkey;
		END`,
		`CREATE TRIGGER notification_push_events_changed AFTER UPDATE OF events ON notification_prefs BEGIN
			DELETE FROM notification_push_jobs WHERE user_id = OLD.user_id
				AND instr(',' || NEW.events || ',', ',' || event || ',') = 0;
		END`,
	},
	// v12: Pushover, a per-user destination: the user's key, a queue of
	// rendered messages, and a log of sends for the monthly cap and the
	// per-user daily limit. A deleted user's sends still count toward the cap.
	{
		`CREATE TABLE notification_pushover (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			user_key TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			validated_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE notification_pushover_jobs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			message TEXT NOT NULL,
			url TEXT NOT NULL DEFAULT '',
			url_title TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			next_at INTEGER NOT NULL DEFAULT 0,
			attempts INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX notification_pushover_jobs_due ON notification_pushover_jobs(next_at, id)`,
		`CREATE INDEX notification_pushover_jobs_user ON notification_pushover_jobs(user_id)`,
		`CREATE TABLE notification_pushover_sent (
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			sent_at INTEGER NOT NULL
		)`,
		`CREATE INDEX notification_pushover_sent_at ON notification_pushover_sent(sent_at)`,
		`CREATE INDEX notification_pushover_sent_user ON notification_pushover_sent(user_id, sent_at)`,
		`CREATE TRIGGER notification_pushover_changed AFTER UPDATE OF enabled, user_key ON notification_pushover
			WHEN NEW.enabled = 0 OR NEW.user_key != OLD.user_key BEGIN
			DELETE FROM notification_pushover_jobs WHERE user_id = OLD.user_id;
		END`,
		`CREATE TRIGGER notification_pushover_removed AFTER DELETE ON notification_pushover BEGIN
			DELETE FROM notification_pushover_jobs WHERE user_id = OLD.user_id;
		END`,
	},
	// v13: requests to join a claimed repeater's claimers, for the
	// claimers and admin approval policies (#2537). A row is pending while
	// declined_at is NULL; a declined row stays for the re-request cooldown.
	{
		`CREATE TABLE repeater_claim_requests (
			pubkey TEXT NOT NULL,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			requested_at INTEGER NOT NULL,
			declined_at INTEGER,
			declined_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			PRIMARY KEY (pubkey, user_id)
		)`,
		`CREATE INDEX repeater_claim_requests_user ON repeater_claim_requests(user_id)`,
	},
	// v14: the repeater.claim_request mail is chosen by default, so existing
	// preferences get it too (#2537), except where notifications are on with
	// every event turned off: that user chose no mails. Users can turn it off
	// like any event. claim_request_mails remembers when a requester's request
	// for a repeater was last mailed, so withdrawing and asking again does not
	// mail the reviewers again within a day.
	{
		`UPDATE notification_prefs SET events = CASE WHEN events = '' THEN 'repeater.claim_request'
			ELSE events || ',repeater.claim_request' END
			WHERE instr(',' || events || ',', ',repeater.claim_request,') = 0
			AND NOT (enabled = 1 AND events = '')`,
		`CREATE TABLE claim_request_mails (
			pubkey TEXT NOT NULL,
			requester_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			mailed_at INTEGER NOT NULL,
			PRIMARY KEY (pubkey, requester_user_id)
		)`,
	},
	// v15: a log of finished push deliveries (one per device), kept about 32
	// days, so admins see how many the relay took and how many were dropped.
	// It holds no user, device or node. The index leads with the time for the
	// prune and covers the admin summary, which reads one analyzer's rows in
	// a time window.
	{
		`CREATE TABLE notification_push_sent (
			analyzer_id TEXT NOT NULL,
			sent_at INTEGER NOT NULL,
			delivered INTEGER NOT NULL
		)`,
		`CREATE INDEX notification_push_sent_at ON notification_push_sent(sent_at, analyzer_id, delivered)`,
	},
	// v16: rate-limit counters shared by server replicas (RateLimitHit), one
	// row per key and fixed window (window_start in Unix seconds).
	{
		`CREATE TABLE rate_limits (
			key TEXT NOT NULL,
			window_start INTEGER NOT NULL,
			hits INTEGER NOT NULL,
			PRIMARY KEY (key, window_start)
		)`,
	},
	// v17: push relay state shared by every server replica (relay_state.go),
	// replacing the <users.db>.push-relay*.json files, and the one-time
	// tokens of "Connect Pushover" round trips. Credentials and the proof
	// seed hold sealed text (SecretBox) or, on SQLite without a key,
	// "plain:" + the value.
	{
		`CREATE TABLE push_relay_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			public_origin TEXT NOT NULL DEFAULT '',
			relay_origin TEXT NOT NULL DEFAULT '',
			analyzer_id TEXT NOT NULL DEFAULT '',
			sender_credential TEXT NOT NULL DEFAULT '',
			platforms TEXT NOT NULL DEFAULT '',
			phase INTEGER NOT NULL DEFAULT 0 CHECK (phase BETWEEN 0 AND 3),
			revision INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE push_relay_pending (
			relay_origin TEXT PRIMARY KEY,
			public_origin TEXT NOT NULL,
			sender_credential TEXT NOT NULL,
			proof_seed TEXT NOT NULL DEFAULT '',
			proof_until INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE notification_pushover_subscriptions (
			token_hash TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX notification_pushover_subscriptions_user ON notification_pushover_subscriptions(user_id)`,
	},
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("users: schema_version: %w", err)
	}
	v, err := s.SchemaVersion()
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.db.Exec(`INSERT INTO schema_version (version) VALUES (0)`); err != nil {
			return fmt.Errorf("users: init schema_version: %w", err)
		}
		v = 0
	} else if err != nil {
		return fmt.Errorf("users: read schema_version: %w", err)
	}
	if v > len(migrations) {
		return fmt.Errorf("users: database schema version %d is newer than this binary supports (%d)", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		for _, stmt := range migrations[i] {
			if _, err := tx.Exec(stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("users: migration %d: %w", i+1, err)
			}
		}
		if _, err := tx.Exec(`UPDATE schema_version SET version = ?`, i+1); err != nil {
			tx.Rollback()
			return fmt.Errorf("users: migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("users: migration %d: %w", i+1, err)
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version (sql.ErrNoRows on a
// database that has never been migrated).
func (s *Store) SchemaVersion() (int, error) {
	var v int
	err := s.db.QueryRow(`SELECT version FROM schema_version`).Scan(&v)
	return v, err
}
