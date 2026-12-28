//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbschema"
)

// Exercise the actual main in a child: running it in a goroutine would let
// the shutdown goroutine survive main's return, masking #2807.
func TestSIGTERMDrainsHTTP(t *testing.T) {
	if port := os.Getenv("CORESCOPE_TEST_SHUTDOWN_PORT"); port != "" {
		os.Args = []string{"server", "-db", "test.db", "-port", port}
		main()
		fmt.Println("main returned")
		return
	}

	dir := t.TempDir()
	db := setupTestDB(t)
	defer db.Close()
	if err := dbschema.Apply(db.conn, t.Logf); err != nil {
		t.Fatal(err)
	}
	if _, err := db.conn.Exec("VACUUM INTO ?", dir+"/test.db"); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	ln.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var logs bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSIGTERMDrainsHTTP$")
	cmd.Dir = dir
	cmd.Env = []string{"CORESCOPE_TEST_SHUTDOWN_PORT=" + port}
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
		if t.Failed() {
			t.Log(logs.String())
		}
	}()

	// Wait for the listener to open, then later for Shutdown to close it.
	// Neither step depends on a fixed startup or shutdown delay.
	dial := func(wantOpen bool) net.Conn {
		t.Helper()
		for ctx.Err() == nil {
			conn, err := net.DialTimeout("tcp", addr, time.Second)
			if (err == nil) == wantOpen {
				return conn
			}
			if conn != nil {
				conn.Close()
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for listener open=%t", wantOpen)
		return nil
	}

	conn := dial(true)
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	// 100 Continue proves the handler has started reading the body.
	// Hold it there until Shutdown stops accepting connections.
	if _, err := fmt.Fprintf(conn, "POST /api/packets/observations HTTP/1.1\r\nHost: %s\r\nExpect: 100-continue\r\nContent-Length: 2\r\n\r\n", addr); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	interim, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	interim.Body.Close()
	if interim.StatusCode != http.StatusContinue {
		t.Fatalf("expected 100 Continue, got %s", interim.Status)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	dial(false)
	if _, err := io.WriteString(conn, "{}"); err != nil {
		t.Fatalf("in-flight request cut short: %v", err)
	}
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("in-flight request cut short: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"results"`) {
		t.Fatalf("incomplete response: %s %q, err=%v", resp.Status, body, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	// The race detector can keep a child alive briefly after main returns.
	// Require completion before that point, not merely before process exit.
	beforeReturn, _, returned := strings.Cut(logs.String(), "main returned")
	if !returned || !strings.Contains(beforeReturn, "[server] shutdown complete") {
		t.Fatal("server exited before completing shutdown")
	}
}
