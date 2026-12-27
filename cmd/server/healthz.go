package main

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
)

// readiness tracks whether background init goroutines have completed.
// Set to 1 once store.Load, pickBestObservation, and neighbor graph build are done.
var readiness atomic.Int32

// healthzLoadingResponse is the 503 body of /api/healthz. It is unchanged
// since before the database fields, and carries neither of them.
type healthzLoadingResponse struct {
	Ready  bool   `json:"ready"`
	Reason string `json:"reason"`
}

// healthzResponse is the 200 body of /api/healthz. Its fields, and those of
// healthzBackfill, are declared in key order: the order the map this struct
// replaced was encoded in.
type healthzResponse struct {
	// DB is the database state from the background probe (db_health.go):
	// dbStateOK, dbStateBusy or dbStateUnreachable. The status stays 200
	// whatever it says: the server still answers from memory.
	DB string `json:"db"`
	// DBLastOKUnix is when the database last answered a probe, in unix
	// seconds; 0 means not since the server started.
	DBLastOKUnix   int64                             `json:"dbLastOkUnix"`
	Backfill       healthzBackfill                   `json:"from_pubkey_backfill"`
	IngestLiveness map[string]SourceLivenessSnapshot `json:"ingest_liveness,omitempty"`
	LoadedObs      int                               `json:"loadedObs"`
	LoadedTx       int                               `json:"loadedTx"`
	Ready          bool                              `json:"ready"`
}

// healthzBackfill is from_pubkey_backfill in healthzResponse.
type healthzBackfill struct {
	Done      bool  `json:"done"`
	Processed int64 `json:"processed"`
	Total     int64 `json:"total"`
}

// handleHealthz returns 200 when the server is ready to serve queries,
// or 503 while background initialization is still running.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if readiness.Load() == 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(healthzLoadingResponse{Reason: "loading"})
		return
	}

	var loadedTx, loadedObs int
	if s.store != nil {
		func() {
			s.store.mu.RLock()
			defer s.store.mu.RUnlock()
			loadedTx = len(s.store.packets)
			select {
			case <-s.store.StartupLoadDone():
				loadedObs = s.store.totalObs
			default:
				// Background fill publishes indexes before the packet slice.
				// Keep counting the slice until that startup work has finished.
				for _, p := range s.store.packets {
					loadedObs += len(p.Observations)
				}
			}
		}()
	}

	// #1143 (M2): expose from_pubkey backfill progress so operators can
	// see whether the legacy ADVERT backfill is still running. NULL rows
	// produce empty attribution results during the in-flight window.
	// Cycle-3 m2c: snapshot all three fields under a single read lock so
	// /api/healthz never observes a torn state (e.g. done=true with
	// processed<total).
	bfTotal, bfProcessed, bfDone := fromPubkeyBackfillSnapshot()
	dbState, dbLastOK := s.db.healthState()
	w.WriteHeader(http.StatusOK)
	resp := healthzResponse{
		DB:        dbState,
		Backfill:  healthzBackfill{Done: bfDone, Processed: bfProcessed, Total: bfTotal},
		LoadedObs: loadedObs,
		LoadedTx:  loadedTx,
		Ready:     true,
	}
	if !dbLastOK.IsZero() {
		resp.DBLastOKUnix = dbLastOK.Unix()
	}
	// PR #1609 M1: surface per-MQTT-source receipt vs write-path
	// liveness so operators can distinguish "broker alive, write
	// path stuck" (lastReceiptUnix recent, lastMessageUnix stale)
	// from "everything stalled" (both stale). Additive — older
	// ingestor builds simply produce no entry and the field is
	// omitted. Schema-compatible with prior /healthz consumers.
	//
	// On Postgres the map is a row of the database itself. While the probe
	// says the database cannot be asked, this request does not ask it
	// either: the read would only wait for its own timeout and find nothing.
	if !s.db.isPostgres() || dbState == dbStateOK {
		resp.IngestLiveness = readIngestorSourceLivenessFrom(s.db)
	}
	json.NewEncoder(w).Encode(resp)
}
