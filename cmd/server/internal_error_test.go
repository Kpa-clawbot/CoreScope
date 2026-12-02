package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #2485: a failing DB call must not reach the client as driver text.
func TestInternalErrorsAreNotLeaked(t *testing.T) {
	srv, router := setupTestServer(t)
	if _, err := srv.db.conn.Exec(`DROP TABLE observer_metrics`); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	paths := []string{
		"/api/observers/OBS1/metrics",
		"/api/nodes/aabbccdd11223344/battery",
	}
	for _, p := range paths {
		buf.Reset()
		req := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("%s: status %d, body %s", p, w.Code, w.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if len(body) != 1 || body["error"] != "internal error" {
			t.Errorf("%s: body %q, want only {\"error\":\"internal error\"}", p, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "no such table") {
			t.Errorf("%s: driver text leaked: %s", p, w.Body.String())
		}
		logged := buf.String()
		if !strings.Contains(logged, "no such table") || !strings.Contains(logged, "GET "+strings.SplitN(p, "?", 2)[0]) {
			t.Errorf("%s: error not logged with method and route: %q", p, logged)
		}
	}
}

// The raw-error 500 pattern must not come back (#2485): a 500 answer may not
// carry err.Error() (or a string built from it) as its message.
func TestNoRawErrorIn500Responses(t *testing.T) {
	re := regexp.MustCompile(`writeError\(\s*w,\s*(500|http\.StatusInternalServerError)\s*,[^\n]*\.Error\(\)`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if re.MatchString(line) {
				t.Errorf("%s:%d sends a raw error in a 500; use writeInternalError: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
