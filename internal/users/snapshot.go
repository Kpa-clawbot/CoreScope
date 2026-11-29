package users

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// ErrSnapshotUnsupported: Snapshot was called on a Postgres store.
var ErrSnapshotUnsupported = errors.New("users: snapshot is not supported on PostgreSQL; use pg_dump")

// Snapshot writes a consistent copy of users.db to path with VACUUM INTO
// (the technique of GET /api/backup) and makes it readable by the owner
// only: it holds password hashes and addresses. path must not exist; an
// empty file there is refused too, although VACUUM INTO would accept it.
// On failure no file is left at path. SQLite only: on Postgres it returns
// ErrSnapshotUnsupported and touches nothing (back up with pg_dump).
//
// The copy leaves out the push relay secrets (scrubRelaySecrets): a
// backup is handed out and kept elsewhere, unlike the key that would seal
// them. After restoring one, re-enroll with the push relay.
func (s *Store) Snapshot(path string) error {
	if s.pg {
		return ErrSnapshotUnsupported
	}
	if strings.ContainsAny(path, "?#") {
		return fmt.Errorf("users: snapshot target %q must not contain '?' or '#'", path)
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("users: snapshot target %s already exists", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("users: snapshot target %s: %w", path, err)
	}
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		os.Remove(path)
		return fmt.Errorf("users: snapshot: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		os.Remove(path)
		return fmt.Errorf("users: snapshot mode: %w", err)
	}
	if err := scrubRelaySecrets(path); err != nil {
		os.Remove(path)
		os.Remove(path + "-journal")
		return fmt.Errorf("users: snapshot: %w", err)
	}
	return nil
}

// scrubRelaySecrets blanks the push relay credentials and the proof seed
// (closing its proof window, which needs the seed) in the snapshot at path, with secure_delete on and a VACUUM after, so
// the old values are not left in free pages either.
func scrubRelaySecrets(path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`PRAGMA secure_delete = ON`,
		`UPDATE push_relay_state SET sender_credential = ''`,
		`UPDATE push_relay_pending SET sender_credential = '', proof_seed = '', proof_until = 0`,
		`VACUUM`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return db.Close()
}
