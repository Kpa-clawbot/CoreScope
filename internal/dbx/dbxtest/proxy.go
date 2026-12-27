package dbxtest

import (
	"net"
	"sync"
	"testing"
	"time"
)

// Proxy is a TCP proxy in front of a server, for tests of what a client does
// when the server goes away. It simulates two outages:
//
//   - Cut: a stopped server. The port is closed, so connects are refused, and
//     open connections are dropped.
//   - Stall: a server that stopped answering, or a network that drops its
//     packets. Open connections stay open and new ones are accepted, but no
//     byte (and no close) passes in either direction.
//
// Restore ends both. It needs no Postgres: target is any TCP address.
type Proxy struct {
	// Addr is the host:port the proxy listens on. It stays the same across
	// Cut and Restore.
	Addr string

	t      testing.TB
	target string

	mu      sync.Mutex
	ln      net.Listener // nil while cut
	conns   map[net.Conn]struct{}
	flowing chan struct{} // closed while bytes may pass
}

// NewProxy starts a proxy to target on a free local port. It is cut in
// t.Cleanup.
func NewProxy(t testing.TB, target string) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("dbxtest: proxy: %v", err)
	}
	p := &Proxy{
		Addr:    ln.Addr().String(),
		t:       t,
		target:  target,
		conns:   map[net.Conn]struct{}{},
		flowing: make(chan struct{}),
	}
	close(p.flowing)
	p.serve(ln)
	t.Cleanup(p.Cut)
	return p
}

// Cut closes the listener and every open connection. It also ends a stall:
// what was held is dropped with its connection.
func (p *Proxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
	for c := range p.conns {
		c.Close()
		delete(p.conns, c)
	}
	p.resumeLocked()
}

// Stall stops every byte: open connections stay open and new ones are
// accepted, and nothing is forwarded until Restore.
func (p *Proxy) Stall() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.flowing:
		p.flowing = make(chan struct{})
	default: // already stalled
	}
}

// Restore ends a stall (what was held is delivered) and, after a cut,
// listens on Addr again.
func (p *Proxy) Restore() {
	p.t.Helper()
	p.mu.Lock()
	p.resumeLocked()
	cut := p.ln == nil
	p.mu.Unlock()
	if !cut {
		return
	}
	ln, err := net.Listen("tcp", p.Addr)
	if err != nil {
		p.t.Errorf("dbxtest: proxy: listening on %s again: %v", p.Addr, err)
		return
	}
	p.serve(ln)
}

// resumeLocked lets bytes pass again. p.mu held.
func (p *Proxy) resumeLocked() {
	select {
	case <-p.flowing:
	default:
		close(p.flowing)
	}
}

// waitFlowing returns once the proxy is not stalled.
func (p *Proxy) waitFlowing() {
	p.mu.Lock()
	ch := p.flowing
	p.mu.Unlock()
	<-ch
}

func (p *Proxy) serve(ln net.Listener) {
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.forward(ln, c)
		}
	}()
}

// track records c so that Cut closes it. It reports false, having closed c,
// when the listener c belongs to was cut meanwhile.
func (p *Proxy) track(ln net.Listener, c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != ln {
		c.Close()
		return false
	}
	p.conns[c] = struct{}{}
	return true
}

func (p *Proxy) forward(ln net.Listener, client net.Conn) {
	if !p.track(ln, client) {
		return
	}
	p.waitFlowing() // a stalled proxy accepts the connection and goes no further
	upstream, err := net.DialTimeout("tcp", p.target, 5*time.Second)
	if err != nil {
		p.drop(client)
		return
	}
	if !p.track(ln, upstream) {
		p.drop(client)
		return
	}
	go p.pipe(upstream, client)
	p.pipe(client, upstream)
}

// pipe copies src to dst until either fails, then closes both. While the
// proxy is stalled it holds what it has read, and the end of the stream.
func (p *Proxy) pipe(dst, src net.Conn) {
	defer p.drop(dst)
	defer p.drop(src)
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		p.waitFlowing()
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *Proxy) drop(c net.Conn) {
	c.Close()
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}
