package dbx

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	pingBackoffStart = 250 * time.Millisecond
	pingBackoffMax   = 2 * time.Second
)

// IsTransientConnError reports whether err is a network-level failure that a
// new pod commonly sees right after start (NetworkPolicy not yet admitting its
// IP, a service name not resolvable yet), or what a client sees while
// PostgreSQL restarts (its connections shut down, the socket closed under a
// query, the server still starting, a server that accepts the connection and
// never answers it), and that is worth retrying. Auth
// failures, a missing database and TLS errors are not transient.
func IsTransientConnError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	// A connect that ran out of connect_timeout: the server accepted the
	// connection and never answered (hung, overloaded, a half-open path).
	// Any other deadline is the caller's own and final; callers that retry
	// with a context check ctx.Err() themselves (PingWithRetry).
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) && pgconn.Timeout(err) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return transientSQLState(pg.Code)
	}
	// On Windows a refused dial carries WSAECONNREFUSED, which errors.Is does
	// not match to syscall.ECONNREFUSED (retry_windows.go).
	for _, errno := range platformTransientErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return dns.IsTemporary || dns.IsNotFound || dns.IsTimeout
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// transientSQLState: the server is going down or coming up (57P01
// admin_shutdown, 57P02 crash_shutdown, 57P03 cannot_connect_now), or the
// connection failed (class 08). 08004, the server rejecting the connection,
// is a refusal, not an outage.
func transientSQLState(code string) bool {
	switch code {
	case "57P01", "57P02", "57P03":
		return true
	case "08004":
		return false
	}
	return len(code) == 5 && code[:2] == "08"
}

// PingWithRetry pings db, retrying transient connection errors with backoff
// (250 ms doubling, capped at 2 s) until maxWait elapses or ctx is done. It
// returns the last error; a non-transient error is returned at once. It logs
// nothing.
func PingWithRetry(ctx context.Context, db *sql.DB, maxWait time.Duration) error {
	deadline := time.Now().Add(maxWait)
	delay := pingBackoffStart
	for {
		err := db.PingContext(ctx)
		if err == nil || !IsTransientConnError(err) {
			return err
		}
		if ctx.Err() != nil || time.Now().Add(delay).After(deadline) {
			return err
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		if delay *= 2; delay > pingBackoffMax {
			delay = pingBackoffMax
		}
	}
}
