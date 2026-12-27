//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The refusals below rest on O_NOFOLLOW, O_NONBLOCK and mkfifo, which Windows
// does not have (oNoFollow and oNonBlock are 0 there), so they run on Unix
// only. The portable checks are in safe_open_test.go and db_postgres_test.go.

// A symlink is followed (a mounted Kubernetes ConfigMap is one), but what it
// leads to must still be a regular file within the size bound.
func TestReadRegularFileFollowsSymlinkToRegularFileOnly(t *testing.T) {
	dir := t.TempDir()
	normal := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(normal, []byte(`{"a":"b"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	symlink := func(target, name string) string {
		t.Helper()
		link := filepath.Join(dir, name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return link
	}

	// As a ConfigMap mount: keys.json -> ..data/keys.json, ..data -> a directory.
	if err := os.Mkdir(filepath.Join(dir, "rev1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rev1", "mounted.json"), []byte(`{"c":"d"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	symlink("rev1", "..data")
	for link, want := range map[string]string{
		symlink(normal, "link.json"):                                     `{"a":"b"}`,
		symlink(filepath.Join("..data", "mounted.json"), "mounted.json"): `{"c":"d"}`,
	} {
		got, err := readRegularFile(link, 1024)
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v; want %q", filepath.Base(link), got, err, want)
		}
	}

	if _, err := readRegularFile(symlink(normal, "big.json"), 4); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("symlink to an oversized file: err = %v; want the size refusal", err)
	}
	if _, err := readRegularFile(symlink(dir, "dir.json"), 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("symlink to a directory: err = %v; want a not-a-regular-file refusal", err)
	}
	if _, err := readRegularFile(symlink(filepath.Join(dir, "gone.json"), "dangling.json"), 1024); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink: err = %v; want one satisfying os.IsNotExist", err)
	}
}

// A symlink to a FIFO is refused like the FIFO itself, without waiting for a
// writer.
func TestReadRegularFileRefusesSymlinkToFIFO(t *testing.T) {
	requireFIFORefused(t, "fifo.json", func(p string) error {
		link := p + ".link"
		if err := os.Symlink(p, link); err != nil {
			t.Fatal(err)
		}
		_, err := readRegularFile(link, 1024)
		return err
	})
}

// requireFIFORefused runs read against a FIFO and requires a
// not-a-regular-file refusal without waiting for a writer.
func requireFIFORefused(t *testing.T, name string, read func(string) error) {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), name)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- read(fifo) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO: err = %v; want a not-a-regular-file refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocked on a FIFO")
	}
}

func TestReadRegularFileRefusesFIFO(t *testing.T) {
	requireFIFORefused(t, "fifo.json", func(p string) error {
		_, err := readRegularFile(p, 1024)
		return err
	})
}

// A FIFO or device at a guard path must be refused, and opening it must
// never block the ingestor's startup.
func TestSQLiteTransmissionCountRefusesNonRegular(t *testing.T) {
	requireFIFORefused(t, "meshcore.db", func(p string) error {
		_, err := sqliteTransmissionCount(p)
		return err
	})
}
