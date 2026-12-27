//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The no-follow refusal rests on O_NOFOLLOW, which Windows does not have
// (oNoFollow is 0 there), so it runs on Unix only.

func TestDanglingSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	elsewhere := filepath.Join(dir, "elsewhere.db")

	for _, link := range []string{dst + ".partial", dst + ".partial-wal", dst} {
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatal(err)
		}
		code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
		wantFail(t, code, out)
		if _, err := os.Lstat(elsewhere); !os.IsNotExist(err) {
			t.Fatalf("copy wrote through the dangling symlink %s", link)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
}
