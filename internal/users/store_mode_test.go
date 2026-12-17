package users

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// users.db and its -wal/-shm are owner-only after Open under umask 022,
// for a new file and for one that already existed world-readable.
func TestOpenRestrictsFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes")
	}
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	dir := t.TempDir()
	existing := filepath.Join(dir, "old.db")
	if err := os.WriteFile(existing, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "new.db"), existing} {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`INSERT INTO rate_limits (key, window_start, hits) VALUES ('k', 1, 1)`); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{path, path + "-wal", path + "-shm"} {
			fi, err := os.Stat(f)
			if os.IsNotExist(err) && f != path {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v; want 0600", filepath.Base(f), fi.Mode().Perm())
			}
		}
		st.Close()
	}
}
