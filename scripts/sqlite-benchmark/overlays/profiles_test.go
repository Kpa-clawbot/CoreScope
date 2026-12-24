package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"
	"testing/synctest"
	"time"
)

// File capture only. The application's optional HTTP profiler stays disabled.
// This helper is used exclusively by separate diagnostic invocations.
func benchBeginProfiles(directory string) (func() error, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	cpu, err := os.Create(filepath.Join(directory, "cpu.pprof"))
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(cpu); err != nil {
		cpu.Close()
		return nil, err
	}
	previous := runtime.SetMutexProfileFraction(5)
	runtime.SetBlockProfileRate(10000)
	return func() error {
		pprof.StopCPUProfile()
		runtime.SetMutexProfileFraction(previous)
		runtime.SetBlockProfileRate(0)
		if err := cpu.Close(); err != nil {
			return err
		}
		runtime.GC()
		for _, kind := range []string{"heap", "mutex", "block"} {
			file, err := os.Create(filepath.Join(directory, kind+".pprof"))
			if err != nil {
				return err
			}
			err = pprof.Lookup(kind).WriteTo(file, 0)
			closeErr := file.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	}, nil
}

// The controller may abandon a worker before its measurement window ends.
func benchWaitUntil(ctx context.Context, until int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	delay := time.Duration(until - benchMono())
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// The controller uses the presence of done.json as its completion barrier.
func benchPublishProfileMarker(dir string, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".done-*.tmp")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	if err = errors.Join(writeErr, temp.Close()); err == nil {
		err = os.Rename(temp.Name(), filepath.Join(dir, "done.json"))
	}
	if err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}

func benchProfileWindow(ctx context.Context, c benchConfig) <-chan error {
	done := make(chan error, 1)
	if c.ProfileDir == "" {
		done <- nil
		close(done)
		return done
	}
	go func() {
		start, err := benchStart(ctx, c)
		var began, stopRequested int64
		if err == nil {
			err = benchWaitUntil(ctx, start+int64(c.Warmup)*int64(time.Second))
		}
		if err == nil {
			var finish func() error
			finish, err = benchBeginProfiles(c.ProfileDir)
			if err == nil {
				began = benchMono()
				err = benchWaitUntil(ctx, start+int64(c.Warmup+c.Seconds)*int64(time.Second))
				stopRequested = benchMono()
				err = errors.Join(err, finish())
			}
		}
		result := struct {
			Complete       bool   `json:"complete"`
			Error          string `json:"error,omitempty"`
			RequestedStart int64  `json:"requested_start_ns"`
			RequestedEnd   int64  `json:"requested_end_ns"`
			CaptureStart   int64  `json:"capture_start_ns"`
			StopRequested  int64  `json:"stop_requested_ns"`
			Finished       int64  `json:"finished_ns"`
		}{Complete: err == nil, RequestedStart: start + int64(c.Warmup)*int64(time.Second), RequestedEnd: start + int64(c.Warmup+c.Seconds)*int64(time.Second), CaptureStart: began, StopRequested: stopRequested, Finished: benchMono()}
		if err != nil {
			result.Error = err.Error()
		}
		done <- errors.Join(err, benchPublishProfileMarker(c.ProfileDir, result))
		close(done)
	}()
	return done
}

// database/sql exposes cumulative pool counters. Report their window deltas,
// separately from request and writer-lock distributions; never subtract p95s.
func benchPoolWindow(ctx context.Context, c benchConfig, db *sql.DB) <-chan error {
	done := make(chan error, 1)
	go func() {
		defer close(done)
		start, err := benchStart(ctx, c)
		if err == nil {
			err = benchWaitUntil(ctx, start+int64(c.Warmup)*int64(time.Second))
		}
		if err != nil {
			done <- err
			return
		}
		before, first := db.Stats(), benchMono()
		if err := benchWaitUntil(ctx, start+int64(c.Warmup+c.Seconds)*int64(time.Second)); err != nil {
			done <- err
			return
		}
		after, last := db.Stats(), benchMono()
		result := struct {
			Scope        string `json:"scope"`
			First        int64  `json:"first_ns"`
			Last         int64  `json:"last_ns"`
			WaitCount    int64  `json:"wait_count_delta"`
			WaitDuration int64  `json:"wait_duration_ns_delta"`
			MaxOpen      int    `json:"max_open_connections"`
		}{"ingestor database/sql pool", first, last, after.WaitCount - before.WaitCount, int64(after.WaitDuration - before.WaitDuration), after.MaxOpenConnections}
		done <- benchWriteJSON(filepath.Join(c.Output, "db-pool.json"), result)
	}()
	return done
}

func TestCoreScopeBenchmarkControlProfilesWritePrivateFiles(t *testing.T) {
	dir := t.TempDir()
	finish, err := benchBeginProfiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Millisecond)
	for time.Now().Before(deadline) {
		_ = fmt.Sprint(time.Now().UnixNano())
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"cpu", "heap", "mutex", "block"} {
		info, err := os.Stat(filepath.Join(dir, kind+".pprof"))
		if err != nil || info.Size() == 0 {
			t.Fatalf("missing %s profile: %v", kind, err)
		}
	}
	if err := <-benchProfileWindow(t.Context(), benchConfig{}); err != nil {
		t.Fatal(err)
	}
}

