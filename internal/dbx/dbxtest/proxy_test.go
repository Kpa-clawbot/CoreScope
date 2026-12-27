package dbxtest

import (
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// echoServer answers every byte it reads with the same byte.
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

func proxyDial(t *testing.T, p *Proxy) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", p.Addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial the proxy: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// echoes sends one byte and reports whether it comes back within wait.
func echoes(t *testing.T, c net.Conn, b byte, wait time.Duration) bool {
	t.Helper()
	if _, err := c.Write([]byte{b}); err != nil {
		return false
	}
	return readsByte(t, c, b, wait)
}

func readsByte(t *testing.T, c net.Conn, want byte, wait time.Duration) bool {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(wait))
	var got [1]byte
	if _, err := io.ReadFull(c, got[:]); err != nil {
		if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Logf("read: %v", err)
		}
		return false
	}
	if got[0] != want {
		t.Fatalf("read %q, want %q", got[0], want)
	}
	return true
}

func TestProxyForwards(t *testing.T) {
	p := NewProxy(t, echoServer(t))
	c := proxyDial(t, p)
	if !echoes(t, c, 'a', 2*time.Second) {
		t.Fatal("no answer through the proxy")
	}
}

// Stalled, the proxy keeps connections open and accepts new ones, and no
// byte moves; Restore delivers what was held.
func TestProxyStallHoldsEveryByte(t *testing.T) {
	p := NewProxy(t, echoServer(t))
	old := proxyDial(t, p)
	if !echoes(t, old, 'a', 2*time.Second) {
		t.Fatal("no answer before the stall")
	}

	p.Stall()
	p.Stall() // twice is once
	if echoes(t, old, 'b', 200*time.Millisecond) {
		t.Fatal("an open connection was answered while stalled")
	}
	fresh := proxyDial(t, p) // accepted, like a server that never answers
	if echoes(t, fresh, 'c', 200*time.Millisecond) {
		t.Fatal("a new connection was answered while stalled")
	}

	p.Restore()
	if !readsByte(t, old, 'b', 2*time.Second) {
		t.Error("the byte held on the open connection did not arrive after Restore")
	}
	if !readsByte(t, fresh, 'c', 2*time.Second) {
		t.Error("the byte held on the new connection did not arrive after Restore")
	}
}

// Cut, the proxy refuses connects and drops open connections; Restore
// listens on the same address again.
func TestProxyCutRefusesAndDrops(t *testing.T) {
	p := NewProxy(t, echoServer(t))
	old := proxyDial(t, p)
	if !echoes(t, old, 'a', 2*time.Second) {
		t.Fatal("no answer before the cut")
	}

	p.Cut()
	old.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := old.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("an open connection survived the cut: read err = %v", err)
	}
	if c, err := net.DialTimeout("tcp", p.Addr, 2*time.Second); err == nil {
		c.Close()
		t.Fatal("connected to a cut proxy")
	}

	p.Restore()
	if !echoes(t, proxyDial(t, p), 'd', 2*time.Second) {
		t.Fatal("no answer after Restore")
	}
}

// A cut ends a stall too: nothing stays held, and Restore starts clean.
func TestProxyCutWhileStalled(t *testing.T) {
	p := NewProxy(t, echoServer(t))
	c := proxyDial(t, p)
	p.Stall()
	if echoes(t, c, 'a', 100*time.Millisecond) {
		t.Fatal("answered while stalled")
	}
	p.Cut()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the stalled connection survived the cut: read err = %v", err)
	}
	p.Restore()
	if !echoes(t, proxyDial(t, p), 'b', 2*time.Second) {
		t.Fatal("no answer after Restore")
	}
}
