//go:build unix

package users

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A new users.db and its -wal/-shm are owner-only after Open under umask
// 022.
func TestOpenCreatesOwnerOnlyFiles(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	path := filepath.Join(t.TempDir(), "new.db")
	requireModesAfterOpen(t, path, 0o600)
}

// Open takes access for "other" away from an existing users.db and its
// -wal/-shm, and keeps the owner and group bits: the group is how an
// ingestor running as another user reads the file (0660 with a share group
// in Docker). It never adds a bit.
func TestOpenKeepsGroupAccessAndDropsOther(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
	for _, tc := range []struct{ before, want os.FileMode }{
		{0o660, 0o660},
		{0o666, 0o660},
		{0o644, 0o640},
		{0o600, 0o600},
	} {
		path := filepath.Join(t.TempDir(), "users.db")
		for _, f := range []string{path, path + "-wal", path + "-shm"} {
			if err := os.WriteFile(f, nil, tc.before); err != nil {
				t.Fatal(err)
			}
		}
		t.Run(tc.before.String(), func(t *testing.T) { requireModesAfterOpen(t, path, tc.want) })
	}
}

// requireModesAfterOpen opens the store at path, writes a row (so -wal and
// -shm exist) and requires want as the mode of all three files.
func requireModesAfterOpen(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`INSERT INTO rate_limits (key, window_start, hits) VALUES ('k', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v; want %v", filepath.Base(f), fi.Mode().Perm(), want)
		}
	}
}