// A diagnostic server starts before background loading and cold SQL queries.
// The coordinator owns those timeouts and publishes the common measurement clock later.
func TestCoreScopeBenchmarkControlLateStart(t *testing.T) {
	startFile := filepath.Join(t.TempDir(), "start.json")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		written := make(chan error, 1)
		go func() {
			time.Sleep(3 * time.Minute)
			// run.py publishes the completed JSON document with an atomic rename.
			err := os.WriteFile(startFile+".tmp", []byte(`{"mono_ns":42}`), 0600)
			if err == nil {
				err = os.Rename(startFile+".tmp", startFile)
			}
			written <- err
		}()
		start, err := benchStart(ctx, benchConfig{StartFile: startFile})
		if err != nil || start != 42 {
			t.Errorf("late coordinator barrier: start=%d err=%v", start, err)
		}
		if err := <-written; err != nil {
			t.Fatal(err)
		}
	})
}

func TestCoreScopeBenchmarkControlBarrierCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := benchWaitUntil(ctx, int64(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled measurement window: %v", err)
	}
	path := filepath.Join(t.TempDir(), "not-published")
	if _, err := benchStart(ctx, benchConfig{StartFile: path}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled barrier: %v", err)
	}
	if _, err := benchStart(t.Context(), benchConfig{StartFile: t.TempDir()}); err == nil || os.IsNotExist(err) {
		t.Fatalf("permanent read error: %v", err)
	}
}

func TestCoreScopeBenchmarkControlPoolWriteErrorReachesCaller(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("pool samples require the Linux measurement clock")
	}
	root := t.TempDir()
	config := benchConfig{StartFile: filepath.Join(root, "start.json"), Output: filepath.Join(root, "missing")}
	if err := os.WriteFile(config.StartFile, []byte(`{"mono_ns":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := <-benchPoolWindow(t.Context(), config, db); !os.IsNotExist(err) {
		t.Fatalf("pool window error = %v, want missing output directory", err)
	}
}

func TestCoreScopeBenchmarkControlProfileMarker(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("profile completion records include the Linux measurement clock")
	}
	t.Run("publish complete document", func(t *testing.T) {
		dir := t.TempDir()
		marker := filepath.Join(dir, "done.json")
		previous := `{"complete":false,"error":"previous capture"}`
		if err := os.WriteFile(marker, []byte(previous), 0600); err != nil {
			t.Fatal(err)
		}
		// A reader of the previous inode must never see the next document's writes.
		snapshot := filepath.Join(t.TempDir(), "previous.json")
		if err := os.Link(marker, snapshot); err != nil {
			t.Fatal(err)
		}
		start := filepath.Join(t.TempDir(), "start.json")
		if err := os.WriteFile(start, []byte(`{"mono_ns":1}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := <-benchProfileWindow(t.Context(), benchConfig{StartFile: start, ProfileDir: dir}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(snapshot)
		if err != nil || string(data) != previous {
			t.Fatalf("previous document changed during publication: %s, %v", data, err)
		}
		data, err = os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		var published struct {
			Complete bool  `json:"complete"`
			Finished int64 `json:"finished_ns"`
		}
		if err := json.Unmarshal(data, &published); err != nil || !published.Complete || published.Finished <= 0 {
			t.Fatalf("invalid completion record: %s, %v", data, err)
		}
	})
	t.Run("capture and publication errors", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "done.json"), 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := <-benchProfileWindow(ctx, benchConfig{StartFile: filepath.Join(dir, "missing"), ProfileDir: dir})
		var publication *os.LinkError
		if !errors.Is(err, context.Canceled) || !errors.As(err, &publication) {
			t.Errorf("expected cancellation and publication error: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "done.json" {
			t.Errorf("left scratch files after failed publication: %v, %v", entries, err)
		}
	})
}
