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

func TestReadRegularFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	normal := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(normal, []byte(`{"a":"b"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(normal, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegularFile(link, 1024); err == nil {
		t.Fatal("symlink was followed")
	}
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
