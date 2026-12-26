package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/meshcore-analyzer/dbschema/pgschema"
	"github.com/meshcore-analyzer/dbx/dbxtest"
)

// TestWaitForSchemaWaitsForTheIngestor: a server started beside an ingestor
// that is still migrating (the Docker image starts both at once) waits for
// the schema instead of exiting, and starts once the ingestor is done.
func TestWaitForSchemaWaitsForTheIngestor(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	applied := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		applied <- pgschema.Apply(context.Background(), db, nil)
	}()
	start := time.Now()
	if err := waitForSchema(db, time.Minute, 20*time.Millisecond); err != nil {
		t.Fatalf("waitForSchema: %v", err)
	}
	if err := <-applied; err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if time.Since(start) < 300*time.Millisecond {
		t.Error("waitForSchema returned before the schema was applied")
	}
}

// TestWaitForSchemaGivesUp: with no ingestor the wait is bounded and the
// error still tells the operator to start the ingestor.
func TestWaitForSchemaGivesUp(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	err := waitForSchema(db, 150*time.Millisecond, 20*time.Millisecond)
	if !errors.Is(err, pgschema.ErrSchemaBehind) || !strings.Contains(err.Error(), "start the ingestor first") || !strings.Contains(err.Error(), "waited") {
		t.Fatalf("waitForSchema with no ingestor = %v, want ErrSchemaBehind after the wait", err)
	}
}

// TestWaitForSchemaOtherErrorsReturnAtOnce: only a schema that is behind is
// waited for; a database that cannot be read fails startup at once.
func TestWaitForSchemaOtherErrorsReturnAtOnce(t *testing.T) {
	db := dbxtest.OpenPostgres(t)
	db.Close()
	start := time.Now()
	err := waitForSchema(db, time.Minute, 20*time.Millisecond)
	if err == nil || errors.Is(err, pgschema.ErrSchemaBehind) {
		t.Fatalf("waitForSchema on a closed pool = %v, want its error", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("waitForSchema took %s on a closed pool; it should not wait", time.Since(start))
	}
}
