//go:build windows

package dbx

import (
	"net"
	"testing"
	"time"
)

// A real refused dial on Windows (WSAECONNREFUSED) is transient, so
// PingWithRetry waits for a database that is still starting.
func TestIsTransientConnErrorWindowsRefusedDial(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err == nil {
		c.Close()
		t.Skip("closed port accepted a connection")
	}
	if !IsTransientConnError(err) {
		t.Fatalf("refused dial not transient: %v", err)
	}
}
