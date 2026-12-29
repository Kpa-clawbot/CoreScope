package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/meshcore-analyzer/dbschema"
	"github.com/meshcore-analyzer/lora"
	"github.com/meshcore-analyzer/packetpath"
)

// DBStats tracks operational metrics for the ingestor database.
type DBStats struct {
	TransmissionsInserted  atomic.Int64
	ObservationsInserted   atomic.Int64
	DuplicateTransmissions atomic.Int64
	NodeUpserts            atomic.Int64
	ObserverUpserts        atomic.Int64
	WriteErrors            atomic.Int64
	SignatureDrops         atomic.Int64
	// ClientUnlinkedDropped counts meshcore/client/<pubkey>/... messages
	// dropped by the linked-only filter (clientRxCoverage.requireLinkedCompanion).
	ClientUnlinkedDropped atomic.Int64
	// RelayTouches counts nodes.last_seen refreshes driven by relay
	// participation rather than an ADVERT (#1598).
	RelayTouches atomic.Int64
	// WALCommits tracks every successful tx.Commit() that may have flushed
	// WAL pages.
	WALCommits atomic.Int64
	// BackfillUpdates tracks per-named-backfill row write counts so an
	// infinite-loop backfill (cf #1119) is obvious from the perf page.
	BackfillUpdates sync.Map // name (string) -> *atomic.Int64
}

// IncBackfill increments the backfill counter for the given name, allocating
// the counter on first use.
func (s *DBStats) IncBackfill(name string) {
	v, ok := s.BackfillUpdates.Load(name)
	if !ok {
		nc := new(atomic.Int64)
		actual, loaded := s.BackfillUpdates.LoadOrStore(name, nc)
		if loaded {
			v = actual
		} else {
			v = nc
		}
	}
	v.(*atomic.Int64).Add(1)
}

// SnapshotBackfills returns a name->count copy of all backfill counters.
func (s *DBStats) SnapshotBackfills() map[string]int64 {
	out := make(map[string]int64)
	s.BackfillUpdates.Range(func(k, v interface{}) bool {
		out[k.(string)] = v.(*atomic.Int64).Load()
		return true
	})
	return out
}

// Store wraps the SQLite database for packet ingestion.
type Store struct {
	db    *sql.DB
	path  string // filesystem path to the SQLite DB (used to resolve queue dirs)
	Stats DBStats

	// readDB is a read-only connection for background scans, so they do not
	// occupy the single writer connection while MQTT packets wait for it.
	// nil for an in-memory database; use readerDB().
	readDB *sql.DB

	// compactStorage is db.compactStorage, set once at startup.
	compactStorage bool

	// plannerStatsAt is when RefreshPlannerStats last succeeded in this
	// process, in Unix nanoseconds (0: not yet).
	plannerStatsAt atomic.Int64

	// linkedCompanions is the linked-only ingest filter
	// (linked_companions.go); nil means off.
	linkedCompanions *linkedCompanionSet

	stmtGetTxByHash            *sql.Stmt
	stmtInsertTransmission     *sql.Stmt
	stmtUpdateTxFirstSeen      *sql.Stmt
	stmtBumpTxLastSeen         *sql.Stmt
	stmtInsertObservation      *sql.Stmt
	stmtInsertObservationRadio *sql.Stmt // #1869, sparse rx_radio_id
	stmtInsertAdvertEvidence   *sql.Stmt
	hopBackfillCancel          context.CancelFunc // stops the observation_hops backfill on Close
	hopIndexDays               int                // retention.hopIndexDays; 0 = no hop index (see ConfigureObservationHops)
	hopMaintMu                 sync.Mutex         // serializes the hop index backfill and trim
	stmtUpsertNode             *sql.Stmt
	stmtIncrementAdvertCount   *sql.Stmt
	stmtUpdateObserver         *sql.Stmt // UpsertObserverAt/StatusAt fast path; see upsertObserver
	stmtUpsertObserver         *sql.Stmt // its INSERT fallback for a new observer
	stmtGetObserverIdx         *sql.Stmt
	stmtUpdateObserverLastSeen *sql.Stmt
	stmtUpdateNodeTelemetry    *sql.Stmt
	stmtTouchNodeLastSeen      *sql.Stmt
	stmtUpsertMetrics          *sql.Stmt

	stmtGetLegacyAdvertObservation *sql.Stmt

	sampleIntervalSec int
	backfillWg        sync.WaitGroup

	advertEvidenceComplete atomic.Bool // restored from durable migration status

	// prefixIdx holds the prefix → pubkey index used by the
	// resolved_path writer (#1547). Rebuilt on startup and once per
	// neighbor-edges builder tick (60s).
	prefixIdx prefixIdxHolder

	// pathTrust is the operator's threshold for a hop prefix in
	// resolved_path (#1784). Set once at startup; the zero value is the
	// default, every length counts.
	pathTrust packetpath.TrustConfig

	// relayTouched is the debounce map for touchRelayNodesLocked:
	// pubkey -> rxTime of the last last_seen write (#1598). Guarded by
	// writerMu, which InsertTransmission holds for its whole body.
	relayTouched map[string]time.Time

	// shiftedCopies remembers recent payloads to spot a frame whose
	// path-length byte was corrupted (#2569). Created on first use under
	// writerMu; safe for concurrent use itself.
	shiftedCopies *packetpath.ShiftedCopies
}

// relayTouchDebounce is the minimum interval between two last_seen writes
// for the same relay node. A backbone repeater appears in thousands of
// paths per hour; without this the ingest path would issue one UPDATE per
// observation for no added freshness.
const relayTouchDebounce = 5 * time.Minute

// relayTouchedMaxEntries caps the debounce map. One entry per node ever
// seen relaying — ~10^3-10^4 on real deployments — but a long-lived
// process on a large mesh should not grow it without bound. On overflow
// we drop entries older than two debounce windows, which can only cause
// an extra UPDATE, never a missed one.
const relayTouchedMaxEntries = 50000

// walAutocheckpointPages is how many WAL pages collect before a commit also
// copies them into the database: 16 MiB instead of SQLite's 4, so fewer packet
// inserts pay for one. journalSizeLimit is what the WAL file is cut back to
// when it starts over after having grown past it (a long reader).
const (
	walAutocheckpointPages = 4000
	journalSizeLimit       = 64 << 20
)

var writerPragmas = []string{
	"PRAGMA temp_store = MEMORY", // sorts of a few MiB, otherwise in temp files
	fmt.Sprintf("PRAGMA wal_autocheckpoint = %d", walAutocheckpointPages),
	fmt.Sprintf("PRAGMA journal_size_limit = %d", journalSizeLimit),
}

// openReader opens the read-only connection for background scans, or returns
// nil when there is none to open (an in-memory database) or it fails: readerDB
// then falls back to the writer connection, as before.
func openReader(dbPath string) *sql.DB {
	if strings.Contains(dbPath, ":memory:") || strings.Contains(dbPath, "mode=memory") {
		return nil
	}
	rdb, err := sql.Open("sqlite3", "file:"+dbPath+"?mode=ro&_busy_timeout=5000&_cache_size=-8192")
	if err == nil {
		rdb.SetMaxOpenConns(1)
		if err = rdb.Ping(); err == nil {
			return rdb
		}
		rdb.Close()
	}
	log.Printf("[db] no separate read connection, background scans share the writer's: %v", err)
	return nil
}

// readerDB returns the connection for background scans. It sees everything
// committed before a query starts.
func (s *Store) readerDB() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

// OpenStore opens or creates a SQLite DB at the given path, applying the
// v3 schema that is compatible with the Node.js server.
func OpenStore(dbPath string) (*Store, error) {
	return OpenStoreWithInterval(dbPath, 300)
}

// OpenStoreWithInterval opens or creates a SQLite DB with a configurable sample interval.
func OpenStoreWithInterval(dbPath string, sampleIntervalSec int) (_ *Store, err error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}

	db, err := sql.Open("sqlite3", dbschema.WriterDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("opening db: %w", err)
	}
	// Every failure from here on must release the database: a leaked handle
	// keeps the file open (on Windows it cannot even be deleted).
	defer func() {
		if err != nil {
			db.Close()
		}
	}()

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("pinging db: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	// Not URI parameters of mattn/go-sqlite3, so they are set on the one
	// connection. A failure costs speed, not correctness.
	for _, p := range writerPragmas {
		if _, err := db.Exec(p); err != nil {
			log.Printf("[db] warning: %s: %v", p, err)
		}
	}
	log.Printf("SQLite config: busy_timeout=5000ms, max_open_conns=1, max_idle_conns=1, journal=WAL, synchronous=FULL, wal_autocheckpoint=%d pages", walAutocheckpointPages)

	if err := applySchema(db); err != nil {
		return nil, fmt.Errorf("applying schema: %w", err)
	}

	// Apply the additional server-originated migrations (now owned by
	// the ingestor per #1287). Adds the indexes/columns that used to live
	// in cmd/server/ensure_*.go: server now ASSERTS these exist.
	if err := dbschema.Apply(db, log.Printf); err != nil {
		return nil, fmt.Errorf("dbschema.Apply: %w", err)
	}

	s := &Store{db: db, path: dbPath, sampleIntervalSec: sampleIntervalSec}
	if err := s.prepareStatements(); err != nil {
		return nil, fmt.Errorf("preparing statements: %w", err)
	}
	s.readDB = openReader(dbPath)

	// Continue the scope-match tally from where the previous process left
	// off. Not fatal: a tally that cannot be read costs an observability
	// number, and refusing to ingest over it would be the worse trade.
	if err := s.LoadScopeMatchTotals(); err != nil {
		log.Printf("[regions] restoring scope-match tally: %v", err)
	}

	// Schedule async migrations. These must NOT block boot. See
	// async_migration.go for the convention.
	// PREFLIGHT: async=true reason="composite index build on observations (1.9M+ rows in prod) — converted from sync after v3.8.3"
	var idxDone int
	if s.db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'obs_observer_ts_idx_v1'").Scan(&idxDone) != nil {
		if err := s.RunAsyncMigration(context.Background(), "obs_observer_ts_idx_v1",
			func(ctx context.Context, d *sql.DB) error {
				log.Println("[migration/async] Building (observer_idx, timestamp) composite index on observations...")
				if _, err := d.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS `+dbschema.ObserverTimestampIndex+` ON observations(observer_idx, timestamp)`); err != nil {
					return err
				}
				// The composite serves every observer_idx lookup.
				if _, err := d.ExecContext(ctx, `DROP INDEX IF EXISTS idx_observations_observer_idx`); err != nil {
					return err
				}
				if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO _migrations (name) VALUES ('obs_observer_ts_idx_v1')`); err != nil {
					return err
				}
				log.Println("[migration/async] observations(observer_idx, timestamp) index created")
				return nil
			}); err != nil {
			log.Printf("[migration/async] scheduling obs_observer_ts_idx_v1 failed: %v", err)
		}
	}

	// Channel pages: walk one channel's messages newest-first instead of
	// computing the latest observation of every message in it (cmd/server
	// GetChannelMessages falls back to that while the index is missing).
	// PREFLIGHT: async=true reason="partial index over payload_type=5 rows of transmissions; one table scan, must not block ingestor boot"
	if err := s.RunAsyncMigration(context.Background(), "tx_channel_last_seen_idx_v1",
		func(ctx context.Context, d *sql.DB) error {
			_, err := d.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS `+dbschema.ChannelLastSeenIndex+` ON transmissions(channel_hash, last_seen DESC, id DESC) WHERE payload_type = 5`)
			return err
		}); err != nil {
		log.Printf("[migration/async] scheduling tx_channel_last_seen_idx_v1 failed: %v", err)
	}

	// #1690: backfill transmissions.last_seen from MAX(observations.timestamp)
	// per transmission. The column is added inline by dbschema.Apply (cheap
	// metadata-only ALTER); the populate query is potentially expensive
	// (full obs scan + group) so we run it async. Subsequent observation
	// inserts maintain the column inline (see InsertTransmission below).
	// PREFLIGHT: async=true reason="full-table backfill JOIN (1.9M+ obs × 86k+ tx in prod) — must not block ingestor boot"
	if err := s.RunAsyncMigration(context.Background(), "tx_last_seen_backfill_v1",
		func(ctx context.Context, d *sql.DB) error {
			log.Println("[migration/async] Backfilling transmissions.last_seen from MAX(observations.timestamp)...")
			res, err := d.ExecContext(ctx, `
				UPDATE transmissions
				SET last_seen = COALESCE((
					SELECT MAX(timestamp) FROM observations WHERE transmission_id = transmissions.id
				), last_seen)
				WHERE last_seen = 0
			`)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			log.Printf("[migration/async] transmissions.last_seen backfill complete: %d rows updated", n)
			return nil
		}); err != nil {
		log.Printf("[migration/async] scheduling tx_last_seen_backfill_v1 failed: %v", err)
	}

	// #1856: rewrite content hashes written before #787 (full header byte)
	// to the payload-type-bits formula, merging rows that then collide. Only
	// rows present at boot can be stale — this process writes current hashes
	// — so the range is fixed here, before ingest starts.
	// PREFLIGHT: async=true reason="id-cursor scan of transmissions (86k+ rows in prod) read in 5000-row batches outside the writer lock, stale rows committed 250 per transaction; only pre-#787 rows are written"
	var hashMigrateMaxID int64
	if err := db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM transmissions`).Scan(&hashMigrateMaxID); err != nil {
		log.Printf("[migration/async] %s not scheduled (retried next boot): read max id: %v", contentHashMigrationName, err)
	} else if err := s.RunAsyncMigration(context.Background(), contentHashMigrationName,
		func(ctx context.Context, _ *sql.DB) error {
			_, _, err := s.migrateContentHashes(ctx, contentHashMigrationBatch, contentHashMigrationWriteBatch, hashMigrateMaxID)
			return err
		}); err != nil {
		log.Printf("[migration/async] scheduling %s failed: %v", contentHashMigrationName, err)
	}

	// A missing/failed completion lookup leaves preservation enabled. This
	// lifecycle state is restored on restart, independently of main's startup.
	var evidenceStatus string
	_ = db.QueryRow(`SELECT status FROM _async_migrations WHERE name='advert_route_evidence_v1'`).Scan(&evidenceStatus)
	s.advertEvidenceComplete.Store(evidenceStatus == "done")
	// The observation_hops backfill is deliberately NOT scheduled here; see
	// ScheduleObservationHopsBackfill (called from main once ingest is live).

	return s, nil
}

func applySchema(db *sql.DB) error {
	// auto_vacuum=INCREMENTAL is set via DSN pragma (must be before journal_mode).
	// Logging of current mode is handled by CheckAutoVacuum — no duplicate log here.

	schema := `
		CREATE TABLE IF NOT EXISTS nodes (
			public_key TEXT PRIMARY KEY,
			name TEXT,
			role TEXT,
			lat REAL,
			lon REAL,
			last_seen TEXT,
			first_seen TEXT,
			advert_count INTEGER DEFAULT 0,
			battery_mv INTEGER,
			temperature_c REAL,
			foreign_advert INTEGER DEFAULT 0
		);

		CREATE TABLE IF NOT EXISTS scope_match_totals (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			since_unix INTEGER NOT NULL,
			unique_matches INTEGER NOT NULL,
			explicit_over_derived INTEGER NOT NULL,
			ambiguous INTEGER NOT NULL,
			none_matches INTEGER NOT NULL,
			updated_unix INTEGER NOT NULL
		);

		CREATE TABLE IF NOT EXISTS observers (
			idx INTEGER PRIMARY KEY AUTOINCREMENT,
			id TEXT NOT NULL UNIQUE,
			name TEXT,
			iata TEXT,
			last_seen TEXT,
			first_seen TEXT,
			packet_count INTEGER DEFAULT 0,
			model TEXT,
			firmware TEXT,
			client_version TEXT,
			radio TEXT,
			battery_mv INTEGER,
			uptime_secs INTEGER,
			noise_floor REAL,
			inactive INTEGER DEFAULT 0,
			last_packet_at TEXT DEFAULT NULL,
			clock_skew_seconds INTEGER DEFAULT NULL,
			clock_skew_count_24h INTEGER DEFAULT 0,
			clock_last_naive_at TEXT DEFAULT NULL,
			can_relay INTEGER DEFAULT 1,
			can_relay_seen INTEGER DEFAULT 0,
			role TEXT
		);

		CREATE INDEX IF NOT EXISTS idx_nodes_last_seen ON nodes(last_seen);
		CREATE INDEX IF NOT EXISTS idx_observers_last_seen ON observers(last_seen);

		CREATE TABLE IF NOT EXISTS inactive_nodes (
			public_key TEXT PRIMARY KEY,
			name TEXT,
			role TEXT,
			lat REAL,
			lon REAL,
			last_seen TEXT,
			first_seen TEXT,
			advert_count INTEGER DEFAULT 0,
			battery_mv INTEGER,
			temperature_c REAL,
			foreign_advert INTEGER DEFAULT 0
		);

		CREATE INDEX IF NOT EXISTS idx_inactive_nodes_last_seen ON inactive_nodes(last_seen);

		CREATE TABLE IF NOT EXISTS transmissions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			raw_hex TEXT NOT NULL,
			hash TEXT NOT NULL UNIQUE,
			first_seen TEXT NOT NULL,
			route_type INTEGER,
			payload_type INTEGER,
			payload_version INTEGER,
			decoded_json TEXT,
			from_pubkey TEXT,
			last_seen INTEGER NOT NULL DEFAULT 0,
			created_at TEXT DEFAULT (datetime('now')),
			code1 TEXT,
			code2 TEXT
		);

		-- hash is UNIQUE, so it already has an index (dbschema.ensureHashIndex).
		CREATE INDEX IF NOT EXISTS idx_transmissions_first_seen ON transmissions(first_seen);
		CREATE INDEX IF NOT EXISTS idx_transmissions_payload_type ON transmissions(payload_type);
		-- idx_tx_code1 is created by the transport_codes_v1 migration below,
		-- after the ALTER runs — same reasoning as idx_transmissions_from_pubkey
		-- and idx_tx_last_seen_zero above: a legacy DB (table-exists,
		-- column-missing) would trip on this CREATE INDEX referencing code1
		-- before the column exists, since CREATE TABLE IF NOT EXISTS is a
		-- no-op against a pre-existing table.
		-- idx_transmissions_from_pubkey is created by the from_pubkey_v1
		-- migration after the column is added on legacy DBs (#1143).
		-- idx_tx_last_seen_zero (partial, WHERE last_seen=0) is created by
		-- dbschema.Apply after ensuring the last_seen column exists (#1690,
		-- partial-index swap #1740) — keep it OUT of this base schema block
		-- so legacy DBs (table-exists, column-missing) don't trip on the
		-- CREATE INDEX before the ALTER runs.

		-- Mobile client RX coverage: a roaming companion = a mobile observer
		-- with a moving GPS position, so it gets its own table rather than
		-- observations (which assumes a fixed observer/location).
		CREATE TABLE IF NOT EXISTS client_receptions (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			rx_pubkey     TEXT NOT NULL,
			heard_key     TEXT NOT NULL,
			heard_keylen  INTEGER NOT NULL,
			rssi          INTEGER,
			snr           REAL,
			lat           REAL NOT NULL,
			lon           REAL NOT NULL,
			pos_acc_m     REAL,
			rx_at         TEXT NOT NULL,
			ingested_at   TEXT NOT NULL,
			src           TEXT NOT NULL,
			UNIQUE(rx_pubkey, heard_key, rx_at)
		);
		-- Coverage queries filter by bbox AND match the heard node either by full
		-- key (heard_keylen=32 AND heard_key=?) or by 2-3 byte prefix. The composite
		-- (heard_key, heard_keylen, lat, lon) serves the heard_key-equality seek and
		-- carries lat/lon so the bbox range is satisfied from the index; it also
		-- supersedes the old single-column heard_key index. idx_client_recept_latlon
		-- lets the planner instead drive from a selective bbox. (#5, #18)
		CREATE INDEX IF NOT EXISTS idx_client_recept_heard_geo ON client_receptions(heard_key, heard_keylen, lat, lon);
		CREATE INDEX IF NOT EXISTS idx_client_recept_latlon ON client_receptions(lat, lon);
		-- rx_at backs both the retention reaper (DELETE WHERE rx_at < ?) and the
		-- leaderboard, which range-scans WHERE rx_at >= ? and aggregates per
		-- rx_pubkey in Go (see rxLeaderboard's frontier-weighted scoring). Without
		-- this index either would full-scan the table under the writer lock
		-- (verified by an EXPLAIN test). A dedicated rx_pubkey index stays
		-- redundant — the leaderboard no longer groups by rx_pubkey in SQL.
		CREATE INDEX IF NOT EXISTS idx_client_recept_rxat ON client_receptions(rx_at);
		DROP INDEX IF EXISTS idx_client_recept_rxpk;

		-- Self-reported name of each mobile client (companion), from the SELF_INFO
		-- name the app sends as "origin". Lets the leaderboard show a name even
		-- when the companion never advertised (so it isn't in the nodes table).
		CREATE TABLE IF NOT EXISTS client_observers (
			pubkey    TEXT PRIMARY KEY,
			name      TEXT,
			last_seen TEXT
		);

		-- Diagnostic RF observations from mobile clients. Unlike client_receptions
		-- this holds EVERY decodable packet, attributable or not, so it must never
		-- be used for coverage. pkt_hash is ComputeContentHash() — identical to
		-- transmissions.hash — so dark-traffic queries are a plain equality join.
		CREATE TABLE IF NOT EXISTS client_rx_observations (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			rx_pubkey     TEXT NOT NULL,
			rx_at         TEXT NOT NULL,
			ingested_at   TEXT NOT NULL,
			pkt_hash      TEXT NOT NULL,
			route_type    INTEGER NOT NULL,
			payload_type  INTEGER NOT NULL,
			code1         TEXT,
			code2         TEXT,
			scope_name    TEXT,
			hash_size     INTEGER NOT NULL,
			hop_count     INTEGER NOT NULL,
			path_json     TEXT,
			forwarder     TEXT,
			snr           REAL,
			rssi          INTEGER,
			lat           REAL NOT NULL,
			lon           REAL NOT NULL,
			pos_acc_m     REAL,
			UNIQUE(rx_pubkey, pkt_hash, rx_at)
		);
		CREATE INDEX IF NOT EXISTS idx_cro_prune     ON client_rx_observations(rx_at);
		CREATE INDEX IF NOT EXISTS idx_cro_hash      ON client_rx_observations(pkt_hash, rx_at);
		CREATE INDEX IF NOT EXISTS idx_cro_forwarder ON client_rx_observations(forwarder, rx_at);
		CREATE INDEX IF NOT EXISTS idx_cro_scope     ON client_rx_observations(scope_name, rx_at);

		-- RF environment samples from mobile clients: radio counters paired with
		-- a GPS point. Absolutes only — deltas are computed at query time, and a
		-- decrease in uptime_secs (reboot) or any counter (wrap) breaks the chain.
		CREATE TABLE IF NOT EXISTS client_rf_samples (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			rx_pubkey    TEXT NOT NULL,
			sampled_at   TEXT NOT NULL,
			ingested_at  TEXT NOT NULL,
			lat          REAL NOT NULL,
			lon          REAL NOT NULL,
			pos_acc_m    REAL,
			stationary   INTEGER NOT NULL DEFAULT 0,
			uptime_secs  INTEGER NOT NULL,
			battery_mv   INTEGER,
			queue_len    INTEGER,
			errors       INTEGER,
			noise_floor  INTEGER,
			last_rssi    INTEGER,
			last_snr     REAL,
			tx_air_secs  INTEGER,
			rx_air_secs  INTEGER,
			recv         INTEGER,
			sent         INTEGER,
			flood_rx     INTEGER,
			direct_rx    INTEGER,
			flood_tx     INTEGER,
			direct_tx    INTEGER,
			recv_errors  INTEGER,
			UNIQUE(rx_pubkey, sampled_at)
		);
		CREATE INDEX IF NOT EXISTS idx_crf_prune ON client_rf_samples(sampled_at);
		CREATE INDEX IF NOT EXISTS idx_crf_track ON client_rf_samples(rx_pubkey, sampled_at);

		-- Declared region lists reported by repeaters via ANON_REQ_TYPE_REGIONS.
		-- Observations, never state: "current" is the greatest observed_at for a
		-- target, NOT the greatest ingested_at — a drive buffered offline can
		-- arrive days late and must not overwrite a fresher reading.
		CREATE TABLE IF NOT EXISTS node_declared_regions (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			target         TEXT NOT NULL,
			rx_pubkey      TEXT NOT NULL,
			observed_at    TEXT NOT NULL,
			ingested_at    TEXT NOT NULL,
			regions_csv    TEXT NOT NULL,
			truncated      INTEGER NOT NULL DEFAULT 0,
			lat            REAL,
			lon            REAL,
			pos_acc_m      REAL,
			repeater_clock INTEGER,
			UNIQUE(target, rx_pubkey, observed_at)
		);
		CREATE INDEX IF NOT EXISTS idx_ndr_target ON node_declared_regions(target, observed_at);
		CREATE INDEX IF NOT EXISTS idx_ndr_prune  ON node_declared_regions(observed_at);

		-- Node names reported by repeaters themselves via ANON_REQ_TYPE_OWNER,
		-- asked by a mobile companion for a node this instance had no name for.
		-- Observations, never state, like node_declared_regions: "current" is the
		-- greatest observed_at for a target. The server falls back to it when
		-- nodes has no name (cmd/server/client_names.go).
		CREATE TABLE IF NOT EXISTS client_node_names (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			target         TEXT NOT NULL,
			rx_pubkey      TEXT NOT NULL,
			observed_at    TEXT NOT NULL,
			ingested_at    TEXT NOT NULL,
			name           TEXT NOT NULL,
			lat            REAL,
			lon            REAL,
			pos_acc_m      REAL,
			repeater_clock INTEGER,
			UNIQUE(target, rx_pubkey, observed_at)
		);
		CREATE INDEX IF NOT EXISTS idx_cnn_target ON client_node_names(target, observed_at);
		CREATE INDEX IF NOT EXISTS idx_cnn_prune  ON client_node_names(observed_at);
	`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("base schema: %w", err)
	}

	// Create observations table (v3 schema)
	obsExists := false
	row := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='observations'")
	var dummy string
	if row.Scan(&dummy) == nil {
		obsExists = true
	}

	if !obsExists {
		obs := `
			CREATE TABLE observations (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				transmission_id INTEGER NOT NULL REFERENCES transmissions(id),
				observer_idx INTEGER,
				direction TEXT,
				snr REAL,
				rssi REAL,
				score INTEGER,
				path_json TEXT,
				timestamp INTEGER NOT NULL
			);
			CREATE INDEX idx_observations_observer_idx ON observations(observer_idx);
			CREATE INDEX idx_observations_timestamp ON observations(timestamp);
		`
		if _, err := db.Exec(obs); err != nil {
			return fmt.Errorf("observations schema: %w", err)
		}
	}

	// Create/rebuild packets_v view (v3 schema: observer_idx → observers.idx).
	// cmd/server does not read it; external SQLite readers do, and without it
	// fresh installs get "no such table: packets_v". On a legacy observers table
	// (implicit rowid only) it joins on the rowid until dbschema.Apply's
	// observers rebuild recreates it on idx, so it stays readable if the
	// rebuild refuses.
	if err := dbschema.EnsurePacketsView(db); err != nil {
		return fmt.Errorf("packets_v view: %w", err)
	}

	// One-time migration: recalculate advert_count to count unique transmissions only
	db.Exec(`CREATE TABLE IF NOT EXISTS _migrations (name TEXT PRIMARY KEY)`)
	var migDone int
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'advert_count_unique_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Recalculating advert_count (unique transmissions only)...")
		// Note: this migration is gated on a one-shot _migrations row, so it
		// runs at most once per DB. The historical version used a LIKE-on-JSON
		// substring match (#1143). Switching to from_pubkey here is safe even
		// though the column may not yet be backfilled on legacy DBs: the
		// migration is already marked done on those DBs and won't re-run.
		db.Exec(`
			UPDATE nodes SET advert_count = (
				SELECT COUNT(*) FROM transmissions t
				WHERE t.payload_type = 4
				  AND t.from_pubkey = nodes.public_key
			)
		`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('advert_count_unique_v1')`)
		log.Println("[migration] advert_count recalculated")
	}

	// One-time migration: change noise_floor from INTEGER to REAL affinity.
	// SQLite doesn't support ALTER COLUMN, but existing float values are stored
	// as REAL regardless of column affinity. New table definition already uses REAL.
	// This migration casts any integer-stored noise_floor values to real.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'noise_floor_real_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Ensuring noise_floor values are stored as REAL...")
		db.Exec(`UPDATE observers SET noise_floor = CAST(noise_floor AS REAL) WHERE noise_floor IS NOT NULL AND typeof(noise_floor) = 'integer'`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('noise_floor_real_v1')`)
		log.Println("[migration] noise_floor migration complete")
	}

	// One-time migration: add telemetry columns to nodes and inactive_nodes tables.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'node_telemetry_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding telemetry columns to nodes/inactive_nodes...")

		// checkAndAddColumn checks whether `column` already exists in `table`
		// using PRAGMA table_info, and adds it if missing. All call sites pass
		// hardcoded table/column/type literals so there is no SQL injection risk.
		checkAndAddColumn := func(table, column, colType string) error {
			rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
			if err != nil {
				return fmt.Errorf("querying table info for %s: %w", table, err)
			}
			defer rows.Close()

			exists := false
			for rows.Next() {
				var cid int
				var name, ctype string
				var notnull, pk int
				var dfltValue sql.NullString
				if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
					return fmt.Errorf("scanning table info for %s: %w", table, err)
				}
				if name == column {
					exists = true
					break
				}
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterating table info for %s: %w", table, err)
			}
			if exists {
				return nil
			}
			if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colType)); err != nil {
				return fmt.Errorf("adding column %s to %s: %w", column, table, err)
			}
			return nil
		}

		if err := checkAndAddColumn("nodes", "battery_mv", "INTEGER"); err != nil {
			return err
		}
		if err := checkAndAddColumn("nodes", "temperature_c", "REAL"); err != nil {
			return err
		}
		if err := checkAndAddColumn("inactive_nodes", "battery_mv", "INTEGER"); err != nil {
			return err
		}
		if err := checkAndAddColumn("inactive_nodes", "temperature_c", "REAL"); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT INTO _migrations (name) VALUES ('node_telemetry_v1')`); err != nil {
			return fmt.Errorf("recording node_telemetry_v1 migration: %w", err)
		}
		log.Println("[migration] node telemetry columns added")
	}

	// One-time migration: add timestamp index on observations for fast stats queries.
	// Older databases created before this index was added suffer from full table scans
	// on COUNT(*) WHERE timestamp > ?, causing /api/stats to take 30s+.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'obs_timestamp_index_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding timestamp index on observations...")
		db.Exec(`CREATE INDEX IF NOT EXISTS idx_observations_timestamp ON observations(timestamp)`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('obs_timestamp_index_v1')`)
		log.Println("[migration] observations timestamp index created")
	}

	// #1481 P0-3: covering index for GetObserverPacketCounts. The query
	// joins observations → observers and GROUP BYs observer_idx with a
	// timestamp WHERE filter; a composite (observer_idx, timestamp)
	// index lets SQLite resolve the grouping + range filter from the
	// index alone instead of a 1.9M-row scan.
	//
	// CONVERTED TO ASYNC (preflight-async-migration-gate). Scheduling
	// happens in OpenStore() once the real *Store exists so the
	// backfill WaitGroup is shared with the rest of the ingestor.
	// The legacy `_migrations` gate is preserved by the async fn so
	// DBs that already completed the sync build stay no-op.

	// #1483: normalize nodes.public_key to lowercase. The server's
	// GetNodeLocationsByKeys lookup dropped LOWER(public_key) for perf
	// (#1481 P0-3) and now relies on stored keys being lowercase. The
	// decoder writes lowercase today, but legacy/admin/API inserts may
	// have left mixed-case rows. Idempotent: counts and lowers any
	// non-lowercase rows on every boot, runs once via _migrations gate
	// for the bulk fix. Re-running stays cheap because subsequent
	// passes match zero rows.
	if r := db.QueryRow("SELECT COUNT(*) FROM nodes WHERE public_key != lower(public_key)"); r != nil {
		var n int64
		_ = r.Scan(&n)
		if n > 0 {
			log.Printf("[migration] Normalizing %d nodes.public_key row(s) to lowercase (#1483)...", n)
			if _, err := db.Exec(`UPDATE nodes SET public_key = lower(public_key) WHERE public_key != lower(public_key)`); err != nil {
				log.Printf("[migration] public_key lowercase normalize failed: %v", err)
			} else {
				log.Printf("[migration] public_key lowercase normalize complete (%d rows)", n)
			}
		}
	}

	// observer_metrics table for RF health dashboard
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observer_metrics_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Creating observer_metrics table...")
		_, err := db.Exec(`
			CREATE TABLE IF NOT EXISTS observer_metrics (
				observer_id TEXT NOT NULL,
				timestamp TEXT NOT NULL,
				noise_floor REAL,
				tx_air_secs INTEGER,
				rx_air_secs INTEGER,
				recv_errors INTEGER,
				battery_mv INTEGER,
				PRIMARY KEY (observer_id, timestamp)
			)
		`)
		if err != nil {
			return fmt.Errorf("observer_metrics schema: %w", err)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observer_metrics_v1')`)
		log.Println("[migration] observer_metrics table created")
	}

	// Migration: add timestamp index for cross-observer time-range queries
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observer_metrics_ts_idx'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Creating observer_metrics timestamp index...")
		_, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_observer_metrics_timestamp ON observer_metrics(timestamp)`)
		if err != nil {
			return fmt.Errorf("observer_metrics timestamp index: %w", err)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observer_metrics_ts_idx')`)
		log.Println("[migration] observer_metrics timestamp index created")
	}

	// Migration: add inactive column to observers for soft-delete retention
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observers_inactive_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding inactive column to observers...")
		_, err := db.Exec(`ALTER TABLE observers ADD COLUMN inactive INTEGER DEFAULT 0`)
		if err != nil {
			// Column may already exist (e.g. fresh install with schema above)
			log.Printf("[migration] observers.inactive: %v (may already exist)", err)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observers_inactive_v1')`)
		log.Println("[migration] observers.inactive column added")
	}

	// Migration: add packets_sent and packets_recv columns to observer_metrics
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observer_metrics_packets_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding packets_sent/packets_recv columns to observer_metrics...")
		db.Exec(`ALTER TABLE observer_metrics ADD COLUMN packets_sent INTEGER`)
		db.Exec(`ALTER TABLE observer_metrics ADD COLUMN packets_recv INTEGER`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observer_metrics_packets_v1')`)
		log.Println("[migration] packets_sent/packets_recv columns added")
	}

	// Migration: add channel_hash column for fast channel queries (#762)
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'channel_hash_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding channel_hash column to transmissions...")
		db.Exec(`ALTER TABLE transmissions ADD COLUMN channel_hash TEXT DEFAULT NULL`)
		db.Exec(`CREATE INDEX IF NOT EXISTS idx_tx_channel_hash ON transmissions(channel_hash) WHERE payload_type = 5`)
		// Backfill: extract channel name for decrypted (CHAN) packets
		res, err := db.Exec(`UPDATE transmissions SET channel_hash = json_extract(decoded_json, '$.channel') WHERE payload_type = 5 AND channel_hash IS NULL AND json_extract(decoded_json, '$.type') = 'CHAN'`)
		if err == nil {
			n, _ := res.RowsAffected()
			log.Printf("[migration] Backfilled channel_hash for %d CHAN packets", n)
		}
		// Backfill: extract channelHashHex for encrypted (GRP_TXT) packets, prefixed with 'enc_'
		res, err = db.Exec(`UPDATE transmissions SET channel_hash = 'enc_' || json_extract(decoded_json, '$.channelHashHex') WHERE payload_type = 5 AND channel_hash IS NULL AND json_extract(decoded_json, '$.type') = 'GRP_TXT'`)
		if err == nil {
			n, _ := res.RowsAffected()
			log.Printf("[migration] Backfilled channel_hash for %d GRP_TXT packets", n)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('channel_hash_v1')`)
		log.Println("[migration] channel_hash column added and backfilled")
	}

	// Migration: dropped_packets table for signature validation failures (#793)
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'dropped_packets_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Creating dropped_packets table...")
		_, err := db.Exec(`
			CREATE TABLE IF NOT EXISTS dropped_packets (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				hash TEXT,
				raw_hex TEXT,
				reason TEXT NOT NULL,
				observer_id TEXT,
				observer_name TEXT,
				node_pubkey TEXT,
				node_name TEXT,
				dropped_at DATETIME DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX IF NOT EXISTS idx_dropped_observer ON dropped_packets(observer_id);
			CREATE INDEX IF NOT EXISTS idx_dropped_node ON dropped_packets(node_pubkey);
		`)
		if err != nil {
			return fmt.Errorf("dropped_packets schema: %w", err)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('dropped_packets_v1')`)
		log.Println("[migration] dropped_packets table created")
	}

	// Migration: observations.raw_hex (#881) is now owned by
	// internal/dbschema/dbschema.go (#1321). The server PRAGMA-detects
	// this column as hasObsRawHex; keeping a single canonical Apply
	// path closes the startup race where the server's detector ran
	// before this ALTER finished.

	// Migration: transmissions.scope_name (#899) is now owned by
	// internal/dbschema/dbschema.go (#1321). See above.

	// Migration: add last_packet_at column to observers (#last-packet-at)
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observers_last_packet_at_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding last_packet_at column to observers...")
		_, alterErr := db.Exec(`ALTER TABLE observers ADD COLUMN last_packet_at TEXT DEFAULT NULL`)
		if alterErr != nil && !strings.Contains(alterErr.Error(), "duplicate column") {
			return fmt.Errorf("observers last_packet_at ALTER: %w", alterErr)
		}
		// Backfill: set last_packet_at = last_seen only for observers that actually have
		// observation rows (packet_count alone is unreliable — UpsertObserver sets it to 1
		// on INSERT even for status-only observers).
		// Deliberately rowid, not idx: this runs in applySchema, before
		// dbschema.Apply rebuilds a legacy observers table with an explicit idx.
		// Within one DB the two are the same value (idx is the INTEGER PRIMARY
		// KEY, i.e. the rowid alias), and only rowid exists on a legacy table.
		res, err := db.Exec(`UPDATE observers SET last_packet_at = last_seen
			WHERE last_packet_at IS NULL
			AND rowid IN (SELECT DISTINCT observer_idx FROM observations WHERE observer_idx IS NOT NULL)`)
		if err == nil {
			n, _ := res.RowsAffected()
			log.Printf("[migration] Backfilled last_packet_at for %d observers with packets", n)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observers_last_packet_at_v1')`)
		log.Println("[migration] observers.last_packet_at column added")
	}

	// Migration: per-observer naive-clock skew tracking (#1478).
	// When the ingestor clamps a packet's envelope timestamp because the
	// observer emitted a zone-less local-time string off from UTC by >15min
	// (resolveRxTime in main.go), we record the event here so the UI can
	// surface a ⚠️ chip + banner. Decays after 24h via server-side read sweep.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'observers_clock_naive_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding clock-naive columns to observers (#1478)...")
		// Each ALTER is independent — ignore "duplicate column" so reruns are safe.
		for _, stmt := range []string{
			`ALTER TABLE observers ADD COLUMN clock_skew_seconds INTEGER DEFAULT NULL`,
			`ALTER TABLE observers ADD COLUMN clock_skew_count_24h INTEGER DEFAULT 0`,
			`ALTER TABLE observers ADD COLUMN clock_last_naive_at TEXT DEFAULT NULL`,
		} {
			if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
				return fmt.Errorf("clock_naive migration: %w", err)
			}
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('observers_clock_naive_v1')`)
		log.Println("[migration] observers.clock_naive columns added")
	}

	// Migration: backfill observations.path_json from raw_hex (#888)
	// NOTE: This runs ASYNC via BackfillPathJSONAsync() to avoid blocking MQTT startup.
	// See staging outage where ~502K rows blocked ingest for 15+ hours.

	// One-time cleanup: delete legacy packets with empty hash or empty first_seen (#994)
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'cleanup_legacy_null_hash_ts'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Cleaning up legacy packets with empty hash/timestamp...")
		db.Exec(`DELETE FROM observations WHERE transmission_id IN (SELECT id FROM transmissions WHERE hash = '' OR first_seen = '')`)
		res, err := db.Exec(`DELETE FROM transmissions WHERE hash = '' OR first_seen = ''`)
		if err == nil {
			deleted, _ := res.RowsAffected()
			log.Printf("[migration] deleted %d legacy packets with empty hash/timestamp", deleted)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('cleanup_legacy_null_hash_ts')`)
	}

	// Migration: foreign_advert column on nodes/inactive_nodes (#730)
	// Marks nodes whose ADVERT GPS lies outside the configured geofilter polygon.
	// Default 0; set to 1 by the ingestor when GeoFilter is configured and
	// PassesFilter() returns false. Allows operators to surface bridged/leaked
	// adverts without silently dropping them.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'foreign_advert_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding foreign_advert column to nodes/inactive_nodes...")
		if _, err := db.Exec(`ALTER TABLE nodes ADD COLUMN foreign_advert INTEGER DEFAULT 0`); err != nil {
			log.Printf("[migration] nodes.foreign_advert: %v (may already exist)", err)
		}
		if _, err := db.Exec(`ALTER TABLE inactive_nodes ADD COLUMN foreign_advert INTEGER DEFAULT 0`); err != nil {
			log.Printf("[migration] inactive_nodes.foreign_advert: %v (may already exist)", err)
		}
		db.Exec(`CREATE INDEX IF NOT EXISTS idx_nodes_foreign_advert ON nodes(foreign_advert) WHERE foreign_advert = 1`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('foreign_advert_v1')`)
		log.Println("[migration] foreign_advert column added")
	}

	// Migration: from_pubkey column on transmissions (#1143).
	// Replaces the unsound `decoded_json LIKE '%pubkey%'` attribution path with
	// an exact-match indexed column. Synchronously adds the column + index;
	// row-level backfill is run by the SERVER asynchronously
	// (cmd/server/from_pubkey_migration.go) so we don't block ingestor boot.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'from_pubkey_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Adding from_pubkey column + index to transmissions (#1143)...")
		if _, err := db.Exec(`ALTER TABLE transmissions ADD COLUMN from_pubkey TEXT`); err != nil {
			log.Printf("[migration] transmissions.from_pubkey: %v (may already exist)", err)
		}
		if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_transmissions_from_pubkey ON transmissions(from_pubkey)`); err != nil {
			log.Printf("[migration] idx_transmissions_from_pubkey: %v", err)
		}
		db.Exec(`INSERT INTO _migrations (name) VALUES ('from_pubkey_v1')`)
		log.Println("[migration] from_pubkey column + index added")
	}

	// Migration: nodes.default_scope (#899 Feature 3) is now owned by
	// internal/dbschema/dbschema.go (#1321). The server PRAGMA-detects
	// this column as hasDefaultScope; keeping a single canonical Apply
	// path closes the startup race that #1321 documented.

	// Migration: normalize known channel_hash values for existing rows.
	// Before this PR, config key "public" was stored as channel_hash="public".
	// After this PR, new rows use channel_hash="Public". Without backfill,
	// channel grouping queries split into two buckets across the upgrade boundary.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'channel_hash_casing_v1'")
	if row.Scan(&migDone) != nil {
		log.Println("[migration] Normalizing known channel_hash values...")
		res, err := db.Exec(`UPDATE transmissions SET channel_hash = 'Public' WHERE channel_hash = 'public' AND payload_type = 5`)
		if err != nil {
			log.Printf("[migration] ERROR: failed to normalize channel_hash: %v", err)
			return fmt.Errorf("migration channel_hash_casing_v1 UPDATE failed: %w", err)
		}
		n, _ := res.RowsAffected()
		log.Printf("[migration] Normalized %d channel_hash rows from 'public' to 'Public'", n)
		if _, err := db.Exec(`INSERT OR IGNORE INTO _migrations (name) VALUES ('channel_hash_casing_v1')`); err != nil {
			log.Printf("[migration] WARNING: failed to record migration: %v", err)
		}
		log.Println("[migration] channel_hash casing normalization complete")
	}

	// Migration: transmissions.code1/code2 — the transport codes were decoded
	// and discarded; storing them makes scope forwarding queryable per repeater.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'transport_codes_v1'")
	if row.Scan(new(int)) != nil {
		log.Println("[migration] Adding code1/code2 columns to transmissions...")
		// Each ALTER is independent — ignore "duplicate column" so reruns (and
		// the fresh-database path, where the base schema already created the
		// columns) are safe. Any other failure must stop before the guard row
		// is inserted, or prepareStatements' code1/code2 INSERT fails forever
		// on every subsequent restart with no way to retry the migration.
		for _, stmt := range []string{
			`ALTER TABLE transmissions ADD COLUMN code1 TEXT DEFAULT NULL`,
			`ALTER TABLE transmissions ADD COLUMN code2 TEXT DEFAULT NULL`,
		} {
			if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
				return fmt.Errorf("transport_codes_v1 migration: %w", err)
			}
		}
		db.Exec(`CREATE INDEX IF NOT EXISTS idx_tx_code1 ON transmissions(code1) WHERE code1 IS NOT NULL`)
		db.Exec(`INSERT INTO _migrations (name) VALUES ('transport_codes_v1')`)
		log.Println("[migration] code1/code2 columns added")
	}

	// Migration: before the upsert kept their history, nodes that came back
	// from inactive_nodes restarted first_seen and advert_count. The archived
	// row ended before the node's current row began, so its first_seen is
	// the real one and its adverts come on top.
	row = db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'node_restore_archived_history_v1'")
	if row.Scan(&migDone) != nil {
		res, err := db.Exec(`
			UPDATE nodes SET
				first_seen = (SELECT i.first_seen FROM inactive_nodes i WHERE i.public_key = nodes.public_key),
				advert_count = COALESCE(advert_count, 0) +
					COALESCE((SELECT i.advert_count FROM inactive_nodes i WHERE i.public_key = nodes.public_key), 0)
			WHERE EXISTS (
				SELECT 1 FROM inactive_nodes i WHERE i.public_key = nodes.public_key
					AND i.first_seen < nodes.first_seen AND i.last_seen <= nodes.first_seen
			)`)
		if err != nil {
			return fmt.Errorf("node_restore_archived_history_v1 migration: %w", err)
		}
		n, _ := res.RowsAffected()
		db.Exec(`INSERT INTO _migrations (name) VALUES ('node_restore_archived_history_v1')`)
		log.Printf("[migration] restored first_seen and advert_count of %d returned node(s)", n)
	}

	return nil
}

func (s *Store) prepareStatements() error {
	var err error
	s.stmtInsertAdvertEvidence, err = s.db.Prepare(insertAdvertEvidenceSQL)
	if err != nil {
		return err
	}
	s.stmtGetLegacyAdvertObservation, err = s.db.Prepare(legacyAdvertObservationSQL)
	if err != nil {
		return err
	}

	s.stmtGetTxByHash, err = s.db.Prepare("SELECT id, first_seen FROM transmissions WHERE hash = ?")
	if err != nil {
		return err
	}

	s.stmtInsertTransmission, err = s.db.Prepare(`
		INSERT INTO transmissions (raw_hex, hash, first_seen, route_type, payload_type, payload_version, decoded_json, channel_hash, scope_name, from_pubkey, last_seen, code1, code2)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}

	s.stmtUpdateTxFirstSeen, err = s.db.Prepare("UPDATE transmissions SET first_seen = ? WHERE id = ?")
	if err != nil {
		return err
	}

	// #1690: bump transmissions.last_seen to MAX(current, ?) on every
	// observation insert so cold-load can filter on effective recency.
	// This is NOT a migration — it's the steady-state writer path. The
	// one-time backfill (BackfillPathJSONAsync-shaped) runs via
	// RunAsyncMigration above; this prepared-statement UPDATE is the
	// per-row maintenance that keeps the column current after the
	// backfill completes. Recorded in _migrations under
	// "tx_last_seen_backfill_v1".
	// PREFLIGHT: async=true reason="prepared-statement row-level UPDATE BY PRIMARY KEY (transmissions.id) — single-row touch per observation, indexed by PK, constant-time at any scale. Not a migration."
	s.stmtTouchNodeLastSeen, err = s.db.Prepare(
		"UPDATE nodes SET last_seen = ? WHERE public_key = ? AND (last_seen IS NULL OR last_seen < ?)")
	if err != nil {
		return fmt.Errorf("preparing touch node last_seen: %w", err)
	}

	s.stmtBumpTxLastSeen, err = s.db.Prepare("UPDATE transmissions SET last_seen = ? WHERE id = ? AND last_seen < ?")
	if err != nil {
		return err
	}

	s.stmtInsertObservation, err = s.db.Prepare(`
		INSERT INTO observations (transmission_id, observer_idx, direction, snr, rssi, score, path_json, timestamp, raw_hex, resolved_path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(` + dbschema.ObservationDedupKey + `) DO UPDATE SET
			snr           = COALESCE(excluded.snr,           snr),
			rssi          = COALESCE(excluded.rssi,          rssi),
			score         = COALESCE(excluded.score,         score),
			raw_hex       = COALESCE(excluded.raw_hex,       raw_hex),
			resolved_path = COALESCE(excluded.resolved_path, resolved_path)
		RETURNING id
	`)
	if err != nil {
		return err
	}

	s.stmtInsertObservationRadio, err = s.db.Prepare(`
		INSERT OR REPLACE INTO observation_radios (observation_id, radio_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}

	// A node returning from inactive_nodes keeps its first_seen and
	// advert_count: the archived row is its earlier life.
	s.stmtUpsertNode, err = s.db.Prepare(`
		INSERT INTO nodes (public_key, name, role, lat, lon, last_seen, first_seen, foreign_advert, advert_count)
		VALUES (?, ?, ?, ?, ?, ?,
			MIN(?, COALESCE((SELECT first_seen FROM inactive_nodes WHERE public_key = ?1), ?7)),
			EXISTS (
				SELECT 1 FROM inactive_nodes WHERE public_key = ?1 AND foreign_advert = 1
			),
			COALESCE((SELECT advert_count FROM inactive_nodes WHERE public_key = ?1), 0))
		ON CONFLICT(public_key) DO UPDATE SET
			name = COALESCE(?, name),
			role = COALESCE(?, role),
			lat = COALESCE(?, lat),
			lon = COALESCE(?, lon),
			last_seen = MAX(MIN(COALESCE(last_seen, ''), ?), ?),
			foreign_advert = CASE WHEN excluded.foreign_advert = 1 THEN 1 ELSE nodes.foreign_advert END
	`)
	if err != nil {
		return err
	}

	s.stmtIncrementAdvertCount, err = s.db.Prepare(`
		UPDATE nodes SET advert_count = advert_count + 1 WHERE public_key = ?
	`)
	if err != nil {
		return err
	}

	// Same SET as stmtUpsertObserver's DO UPDATE, args in the same order,
	// with the id last for the WHERE. A report also reactivates an observer
	// that retention marked inactive.
	s.stmtUpdateObserver, err = s.db.Prepare(`
		UPDATE observers SET
			name = COALESCE(?, name),
			iata = COALESCE(?, iata),
			last_seen = MAX(MIN(COALESCE(last_seen, ''), ?), ?),
			packet_count = packet_count + ?,
			model = COALESCE(?, model),
			firmware = COALESCE(?, firmware),
			client_version = COALESCE(?, client_version),
			radio = COALESCE(?, radio),
			battery_mv = COALESCE(?, battery_mv),
			uptime_secs = COALESCE(?, uptime_secs),
			noise_floor = COALESCE(?, noise_floor),
			can_relay = COALESCE(?, can_relay),
			can_relay_seen = CASE WHEN ? IS NULL THEN can_relay_seen ELSE 1 END,
			role = COALESCE(?, role),
			inactive = 0
		WHERE id = ?
	`)
	if err != nil {
		return err
	}

	s.stmtUpsertObserver, err = s.db.Prepare(`
		INSERT INTO observers (id, name, iata, last_seen, first_seen, packet_count, model, firmware, client_version, radio, battery_mv, uptime_secs, noise_floor, can_relay, can_relay_seen, role)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(?, 1), CASE WHEN ? IS NULL THEN 0 ELSE 1 END, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = COALESCE(?, name),
			iata = COALESCE(?, iata),
			last_seen = MAX(MIN(COALESCE(last_seen, ''), ?), ?),
			packet_count = packet_count + ?,
			model = COALESCE(?, model),
			firmware = COALESCE(?, firmware),
			client_version = COALESCE(?, client_version),
			radio = COALESCE(?, radio),
			battery_mv = COALESCE(?, battery_mv),
			uptime_secs = COALESCE(?, uptime_secs),
			noise_floor = COALESCE(?, noise_floor),
			can_relay = COALESCE(?, can_relay),
			can_relay_seen = CASE WHEN ? IS NULL THEN can_relay_seen ELSE 1 END,
			role = COALESCE(?, role),
			inactive = 0
	`)
	if err != nil {
		return err
	}

	s.stmtGetObserverIdx, err = s.db.Prepare("SELECT idx FROM observers WHERE id = ?")
	if err != nil {
		return err
	}

	// Args: ingestNow, rxTime, ingestNow, rxTime, idx
	// MIN(existing, ingestNow) clamps any future value already in the DB before
	// taking MAX with rxTime, so the guard never locks in a past bug's stale future.
	s.stmtUpdateObserverLastSeen, err = s.db.Prepare(`
		UPDATE observers SET
			last_seen      = MAX(MIN(COALESCE(last_seen, ''), ?), ?),
			last_packet_at = MAX(MIN(COALESCE(last_packet_at, ''), ?), ?)
		WHERE idx = ?`)
	if err != nil {
		return err
	}

	s.stmtUpdateNodeTelemetry, err = s.db.Prepare(`
		UPDATE nodes SET
			battery_mv = COALESCE(?, battery_mv),
			temperature_c = COALESCE(?, temperature_c)
		WHERE public_key = ?
	`)
	if err != nil {
		return err
	}

	s.stmtUpsertMetrics, err = s.db.Prepare(`
		INSERT OR REPLACE INTO observer_metrics (observer_id, timestamp, noise_floor, tx_air_secs, rx_air_secs, recv_errors, battery_mv, packets_sent, packets_recv)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}

	return nil
}

// InsertTransmission inserts a decoded packet into transmissions + observations.
// Returns true if a new transmission was created (not a duplicate hash).
func (s *Store) InsertTransmission(data *PacketData) (bool, error) {
	hash := data.Hash
	if hash == "" {
		return false, nil
	}

	// Everything that needs neither the store nor the current time is done
	// before writerMu is taken, so the lock covers little more than SQL.
	//
	// Resolve hop prefixes to full pubkeys for `observations.resolved_path`
	// (#1547): only hops that certainly name one node (resolveCertainPath).
	// A TRACE route may revisit a node (#2520). Empty resolved JSON → NULL
	// via nilIfEmpty.
	hops := parsePathArray(data.PathJSON)
	prefixIdx := s.prefixIdx.load()
	resolvedJSON := ""
	if !s.compactStorage {
		resolvedJSON = marshalResolvedPath(resolveCertainPath(
			hops,
			data.FromPubkey,
			prefixIdx,
			&s.pathTrust,
			byte(data.PayloadType),
		))
	}
	// #1598: refresh last_seen from flood relay activity, not just ADVERTs.
	// #2329: only a unique prefix proves which node transmitted. Liveness
	// takes one of any length, pathTrust limits mapping evidence only,
	// with the same prefix snapshot as the stored path.
	var relays []string
	if pathHopsTransmitted(data) {
		relays = resolvedPubkeys(resolvePath(hops, prefixIdx))
	}
	snr, rssi := lora.NormalizeSignal(data.SNR, data.RSSI)

	// Wait/hold instrumentation (#1340). Gate the whole write under
	// writerMu so concurrent mqtt_handler inserts queue behind any
	// other writer (vacuum, prune, neighbor-builder) and the wait is
	// Go-visible.
	mqttWaitStart := time.Now()
	writerMu.Lock()
	mqttWait := time.Since(mqttWaitStart)
	mqttHoldStart := time.Now()
	defer func() {
		mqttHold := time.Since(mqttHoldStart)
		writerMu.Unlock()
		recordWriterTiming("mqtt_handler", mqttWait, mqttHold, "InsertTransmission")
	}()

	rxTime := data.Timestamp
	ingestNow := time.Now().UTC().Format(time.RFC3339)
	if rxTime == "" {
		rxTime = ingestNow
	}

	epochTs := epochSecondsForLastSeen(rxTime)

	// One transaction per packet. Each statement used to commit on its own,
	// and with synchronous=FULL every commit is an fsync. A statement that
	// fails undoes only itself, so the non-fatal errors below still leave the
	// rest of the packet stored.
	tx, err := s.db.Begin()
	if err != nil {
		s.Stats.WriteErrors.Add(1)
		return false, fmt.Errorf("begin packet transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	// Record every copy, so the clean one is known when a shifted copy
	// arrives (#2569); a shifted copy's hops are payload bytes.
	shifted := s.shiftedCopyLocked(data, rxTime)

	var txID int64
	isNew := false

	// Check for existing transmission
	var existingID int64
	var existingFirstSeen string
	err = tx.Stmt(s.stmtGetTxByHash).QueryRow(hash).Scan(&existingID, &existingFirstSeen)
	if err == nil {
		// Existing transmission
		txID = existingID
		if rxTime < existingFirstSeen {
			_, _ = tx.Stmt(s.stmtUpdateTxFirstSeen).Exec(rxTime, txID)
		}
	} else {
		// New transmission
		isNew = true
		result, err := tx.Stmt(s.stmtInsertTransmission).Exec(
			data.RawHex, hash, rxTime,
			data.RouteType, data.PayloadType, data.PayloadVersion,
			data.DecodedJSON, nilIfEmpty(data.ChannelHash),
			scopeNameForDB(data),
			nilIfEmpty(data.FromPubkey),
			epochTs,
			nilIfEmpty(data.Code1),
			nilIfEmpty(data.Code2),
		)
		if err != nil {
			s.Stats.WriteErrors.Add(1)
			return false, fmt.Errorf("insert transmission: %w", err)
		}
		txID, _ = result.LastInsertId()
		s.Stats.TransmissionsInserted.Add(1)
	}

	if !isNew {
		s.Stats.DuplicateTransmissions.Add(1)
	}
	// Capture route evidence BEFORE the observation conflict update can erase
	// a different route. Duplicate evidence is a read-only indexed probe.
	// Analytics failures must not drop core observations or liveness updates;
	// known evidence is a lower bound when an evidence read/write fails.
	if data.PayloadType == 4 {
		if bit := packetpath.AdvertRouteEvidence(data.RawHex); bit != 0 {
			if _, err := tx.Stmt(s.stmtInsertAdvertEvidence).Exec(txID, bit, txID, bit); err != nil {
				s.Stats.WriteErrors.Add(1)
				log.Printf("[db] record advert route evidence (non-fatal): %v", err)
			}
		}
	}

	// Resolve observer_idx and update last_seen
	var observerIdx *int64
	if data.ObserverID != "" {
		var idx int64
		err := tx.Stmt(s.stmtGetObserverIdx).QueryRow(data.ObserverID).Scan(&idx)
		if err == nil {
			observerIdx = &idx
			// observer.last_seen and last_packet_at answer "when did the analyzer
			// last hear from this observer" — both are ingest-time questions.
			// Per-packet rxTime is stored separately on observations/transmissions
			// using envelope time (see InsertTransmission above). See #1465.
			_, _ = tx.Stmt(s.stmtUpdateObserverLastSeen).Exec(ingestNow, ingestNow, ingestNow, ingestNow, idx)
		}
	}

	// Until backfill commits this observation's evidence, preserve its old
	// frame before UPSERT can destroy it. writerMu also guards checkpoints.
	// Run even for malformed incoming raw: the surviving old frame is valid
	// evidence independently of whether the new frame contributes a bit.
	if !isNew && data.PayloadType == 4 && observerIdx != nil && data.RawHex != "" {
		if err := s.preserveLegacyAdvertObservation(tx, txID, *observerIdx, data.PathJSON, data.Direction); err != nil {
			s.Stats.WriteErrors.Add(1)
			log.Printf("[db] preserve legacy advert evidence (non-fatal): %v", err)
		}
	}

	obsRawHex := data.RawHex
	if s.compactStorage {
		obsRawHex = compactFrame(tx, txID, isNew, data.RawHex)
	}

	// Insert observation.
	//
	// RETURNING id: the upsert's DO UPDATE runs on every conflict, so the row
	// id comes back for a new and for an existing observation alike (#1869).
	var obsID int64
	err = tx.Stmt(s.stmtInsertObservation).QueryRow(
		txID, observerIdx, data.Direction,
		snr, rssi, data.Score,
		data.PathJSON, epochTs, nilIfEmpty(obsRawHex),
		nilIfEmpty(resolvedJSON),
	).Scan(&obsID)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
		log.Printf("[db] observation insert (non-fatal): %v", err)
	} else {
		s.Stats.ObservationsInserted.Add(1)
		s.recordObservationRadio(tx, obsID, data.RxRadioID)
		if !shifted {
			s.touchRelayNodesLocked(tx, relays, rxTime)
		}
		// #1690: bump transmissions.last_seen so cold-load can filter on
		// effective recency. Conditional `last_seen < ?` so we never go
		// backwards on out-of-order ingest. A new row was inserted with it.
		if !isNew {
			if _, err := tx.Stmt(s.stmtBumpTxLastSeen).Exec(epochTs, txID, epochTs); err != nil {
				log.Printf("[db] tx last_seen bump (non-fatal): %v", err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		s.Stats.WriteErrors.Add(1)
		clear(s.relayTouched) // its touches were not stored
		return false, fmt.Errorf("commit packet: %w", err)
	}
	s.Stats.WALCommits.Add(1)

	return isNew, nil
}

// compactFrame returns the marked form of an observation's frame to store with
// db.compactStorage: marked header and path only when the frame has payload
// bytes that the transmission's own frame restores exactly, else the whole
// frame unmarked (preserving genuinely truncated frames).
func compactFrame(tx *sql.Tx, txID int64, isNew bool, rawHex string) string {
	if isNew {
		return packetpath.CompactFrameHex(rawHex, rawHex)
	}
	if n := packetpath.HeaderPrefixLen(rawHex); n == 0 || n >= len(rawHex) {
		return rawHex
	}
	var packetRawHex string
	if err := tx.QueryRow(`SELECT raw_hex FROM transmissions WHERE id = ?`, txID).Scan(&packetRawHex); err != nil {
		return rawHex
	}
	return packetpath.CompactFrameHex(rawHex, packetRawHex)
}

// UpsertNode inserts or updates a node.
func (s *Store) UpsertNode(pubKey, name, role string, lat, lon *float64, lastSeen string) error {
	ingestNow := time.Now().UTC().Format(time.RFC3339)
	now := lastSeen
	if now == "" {
		now = ingestNow
	}
	_, err := s.stmtUpsertNode.Exec(
		pubKey, name, role, lat, lon, now, now,
		name, role, lat, lon, ingestNow, now,
	)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
	} else {
		s.Stats.NodeUpserts.Add(1)
	}
	return err
}

// IncrementAdvertCount increments advert_count for a node by public key.
func (s *Store) IncrementAdvertCount(pubKey string) error {
	_, err := s.stmtIncrementAdvertCount.Exec(pubKey)
	return err
}

// MarkNodeForeign sets foreign_advert=1 on the node row identified by pubKey.
// Used when an ADVERT arrives whose GPS lies outside the configured geofilter
// polygon (#730). Idempotent — safe to call repeatedly. No-op if pubKey is
// empty.
func (s *Store) MarkNodeForeign(pubKey string) error {
	if pubKey == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE nodes SET foreign_advert = 1 WHERE public_key = ?`, pubKey)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
	}
	return err
}

// UpdateNodeTelemetry updates battery and temperature for a node.
func (s *Store) UpdateNodeTelemetry(pubKey string, batteryMv *int, temperatureC *float64) error {
	var bv, tc interface{}
	if batteryMv != nil {
		bv = *batteryMv
	}
	if temperatureC != nil {
		tc = *temperatureC
	}
	_, err := s.stmtUpdateNodeTelemetry.Exec(bv, tc, pubKey)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
	}
	return err
}

// ObserverMeta holds optional observer hardware metadata.
type ObserverMeta struct {
	Model         *string  // e.g., L1
	Firmware      *string  // firmware version string
	ClientVersion *string  // client app version string
	Radio         *string  // radio chipset/platform string
	BatteryMv     *int     // millivolts, always integer
	UptimeSecs    *int64   // seconds, always integer
	NoiseFloor    *float64 // dBm, may have decimals
	TxAirSecs     *int     // cumulative TX seconds since boot
	RxAirSecs     *int     // cumulative RX seconds since boot
	RecvErrors    *int     // cumulative CRC/decode failures since boot
	PacketsSent   *int     // cumulative packets sent since boot
	PacketsRecv   *int     // cumulative packets received since boot
	// CanRelay reflects the firmware 1.16 /status `repeat` flag (#1290).
	// nil means the firmware did not send the field — caller must
	// preserve the existing observers.can_relay value (default 1).
	// true → relay-capable (`repeat:on`); false → listener-only
	// (`repeat:off`), which causes the server-side disambiguator to
	// exclude this observer's pubkey from path-hop candidate sets.
	CanRelay *bool
	// Role is the firmware role from the /status field `role` (#2733), as
	// sent; nil when absent. Not evidence of relaying: that is CanRelay.
	Role *string
}

// UpsertObserver inserts or updates an observer using the current wall-clock
// time as last_seen, counting one packet. The MQTT packet handler uses
// UpsertObserverAt, the live status handler UpsertObserverStatusAt.
func (s *Store) UpsertObserver(id, name, iata string, meta *ObserverMeta) error {
	return s.UpsertObserverAt(id, name, iata, meta, time.Now().UTC().Format(time.RFC3339))
}

// UpsertObserverAt inserts or updates an observer with an explicit lastSeen
// timestamp (typically the observer receive-time from the MQTT envelope). The
// SQL uses MAX so last_seen never moves backwards — a retained or replayed
// message whose rxTime pre-dates the existing last_seen is a no-op for that
// field, preventing offline observers from flashing as Online on reconnect.
//
// It counts one packet: packet_count is "Total Packets" on the observer
// page. A status message goes through UpsertObserverStatusAt instead.
func (s *Store) UpsertObserverAt(id, name, iata string, meta *ObserverMeta, lastSeen string) error {
	return s.upsertObserverAt(id, name, iata, meta, lastSeen, 1)
}

// UpsertObserverStatusAt is UpsertObserverAt for a live status message: a
// sign of life that is not a packet, so packet_count is left alone.
func (s *Store) UpsertObserverStatusAt(id, name, iata string, meta *ObserverMeta, lastSeen string) error {
	return s.upsertObserverAt(id, name, iata, meta, lastSeen, 0)
}

func (s *Store) upsertObserverAt(id, name, iata string, meta *ObserverMeta, lastSeen string, packets int) error {
	ingestNow := time.Now().UTC().Format(time.RFC3339)
	if lastSeen == "" {
		lastSeen = ingestNow
	}
	normalizedIATA := strings.TrimSpace(strings.ToUpper(iata))

	u := observerUpsert{id: id, name: name, iata: normalizedIATA, lastSeen: lastSeen, ingestNow: ingestNow, packets: packets}
	u.model, u.firmware, u.clientVersion, u.radio, u.batteryMv, u.uptimeSecs, u.noiseFloor, u.canRelay, u.role = observerMetaColumns(meta)

	if err := s.upsertObserver(u); err != nil {
		s.Stats.WriteErrors.Add(1)
		return err
	}
	s.Stats.ObserverUpserts.Add(1)
	return nil
}

// observerUpsert is one UpsertObserverAt write, shared by its UPDATE fast path
// and its INSERT fallback.
type observerUpsert struct {
	id, name, iata, lastSeen, ingestNow string
	packets                             int // added to packet_count

	model, firmware, clientVersion, radio, batteryMv, uptimeSecs, noiseFloor, canRelay, role interface{}
}

// upsertObserver writes u with an UPDATE, and INSERTs only when no row has
// that id. observers.idx is AUTOINCREMENT, and SQLite advances
// sqlite_sequence for every INSERT it attempts, even one ON CONFLICT turns
// into an update: as a plain upsert this would write the sequence page again
// for every ingested packet. The fallback keeps its ON CONFLICT, so a row
// created between the two statements is updated, not an error.
func (s *Store) upsertObserver(u observerUpsert) error {
	updated, err := s.updateObserver(u)
	if err != nil || updated {
		return err
	}
	return s.insertObserver(u)
}

// updateObserver applies u to an existing row and reports whether there was
// one.
func (s *Store) updateObserver(u observerUpsert) (bool, error) {
	res, err := s.stmtUpdateObserver.Exec(
		u.name, u.iata, u.ingestNow, u.lastSeen, u.packets, u.model, u.firmware, u.clientVersion, u.radio, u.batteryMv, u.uptimeSecs, u.noiseFloor, u.canRelay, u.canRelay, u.role,
		u.id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// insertObserver is the INSERT ... ON CONFLICT DO UPDATE fallback.
func (s *Store) insertObserver(u observerUpsert) error {
	_, err := s.stmtUpsertObserver.Exec(
		u.id, u.name, u.iata, u.lastSeen, u.lastSeen, u.packets, u.model, u.firmware, u.clientVersion, u.radio, u.batteryMv, u.uptimeSecs, u.noiseFloor, u.canRelay, u.canRelay, u.role,
		u.name, u.iata, u.ingestNow, u.lastSeen, u.packets, u.model, u.firmware, u.clientVersion, u.radio, u.batteryMv, u.uptimeSecs, u.noiseFloor, u.canRelay, u.canRelay, u.role,
	)
	return err
}

// UpsertObserverRetained applies the metadata from a RETAINED status message
// without treating it as a sign of life. The broker replays retained messages
// on every subscribe, so an ingestor restart would otherwise stamp last_seen
// with the restart time for every observer that ever published one — making
// dead observers permanently un-ageable by RemoveStaleObservers, and undoing
// any inactive flag it did manage to set.
//
// Deliberately narrower than UpsertObserverAt: it updates metadata columns on
// an existing row only. It does not advance last_seen, does not clear
// inactive, does not bump packet_count, and does not INSERT — a retained-only
// observer the analyzer has never heard from live describes a past that may be
// months old and does not belong in the list. A live message from the same
// observer arrives moments later and creates the row through the normal path.
func (s *Store) UpsertObserverRetained(id, name, iata string, meta *ObserverMeta) error {
	normalizedIATA := strings.TrimSpace(strings.ToUpper(iata))
	model, firmware, clientVersion, radio, batteryMv, uptimeSecs, noiseFloor, canRelay, role := observerMetaColumns(meta)

	_, err := s.db.Exec(`
		UPDATE observers SET
			name = COALESCE(?, name),
			iata = COALESCE(?, iata),
			model = COALESCE(?, model),
			firmware = COALESCE(?, firmware),
			client_version = COALESCE(?, client_version),
			radio = COALESCE(?, radio),
			battery_mv = COALESCE(?, battery_mv),
			uptime_secs = COALESCE(?, uptime_secs),
			noise_floor = COALESCE(?, noise_floor),
			can_relay = COALESCE(?, can_relay),
			can_relay_seen = CASE WHEN ? IS NULL THEN can_relay_seen ELSE 1 END,
			role = COALESCE(?, role)
		WHERE id = ?`,
		name, normalizedIATA, model, firmware, clientVersion, radio,
		batteryMv, uptimeSecs, noiseFloor, canRelay, canRelay, role, id,
	)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
		return err
	}
	return nil
}

// observerMetaColumns flattens an *ObserverMeta into the driver args the
// observer upserts bind. A nil field stays nil so the COALESCE in the SQL
// leaves the existing column untouched (#1290).
func observerMetaColumns(meta *ObserverMeta) (model, firmware, clientVersion, radio, batteryMv, uptimeSecs, noiseFloor, canRelay, role interface{}) {
	if meta != nil {
		if meta.Model != nil {
			model = *meta.Model
		}
		if meta.Role != nil {
			role = *meta.Role
		}
		if meta.Firmware != nil {
			firmware = *meta.Firmware
		}
		if meta.ClientVersion != nil {
			clientVersion = *meta.ClientVersion
		}
		if meta.Radio != nil {
			radio = *meta.Radio
		}
		if meta.BatteryMv != nil {
			batteryMv = *meta.BatteryMv
		}
		if meta.UptimeSecs != nil {
			uptimeSecs = *meta.UptimeSecs
		}
		if meta.NoiseFloor != nil {
			noiseFloor = *meta.NoiseFloor
		}
		// Issue #1290: nil → leave DB column unchanged (COALESCE in
		// the prepared stmt); 0/1 written when firmware provided
		// the `repeat` field. INSERT branch defaults to 1 via the
		// COALESCE in the VALUES clause.
		if meta.CanRelay != nil {
			if *meta.CanRelay {
				canRelay = 1
			} else {
				canRelay = 0
			}
		}
	}
	return model, firmware, clientVersion, radio, batteryMv, uptimeSecs, noiseFloor, canRelay, role
}

// Close checkpoints the WAL and closes the database.
func (s *Store) Close() error {
	// Long resumable backfills must not hold shutdown hostage; they pick up
	// from their stored progress on the next boot.
	if s.hopBackfillCancel != nil {
		s.hopBackfillCancel()
	}
	s.backfillWg.Wait()
	if s.readDB != nil {
		s.readDB.Close() // an open reader would keep the WAL from being emptied
	}
	s.checkpoint("TRUNCATE")
	return s.db.Close()
}

// RoundToInterval rounds a time to the nearest sample interval boundary.
func RoundToInterval(t time.Time, intervalSec int) time.Time {
	if intervalSec <= 0 {
		intervalSec = 300
	}
	epoch := t.Unix()
	half := int64(intervalSec) / 2
	rounded := ((epoch + half) / int64(intervalSec)) * int64(intervalSec)
	return time.Unix(rounded, 0).UTC()
}

// MetricsData holds the fields to insert into observer_metrics.
type MetricsData struct {
	ObserverID  string
	NoiseFloor  *float64
	TxAirSecs   *int
	RxAirSecs   *int
	RecvErrors  *int
	BatteryMv   *int
	PacketsSent *int
	PacketsRecv *int
}

// InsertMetrics inserts a metrics sample for an observer using ingestor wall clock.
func (s *Store) InsertMetrics(data *MetricsData) error {
	ts := RoundToInterval(time.Now().UTC(), s.sampleIntervalSec)
	tsStr := ts.Format(time.RFC3339)

	var nf, txAir, rxAir, recvErr, batt, pktSent, pktRecv interface{}
	if data.NoiseFloor != nil {
		nf = *data.NoiseFloor
	}
	if data.TxAirSecs != nil {
		txAir = *data.TxAirSecs
	}
	if data.RxAirSecs != nil {
		rxAir = *data.RxAirSecs
	}
	if data.RecvErrors != nil {
		recvErr = *data.RecvErrors
	}
	if data.BatteryMv != nil {
		batt = *data.BatteryMv
	}
	if data.PacketsSent != nil {
		pktSent = *data.PacketsSent
	}
	if data.PacketsRecv != nil {
		pktRecv = *data.PacketsRecv
	}

	_, err := s.stmtUpsertMetrics.Exec(data.ObserverID, tsStr, nf, txAir, rxAir, recvErr, batt, pktSent, pktRecv)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
		return fmt.Errorf("insert metrics: %w", err)
	}
	return nil
}

// PruneOldMetrics deletes observer_metrics rows older than retentionDays.
func (s *Store) PruneOldMetrics(retentionDays int) (int64, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	// Tagged for /api/perf writer-lock visibility (#1340).
	result, err := s.instrumentedExec("prune_metrics", `DELETE FROM observer_metrics WHERE timestamp < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune metrics: %w", err)
	}
	n, _ := result.RowsAffected()
	if n > 0 {
		log.Printf("[metrics] Pruned %d rows older than %d days", n, retentionDays)
	}
	return n, nil
}

// CheckAutoVacuum inspects the current auto_vacuum mode and logs a warning
// if not INCREMENTAL. Performs opt-in full VACUUM if db.vacuumOnStartup is set (#919).
func (s *Store) CheckAutoVacuum(cfg *Config) {
	var autoVacuum int
	if err := s.db.QueryRow("PRAGMA auto_vacuum").Scan(&autoVacuum); err != nil {
		log.Printf("[db] warning: could not read auto_vacuum: %v", err)
		return
	}

	if autoVacuum == 2 {
		log.Printf("[db] auto_vacuum=INCREMENTAL")
		return
	}

	modes := map[int]string{0: "NONE", 1: "FULL", 2: "INCREMENTAL"}
	mode := modes[autoVacuum]
	if mode == "" {
		mode = fmt.Sprintf("UNKNOWN(%d)", autoVacuum)
	}

	log.Printf("[db] auto_vacuum=%s — DB needs one-time VACUUM to enable incremental auto-vacuum. "+
		"Set db.vacuumOnStartup: true in config to migrate (will block startup for several minutes on large DBs). "+
		"See https://github.com/Kpa-clawbot/CoreScope/issues/919", mode)

	if cfg.DB != nil && cfg.DB.VacuumOnStartup {
		// WARNING: Full VACUUM creates a temporary copy of the entire DB file.
		// Requires ~2× the DB file size in free disk space or it will fail.
		log.Printf("[db] vacuumOnStartup=true — starting one-time full VACUUM (ensure 2x DB size free disk space)...")
		start := time.Now()

		if _, err := s.instrumentedExec("vacuum", "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
			log.Printf("[db] VACUUM failed: could not set auto_vacuum: %v", err)
			return
		}
		if _, err := s.instrumentedExec("vacuum", "VACUUM"); err != nil {
			log.Printf("[db] VACUUM failed: %v", err)
			return
		}

		elapsed := time.Since(start)
		log.Printf("[db] VACUUM complete in %v — auto_vacuum is now INCREMENTAL", elapsed.Round(time.Millisecond))
	}
}

// RunIncrementalVacuum returns free pages to the OS (#919).
// Safe to call on auto_vacuum=NONE databases (noop).
func (s *Store) RunIncrementalVacuum(pages int) {
	// Tagged for /api/perf writer-lock visibility (#1340).
	if _, err := s.instrumentedExec("vacuum", fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages)); err != nil {
		log.Printf("[vacuum] incremental_vacuum error: %v", err)
	}
}

// RefreshPlannerStats rebuilds the query planner's cardinality statistics
// (#2058).
//
// Without a sqlite_stat1 table the planner works from built-in guesses, and on
// the channel queries it guesses wrong: it drives from the plain
// idx_transmissions_payload_type rather than idx_tx_channel_hash, the partial
// index (WHERE payload_type = 5) this schema already carries for that exact
// filter.
//
// Measured on the 9.4 GB staging database (1,250,489 transmissions, 14,169,329
// observations), region-filtered GetChannels, counting page-cache misses
// because wall time there is dominated by the OS page cache (56.7s cold, 0.80s
// warm, for the same query and plan):
//
//	analysis_limit   ANALYZE    driving index                     page misses
//	none (no stats)  -          idx_transmissions_payload_type     143,442
//	400              171ms      idx_transmissions_payload_type     143,449
//	1000             171ms      idx_transmissions_payload_type     143,450
//	10000            2.0s*      idx_tx_channel_hash                107,429
//	0 (unbounded)    242.9s     idx_tx_channel_hash                107,429
//
// (*) Every ANALYZE duration in that table was timed on a warm page cache, one
// after another. The same statement at limit 10000 took 3m43.9s cold, on a
// freshly started container. See EnsurePlannerStats.
//
// So 10000 buys the whole plan change, and the four-minute unbounded ANALYZE
// buys nothing beyond it. 400, the value SQLite's documentation offers for the
// bounded form, changes nothing at all on this data: it samples too few rows to
// separate the 126,336-row partial index from the 920,700-row plain one.
//
// ANALYZE, not PRAGMA optimize. Measured on the same database: optimize is a
// no-op here, because it only analyzes tables that the calling connection has
// itself queried during the session, and a maintenance call has queried none.
// PRAGMA optimize(0x03) returned no statements and sqlite_stat1 was not
// created.
//
// Note that analysis_limit=0 means *no* limit to SQLite, not "use a default".
// Config.AnalysisLimit maps an unset config to 10000 for that reason, and a
// negative value here disables the refresh.
//
// Returns whether the statistics were refreshed. This function owns its
// logging; callers need add nothing.
func (s *Store) RefreshPlannerStats(analysisLimit int) bool {
	if analysisLimit < 0 {
		return false
	}
	first := !s.hasPlannerStats()
	start := time.Now()
	// Tagged for /api/perf writer-lock visibility (#1340).
	if _, err := s.instrumentedExec("analyze", fmt.Sprintf("PRAGMA analysis_limit=%d", analysisLimit)); err != nil {
		log.Printf("[analyze] could not set analysis_limit: %v", err)
		return false
	}
	if _, err := s.instrumentedExec("analyze", "ANALYZE"); err != nil {
		log.Printf("[analyze] ANALYZE failed: %v", err)
		return false
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	s.recordPlannerStatsRefresh(time.Now())
	if first {
		log.Printf("[analyze] planner statistics built in %v (analysis_limit=%d, first run against this database)", elapsed, analysisLimit)
	} else {
		log.Printf("[analyze] planner statistics refreshed in %v (analysis_limit=%d)", elapsed, analysisLimit)
	}
	return true
}

// EnsurePlannerStats builds planner statistics when the database has none, and
// reports whether it did (#2058).
//
// This exists to close the window the startup stagger opens. The refresh ticker
// waits 2 minutes before its first run, and a query arriving in that window
// against a database with no statistics at all gets the plan measured in
// RefreshPlannerStats above: 143,442 pages read, which timed at 56.7s cold on
// the 9.4 GB staging file.
//
// It fires once per database, not once per restart. sqlite_stat1 is an ordinary
// table, so once written it stays in the file and a fresh read-only connection
// reads it back (verified across connection close, and through a mode=ro
// handle). Every later start therefore costs one query against sqlite_master and
// leaves the work to the ticker.
//
// The trade is a one-time ANALYZE early in startup, and it is not cheap on a
// cold page cache. Observed on staging at 9.4 GB: 3m43.9s, against the 2.0s the
// same statement takes warm. For those 3m44s it holds the store's single write
// connection (SetMaxOpenConns(1), db.go:142), so ingest stalls and buffers: the
// observations table took zero rows for four minutes and then 1027 in the minute
// the ANALYZE finished, against about 130 a minute either side, with nothing
// dropped. Hence the warning below, so an operator watching a first deploy can
// tell this apart from a hang.
//
// That cost belongs to the first ANALYZE, not to running it here. The daily
// refresh would otherwise pay exactly the same 3m44s two minutes later; this
// moves it earlier, where it overlaps the startup burst the ingest buffer is
// already sized for. It also records the refresh time, so the daily refresh
// then waits 24 hours (#2146).
func (s *Store) EnsurePlannerStats(analysisLimit int) bool {
	if s.hasPlannerStats() {
		return false
	}
	log.Printf("[analyze] this database has no planner statistics; building them now. " +
		"ANALYZE holds the single write connection until it finishes (3m43.9s measured on 9.4 GB, cold), " +
		"so ingest will buffer and catch up. Once per database, not once per restart.")
	return s.RefreshPlannerStats(analysisLimit)
}

// plannerStatsInterval is how often the planner statistics are refreshed, and
// plannerStatsStagger how long after startup the first refresh waits at least.
const (
	plannerStatsInterval = 24 * time.Hour
	plannerStatsStagger  = 2 * time.Minute
)

// nextPlannerStatsRefresh returns how long to wait before the next refresh,
// given when the previous one succeeded (zero if never): until it is
// plannerStatsInterval old, but at least plannerStatsStagger and at most
// plannerStatsInterval.
//
// Before #2146 the first refresh ran plannerStatsStagger after every start.
// On a cold page cache that ANALYZE took 6 to 9 minutes on a 10-11 GB
// database, holding the single write connection, so each restart stalled
// ingest that long for statistics that were hours old at most.
func nextPlannerStatsRefresh(last, now time.Time) time.Duration {
	if last.IsZero() {
		return plannerStatsStagger
	}
	d := last.Add(plannerStatsInterval).Sub(now)
	if d < plannerStatsStagger {
		return plannerStatsStagger
	}
	if d > plannerStatsInterval {
		return plannerStatsInterval
	}
	return d
}

// plannerStatsStampPath is the file next to the database that records when
// the planner statistics were last refreshed.
func (s *Store) plannerStatsStampPath() string {
	return s.path + ".planner-stats-refreshed"
}

// lastPlannerStatsRefresh returns when RefreshPlannerStats last succeeded on
// this database, or the zero time when that is not known: the later of the
// time this process remembers and the time recorded in the file.
func (s *Store) lastPlannerStatsRefresh() time.Time {
	var last time.Time
	if ns := s.plannerStatsAt.Load(); ns != 0 {
		last = time.Unix(0, ns)
	}
	b, err := os.ReadFile(s.plannerStatsStampPath())
	if err != nil {
		return last
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil || t.Before(last) {
		return last
	}
	return t
}

// recordPlannerStatsRefresh remembers when the statistics were refreshed and
// writes it next to the database for the next start. If the write fails, this
// process still waits the full interval; only the first refresh after the
// next restart comes early.
func (s *Store) recordPlannerStatsRefresh(at time.Time) {
	s.plannerStatsAt.Store(at.UnixNano())
	tmp := s.plannerStatsStampPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(at.UTC().Format(time.RFC3339)), 0o644); err != nil {
		log.Printf("[analyze] could not record the refresh time: %v", err)
		return
	}
	if err := os.Rename(tmp, s.plannerStatsStampPath()); err != nil {
		log.Printf("[analyze] could not record the refresh time: %v", err)
	}
}

// hasPlannerStats reports whether ANALYZE has ever run against this database.
// A query error reads as "no stats", which is the safe direction for both
// callers: it costs the log line a wrong word, and costs EnsurePlannerStats one
// ANALYZE that was not needed, rather than skipping one that was.
func (s *Store) hasPlannerStats() bool {
	var n int
	if err := s.db.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='sqlite_stat1'`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// Checkpoint copies the WAL into the database without waiting for readers
// (PASSIVE mode) and returns the number of frames copied. TRUNCATE, which it
// used to run, waits for every reader for up to the busy timeout and occupies
// the only write connection while it does; a server that is loading its packet
// store always has one. The file does not shrink here: once no reader needs
// the WAL, the next write starts it over and cuts it to journalSizeLimit.
func (s *Store) Checkpoint() int {
	return s.checkpoint("PASSIVE")
}

// checkpoint runs a WAL checkpoint in the given mode under writerMu, so its
// cost shows up in the writer statistics (#1340).
func (s *Store) checkpoint(mode string) int {
	query := "PRAGMA wal_checkpoint(" + mode + ")"
	waitStart := time.Now()
	writerMu.Lock()
	wait := time.Since(waitStart)
	holdStart := time.Now()
	var busy, walFrames, checkpointed int
	err := s.db.QueryRow(query).Scan(&busy, &walFrames, &checkpointed)
	hold := time.Since(holdStart)
	writerMu.Unlock()
	recordWriterTiming("checkpoint", wait, hold, query)
	if err != nil {
		log.Printf("[db] WAL checkpoint error: %v", err)
		return 0
	}
	if walFrames > 0 {
		log.Printf("[db] WAL checkpoint (%s): %d/%d frames checkpointed (blocked=%v)", mode, checkpointed, walFrames, busy != 0)
	}
	return checkpointed
}

// BackfillPathJSONAsync launches the path_json backfill in a background goroutine.
// It processes observations with NULL/empty path_json that have raw_hex available,
// decoding hop paths and updating the column. Safe to run concurrently with ingest
// because new observations get path_json at write time; this only touches NULL rows.
// Idempotent: skips if migration already recorded.
func (s *Store) BackfillPathJSONAsync() {
	s.backfillWg.Add(1)
	go func() {
		defer s.backfillWg.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[backfill] path_json async panic recovered: %v", r)
			}
		}()

		var migDone int
		row := s.db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'backfill_path_json_from_raw_hex_v1'")
		if row.Scan(&migDone) == nil {
			return // already done
		}

		log.Println("[backfill] Starting async path_json backfill from raw_hex...")
		updated := 0
		errored := false
		const batchSize = 1000
		batchNum := 0
		for {
			rows, err := s.db.Query(`
				SELECT o.id, o.raw_hex
				FROM observations o
				JOIN transmissions t ON o.transmission_id = t.id
				WHERE o.raw_hex IS NOT NULL AND o.raw_hex != ''
				-- NB: '[]' is the "already attempted, no hops" sentinel; excluded
				-- to prevent the infinite re-UPDATE loop fixed in #1119.
				AND (o.path_json IS NULL OR o.path_json = '')
				AND t.payload_type != 9
				LIMIT ?`, batchSize)
			if err != nil {
				log.Printf("[backfill] path_json query error: %v", err)
				errored = true
				break
			}
			type pendingRow struct {
				id     int64
				rawHex string
			}
			var batch []pendingRow
			for rows.Next() {
				var r pendingRow
				if err := rows.Scan(&r.id, &r.rawHex); err == nil {
					batch = append(batch, r)
				}
			}
			rows.Close()
			if len(batch) == 0 {
				break
			}
			for _, r := range batch {
				hops, err := packetpath.DecodePathFromRawHex(r.rawHex)
				if err != nil || len(hops) == 0 {
					if _, execErr := s.db.Exec(`UPDATE observations SET path_json = '[]' WHERE id = ?`, r.id); execErr != nil {
						log.Printf("[backfill] write error (id=%d): %v", r.id, execErr)
					} else {
						s.Stats.IncBackfill("path_json")
					}
					continue
				}
				b, _ := json.Marshal(hops)
				if _, execErr := s.db.Exec(`UPDATE observations SET path_json = ? WHERE id = ?`, string(b), r.id); execErr != nil {
					log.Printf("[backfill] write error (id=%d): %v", r.id, execErr)
				} else {
					updated++
					s.Stats.IncBackfill("path_json")
				}
			}
			batchNum++
			if batchNum%50 == 0 {
				log.Printf("[backfill] progress: %d observations updated so far (%d batches)", updated, batchNum)
			}
			// Throttle: yield to ingest writers between batches
			time.Sleep(50 * time.Millisecond)
		}
		log.Printf("[backfill] Async path_json backfill complete: %d observations updated", updated)
		if !errored {
			s.db.Exec(`INSERT INTO _migrations (name) VALUES ('backfill_path_json_from_raw_hex_v1')`)
		} else {
			log.Printf("[backfill] NOT recording migration due to errors — will retry on next restart")
		}
	}()
}

// BackfillDefaultScopeAsync populates default_scope for existing nodes that have
// transport-scoped ADVERT rows (scope_name IS NOT NULL AND scope_name != “).
// Runs in a background goroutine so it does not block MQTT startup.
// Uses the from_pubkey index — O(nodes × indexed lookup), not a full table scan.
//
// Concurrency: the store uses SetMaxOpenConns(1) so all DB writes — including
// MQTT packet inserts and any concurrent backfill goroutines — serialize through
// the single connection pool. busy_timeout(5000) handles transient cross-process
// contention with the read-only server process. No additional locking is needed.
func (s *Store) BackfillDefaultScopeAsync(regionSet *regionKeySet) {
	// No region keys at all — every scope_name is NULL, nothing to backfill.
	// The emptiness gate is read once here rather than per row: the loop below
	// uses no keys, it only copies names that are already stored.
	if len(regionSet.snapshot().all) == 0 {
		return
	}
	s.backfillWg.Add(1)
	go func() {
		defer s.backfillWg.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[backfill] default_scope async panic recovered: %v", r)
			}
		}()

		var done int
		if s.db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'backfill_default_scope_v1'").Scan(&done) == nil {
			return // already ran
		}

		res, err := s.db.Exec(`
			UPDATE nodes SET default_scope = (
				SELECT t.scope_name FROM transmissions t
				WHERE t.from_pubkey = nodes.public_key
				  AND t.payload_type = 4
				  AND t.scope_name IS NOT NULL AND t.scope_name != ''
				ORDER BY t.first_seen DESC LIMIT 1  -- most-recently observed scope wins; first_seen is insertion time
			) WHERE EXISTS (
				SELECT 1 FROM transmissions t
				WHERE t.from_pubkey = nodes.public_key
				  AND t.payload_type = 4
				  AND t.scope_name IS NOT NULL AND t.scope_name != ''
			)`)
		if err != nil {
			log.Printf("[backfill] default_scope: %v", err)
			return
		}
		n, _ := res.RowsAffected()
		s.Stats.IncBackfill("default_scope")
		log.Printf("[backfill] default_scope populated for %d nodes", n)
		s.db.Exec(`INSERT INTO _migrations (name) VALUES ('backfill_default_scope_v1')`)
	}()
}

// BackfillTransportCodesAsync populates transmissions.code1/code2 for rows
// inserted before the transport_codes_v1 migration, by re-parsing raw_hex.
// Runs in a background goroutine so it does not block MQTT startup.
//
// Batched: SQLite holds a single write connection (SetMaxOpenConns(1)), so a
// multi-million-row UPDATE in one transaction would stall live ingest for the
// whole run. 5k-row batches keep each transaction short.
func (s *Store) BackfillTransportCodesAsync() {
	s.backfillWg.Add(1)
	go func() {
		defer s.backfillWg.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[backfill] transport_codes async panic recovered: %v", r)
			}
		}()

		var done int
		if s.db.QueryRow("SELECT 1 FROM _migrations WHERE name = 'backfill_transport_codes_v1'").Scan(&done) == nil {
			return // already ran
		}

		total, err := s.backfillTransportCodes(5000)
		if err != nil {
			log.Printf("[backfill] transport_codes: %v", err)
			return // NOT recording the guard row — retry from scratch on next restart
		}
		s.Stats.IncBackfill("transport_codes")
		log.Printf("[backfill] transport_codes populated for %d transmissions", total)
		s.db.Exec(`INSERT INTO _migrations (name) VALUES ('backfill_transport_codes_v1')`)
	}()
}

// backfillTransportCodes does the actual batched decode-and-update work,
// returning the number of rows updated. Uses keyset pagination on id rather
// than counting decoded items per page: a page can hit the LIMIT while
// containing undecodable rows, so "items returned < batchSize" does NOT mean
// "no rows remain" — that conflation previously caused the backfill to record
// its completion migration after silently truncating on the first page with
// an undecodable row. Termination is driven by how many rows the page
// actually scanned (seen), not by how many decoded successfully; lastID
// advances past undecodable rows too, so they are stepped over rather than
// re-selected forever.
//
// Invariant: the caller records the backfill_transport_codes_v1 guard row iff
// this returns a nil error, i.e. iff the loop ran to genuine exhaustion of all
// matching rows. Every error path below returns non-nil immediately, without
// finishing the run, so the guard is withheld and the next startup retries.
func (s *Store) backfillTransportCodes(batchSize int) (int, error) {
	var total int
	var lastID int64
	for {
		rows, err := s.db.Query(`
			SELECT id, raw_hex FROM transmissions
			WHERE id > ? AND code1 IS NULL AND route_type IN (0, 3)
			ORDER BY id
			LIMIT ?`, lastID, batchSize)
		if err != nil {
			return total, fmt.Errorf("transport_codes select: %w", err)
		}
		type item struct {
			id           int64
			code1, code2 string
		}
		var items []item
		var seen int
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return total, fmt.Errorf("transport_codes scan: %w", err)
			}
			seen++
			lastID = id // advance past undecodable rows too, or they are re-selected forever
			decoded, err := DecodePacket(raw, nil, false)
			if err != nil || decoded.TransportCodes == nil {
				continue
			}
			items = append(items, item{id, decoded.TransportCodes.Code1, decoded.TransportCodes.Code2})
		}
		rows.Close()
		if seen == 0 {
			break // no rows left matching the filter
		}

		if len(items) > 0 {
			tx, err := s.db.Begin()
			if err != nil {
				return total, fmt.Errorf("transport_codes begin: %w", err)
			}
			stmt, err := tx.Prepare(`UPDATE transmissions SET code1 = ?, code2 = ? WHERE id = ?`)
			if err != nil {
				tx.Rollback()
				return total, fmt.Errorf("transport_codes prepare: %w", err)
			}
			for _, it := range items {
				if _, err := stmt.Exec(it.code1, it.code2, it.id); err != nil {
					stmt.Close()
					tx.Rollback()
					return total, fmt.Errorf("transport_codes update id=%d: %w", it.id, err)
				}
			}
			stmt.Close()
			if err := tx.Commit(); err != nil {
				return total, fmt.Errorf("transport_codes commit: %w", err)
			}
			total += len(items)
		}
		if seen < batchSize {
			break // last partial page
		}
	}
	return total, nil
}

// LogStats logs current operational metrics.
func (s *Store) LogStats() {
	log.Printf("[stats] tx_inserted=%d tx_dupes=%d obs_inserted=%d node_upserts=%d observer_upserts=%d write_errors=%d sig_drops=%d",
		s.Stats.TransmissionsInserted.Load(),
		s.Stats.DuplicateTransmissions.Load(),
		s.Stats.ObservationsInserted.Load(),
		s.Stats.NodeUpserts.Load(),
		s.Stats.ObserverUpserts.Load(),
		s.Stats.WriteErrors.Load(),
		s.Stats.SignatureDrops.Load(),
	)
}

// pathHopsTransmitted reports whether data's path lists relays that already
// transmitted the packet: a flood route whose path bytes are hop hashes.
// Direct-route paths list the hops still to come (Mesh::removeSelfFromPath),
// and a TRACE's path_json is the route it was asked to take, its header path
// bytes being SNR, so neither proves a hop transmitted. Same rule as the
// server's certain liveness (cmd/server/certain_heard.go relayHopHexLen).
// A frame the decoder rejected is no evidence either (server decodeFailed):
// a flipped path-length byte turns payload bytes into "hops" (seen live:
// 0x36 instead of 0x06 on an advert touched 19 unique-prefix repeaters).
func pathHopsTransmitted(data *PacketData) bool {
	if data.DecodeError != "" {
		return false
	}
	return packetpath.PathHopsTransmitted(data.RouteType, byte(data.PayloadType))
}

// shiftedCopyLocked records data's frame and reports whether it is a shifted
// copy of a recent one: its path-length byte over-claimed hops, so its last
// hops are the start of the real payload (#2569, packetpath.ShiftedCopies).
// Such a frame often decodes cleanly, which decodeError cannot catch.
// MUST be called with writerMu held (lazy init).
func (s *Store) shiftedCopyLocked(data *PacketData, rxTime string) bool {
	if data.RawHex == "" {
		return false
	}
	if s.shiftedCopies == nil {
		s.shiftedCopies = packetpath.NewShiftedCopies(packetpath.ShiftedCapacity)
	}
	at, err := time.Parse(time.RFC3339, rxTime)
	if err != nil {
		at = time.Now().UTC()
	}
	return s.shiftedCopies.Observe(data.RawHex, at)
}

// touchRelayNodesLocked refreshes nodes.last_seen for nodes observed as
// relay hops, so a node that forwards traffic stays fresh even when it
// adverts rarely or not at all.
//
// MUST be called with writerMu held, inside the caller's transaction tx.
// InsertTransmission holds the lock for as long as its transaction is open, so
// the debounce map needs no lock of its own; the name carries the requirement
// for future callers.
//
// Ownership (#1283/#1287/#1289): nodes is written by the ingestor only.
// The server opens SQLite mode=ro; its former touchRelayLastSeen has been
// failing on every call since that refactor and is removed in this change.
// cmd/server/readonly_invariant_test.go now guards against reintroduction.
//
// Callers pass only unique-prefix results from resolvePath, deduplicated by
// resolvedPubkeys. A colliding prefix must not refresh liveness.
//
// Never inserts: the UPDATE matches an existing row or does nothing.
// Never rewinds: the last_seen guard makes out-of-order ingest a no-op.
// UpsertNode's ON CONFLICT clause is monotonic in the same direction
// (MAX(MIN(last_seen, ingestNow), rxTime) reduces to MAX(last_seen, rxTime)
// for any non-future stored value), so an ADVERT cannot undo a touch.
func (s *Store) touchRelayNodesLocked(tx *sql.Tx, pubkeys []string, rxTime string) {
	if len(pubkeys) == 0 || s.stmtTouchNodeLastSeen == nil {
		return
	}
	// Reject unparsable timestamps rather than writing them into the node
	// directory. Callers hand us the observation rxTime, which comes off
	// the wire and is not guaranteed well-formed.
	ts, err := time.Parse(time.RFC3339, rxTime)
	if err != nil {
		return
	}
	// Same layout UpsertNode uses for last_seen, so the SQL comparisons
	// above stay lexicographic-equals-chronological.
	stamp := ts.UTC().Format(time.RFC3339)

	if s.relayTouched == nil {
		s.relayTouched = make(map[string]time.Time)
	}
	if len(s.relayTouched) >= relayTouchedMaxEntries {
		s.compactRelayTouched(ts)
	}
	for _, pk := range pubkeys {
		if pk == "" {
			continue
		}
		if last, ok := s.relayTouched[pk]; ok && ts.Sub(last) < relayTouchDebounce {
			continue
		}
		res, err := tx.Stmt(s.stmtTouchNodeLastSeen).Exec(stamp, pk, stamp)
		if err != nil {
			s.Stats.WriteErrors.Add(1)
			continue
		}
		// Debounce on attempt, not on row match: an unknown pubkey would
		// otherwise be retried on every observation it appears in.
		//
		// Side effect: a pubkey touched while absent from nodes, then
		// inserted by an ADVERT moments later, is skipped for the rest of
		// the window. Harmless — the ADVERT wrote last_seen itself, and it
		// is newer than anything this window would have written.
		s.relayTouched[pk] = ts
		if n, _ := res.RowsAffected(); n > 0 {
			s.Stats.RelayTouches.Add(n)
		}
	}
}

// compactRelayTouched drops debounce entries older than two windows.
// Caller must hold writerMu.
func (s *Store) compactRelayTouched(now time.Time) {
	cutoff := now.Add(-2 * relayTouchDebounce)
	for pk, t := range s.relayTouched {
		if t.Before(cutoff) {
			delete(s.relayTouched, pk)
		}
	}
}

// MoveStaleNodes moves nodes not seen in nodeDays to the inactive_nodes table.
// Returns the number of nodes moved.
func (s *Store) MoveStaleNodes(nodeDays int) (int64, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -nodeDays).Format(time.RFC3339)
	var moved int64
	err := s.WriterTx("move_stale_nodes", func(tx *sql.Tx) error {
		// An older ingestor may have reactivated a node with foreign_advert=0.
		// Preserve its archived evidence before REPLACE can overwrite it.
		if _, err := tx.Exec(`UPDATE nodes SET foreign_advert = 1
			WHERE last_seen < ? AND foreign_advert IS NOT 1 AND EXISTS (
				SELECT 1 FROM inactive_nodes WHERE public_key = nodes.public_key AND foreign_advert = 1
			)`, cutoff); err != nil {
			return fmt.Errorf("restore archived foreign flag: %w", err)
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO inactive_nodes SELECT * FROM nodes WHERE last_seen < ?`, cutoff); err != nil {
			return fmt.Errorf("insert inactive: %w", err)
		}
		result, err := tx.Exec(`DELETE FROM nodes WHERE last_seen < ?`, cutoff)
		if err != nil {
			return fmt.Errorf("delete stale: %w", err)
		}
		moved, _ = result.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	if moved > 0 {
		log.Printf("Moved %d node(s) to inactive_nodes (not seen in %d days)", moved, nodeDays)
	}
	return moved, nil
}

// RemoveStaleObservers marks observers that have not actively sent data in observerDays
// as inactive (soft-delete). This preserves JOIN integrity for observations.observer_idx
// and observer_metrics.observer_id — historical data still references the correct observer.
// An observer must actively send data to stay listed — being seen by another node does not count.
// observerDays <= -1 means never remove (keep forever).
func (s *Store) RemoveStaleObservers(observerDays int) (int64, error) {
	if observerDays <= -1 {
		return 0, nil // keep forever
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -observerDays).Format(time.RFC3339)
	// Tagged for /api/perf writer-lock visibility (#1340).
	result, err := s.instrumentedExec("prune_observers", `UPDATE observers SET inactive = 1 WHERE last_seen < ? AND (inactive IS NULL OR inactive = 0)`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("mark stale observers inactive: %w", err)
	}
	removed, _ := result.RowsAffected()
	if removed > 0 {
		// Clean up orphaned metrics for now-inactive observers
		_, _ = s.instrumentedExec("prune_observers", `DELETE FROM observer_metrics WHERE observer_id IN (SELECT id FROM observers WHERE inactive = 1)`)
		log.Printf("Marked %d observer(s) as inactive (not seen in %d days)", removed, observerDays)
	}
	return removed, nil
}

// PurgeStaleObservers hard-deletes rows RemoveStaleObservers already soft-deleted,
// once they are older than purgeDays and nothing references them any more. It is
// the second stage of observer retention: the soft-delete hides the observer,
// this reclaims the row after its packets have aged out via packetDays.
//
// observations.observer_idx is a bare observers.idx with no foreign key, so deleting a
// still-referenced observer silently orphans history — packets_v stops resolving
// the observer and the packets are mis-attributed. The three NOT EXISTS guards
// are what make the delete safe; they are correctness, not defensive padding.
// Each is an index seek per candidate row (observers is O(100)), so the whole
// statement stays cheap enough for the daily retention tick.
//
// purgeDays <= 0 disables the purge (the default).
func (s *Store) PurgeStaleObservers(purgeDays int) (int64, error) {
	if purgeDays <= 0 {
		return 0, nil // disabled
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -purgeDays).Format(time.RFC3339)
	// Tagged for /api/perf writer-lock visibility (#1340).
	result, err := s.instrumentedExec("purge_observers", `
		DELETE FROM observers
		WHERE inactive = 1
		  AND last_seen < ?
		  AND NOT EXISTS (SELECT 1 FROM observations o WHERE o.observer_idx = observers.idx)
		  AND NOT EXISTS (SELECT 1 FROM observer_metrics m WHERE m.observer_id = observers.id)
		  AND NOT EXISTS (SELECT 1 FROM dropped_packets d WHERE d.observer_id = observers.id)`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("purge stale observers: %w", err)
	}
	purged, _ := result.RowsAffected()
	if purged > 0 {
		log.Printf("Purged %d inactive observer(s) with no remaining data (not seen in %d days)", purged, purgeDays)
		// Their radio history goes with them (#1869).
		if _, err := s.instrumentedExec("purge_observers",
			`DELETE FROM observer_radios WHERE observer_id NOT IN (SELECT id FROM observers)`); err != nil {
			log.Printf("[purge] observer radio history: %v", err)
		}
		// And so do their /neighbors reports (#2330).
		if _, err := s.instrumentedExec("purge_observers",
			`DELETE FROM observer_neighbor_reports WHERE observer_id NOT IN (SELECT id FROM observers)`); err != nil {
			log.Printf("[purge] observer neighbor reports: %v", err)
		}
	}
	return purged, nil
}

// DroppedPacket holds data for a packet rejected during ingest.
type DroppedPacket struct {
	Hash         string
	RawHex       string
	Reason       string
	ObserverID   string
	ObserverName string
	NodePubKey   string
	NodeName     string
}

// InsertDroppedPacket records a rejected packet in the dropped_packets table.
func (s *Store) InsertDroppedPacket(dp *DroppedPacket) error {
	_, err := s.db.Exec(
		`INSERT INTO dropped_packets (hash, raw_hex, reason, observer_id, observer_name, node_pubkey, node_name) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		dp.Hash, dp.RawHex, dp.Reason, dp.ObserverID, dp.ObserverName, dp.NodePubKey, dp.NodeName,
	)
	if err != nil {
		s.Stats.WriteErrors.Add(1)
		return fmt.Errorf("insert dropped packet: %w", err)
	}
	s.Stats.SignatureDrops.Add(1)
	return nil
}

// PruneDroppedPackets removes dropped_packets older than retentionDays.
func (s *Store) PruneDroppedPackets(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	result, err := s.instrumentedExec("prune_dropped_packets", `DELETE FROM dropped_packets WHERE dropped_at < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune dropped packets: %w", err)
	}
	n, _ := result.RowsAffected()
	if n > 0 {
		log.Printf("Pruned %d dropped packet(s) older than %d days", n, retentionDays)
	}
	return n, nil
}

// PacketData holds the data needed to insert a packet into the DB.
type PacketData struct {
	RawHex            string
	Timestamp         string
	ObserverID        string
	ObserverName      string
	SNR               *float64
	RSSI              *float64
	Score             *float64
	Direction         *string
	Hash              string
	RouteType         int
	PayloadType       int
	PayloadVersion    int
	PathJSON          string
	DecodedJSON       string
	ChannelHash       string // grouping key for channel queries (#762)
	ScopeName         string // matched region name, or "" for unknown-scoped
	IsTransportScoped bool   // true when route_type IN (0,3) AND Code1 ≠ "0000"
	Code1             string // transport code 1 (scope), "" when the route carries none
	Code2             string // transport code 2 (return-region hint), "" when absent
	Region            string // observer region: payload > topic > source config (#788)
	Foreign           bool   // true when ADVERT GPS lies outside configured geofilter (#730)
	FromPubkey        string // pubkey of the originating node, for exact-match attribution (#1143)
	RxRadioID         string // multi-radio observer: which of its radios heard it (#1869), "" otherwise
	DecodeError       string // the decoder's Error: a corrupted frame, whose path is no evidence either
}

// nilIfEmpty returns nil for empty strings (for nullable DB columns).
func nilIfEmpty(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// boolToInt converts a bool to SQLite's 0/1 INTEGER representation.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// scopeNameForDB encodes PacketData scope semantics for DB storage:
// non-transport-scoped → nil (SQL NULL); transport-scoped → pointer to ScopeName
// (may be "" for unknown region, "#name" for matched region).
func scopeNameForDB(data *PacketData) *string {
	if !data.IsTransportScoped {
		return nil
	}
	s := data.ScopeName
	return &s
}

// UpdateNodeDefaultScope records the most-recently observed region scope for a
// node. Skips the UPDATE when the stored value already matches to avoid
// redundant writes on the hot MQTT ingest path. Updates both nodes and
// inactive_nodes to stay consistent.
//
// Defense-in-depth (#1534): an empty scope is treated as a no-op. The call
// site at handleMessage is the primary guard (shouldUpdateDefaultScope),
// but this layer refuses the invalid write so a future caller cannot
// reintroduce the bug by passing "" directly.
func (s *Store) UpdateNodeDefaultScope(pubkey, scope string) error {
	if scope == "" {
		return nil
	}
	// Short-circuit: skip if already stored.
	var cur sql.NullString
	row := s.db.QueryRow(`SELECT default_scope FROM nodes WHERE public_key = ?`, pubkey)
	if row.Scan(&cur) == nil && cur.Valid && cur.String == scope {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE nodes SET default_scope = ? WHERE public_key = ?`, scope, pubkey); err != nil {
		return err
	}
	// Mirror to inactive_nodes (node may be there if recently moved by retention).
	_, err := s.db.Exec(`UPDATE inactive_nodes SET default_scope = ? WHERE public_key = ?`, scope, pubkey)
	return err
}

// normalizeReportTS parses an observer report timestamp and returns it in
// canonical UTC RFC3339 form ("2006-01-02T15:04:05Z"). It accepts both the
// firmware's fractional/offset form (e.g. "2026-07-26T09:43:48.000000+00:00")
// and plain "Z"/offset variants. An empty or unparseable input returns "" so
// the caller writes an empty configured_scope_at and skips the ordering guard;
// this keeps every stored timestamp either canonical or empty, never a mix of
// offset/precision formats that would break lexicographic last-write-wins.
func normalizeReportTS(raw string) string {
	if raw == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

// normalizeScopeList canonicalises the comma-separated region-scope string an
// observer reports for a node, so configured_scope is directly comparable with
// default_scope instead of only looking similar (#1865, raised by @cwichura).
//
// The OTA scope query returns bare region names ("dk,eu,dk-aarhus"), while
// everything else in CoreScope carries the leading "#": every stored
// default_scope value on a live 1425-node instance starts with one (361 of
// 361), and the hashRegions/hashChannels config paths already prefix a missing
// "#" before deriving the channel key from it (main.go). The "#" is therefore
// part of the region's name here, not decoration, so a bare "dk" and a stored
// "#dk" are the same region and must be written the same way.
//
// Rules, in order: entries are trimmed; empty entries are dropped; "*" is a
// wildcard rather than a region name and is passed through untouched; anything
// else gains a leading "#" if it lacks one. Order is preserved and duplicates
// are NOT collapsed, because the observer's ordering carries meaning we do not
// interpret here. Case is left alone: region keys are derived as
// sha256("#name"), so folding case would silently retarget a scope.
//
// An empty or all-empty input returns "", which UpdateNodeConfiguredScope
// stores as a valid "responded, no scopes configured" statement.
func normalizeScopeList(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if p != "*" && !strings.HasPrefix(p, "#") {
			p = "#" + p
		}
		out = append(out, p)
	}
	return strings.Join(out, ",")
}

// UpdateNodeConfiguredScope records the region scopes a node has CONFIGURED,
// as concrete evidence from an observer /neighbors report (#1865). Unlike
// UpdateNodeDefaultScope (inferred, overwritten on every observation), this is
// only called for the observer's own `self` scopes and for neighbors whose OTA
// scope query returned status="responded" — so the caller, not this method,
// gates on status. An empty scope IS a valid "responded, no scopes configured"
// statement and is stored; a timeout must simply not reach this method.
//
// reportedAt is the report envelope timestamp (ISO-8601). It is stored in
// configured_scope_at and used for last-write-wins: an out-of-order older
// report must not clobber a newer confirmed value. A blank reportedAt skips
// the ordering guard (always writes).
func (s *Store) UpdateNodeConfiguredScope(pubkey, scope, reportedAt string) error {
	if pubkey == "" {
		return nil
	}
	// Normalize to canonical UTC RFC3339 so the last-write-wins comparison is
	// chronological, not lexicographic (see normalizeReportTS). Stored values
	// are therefore always canonical or empty.
	reportedAt = normalizeReportTS(reportedAt)
	// The report's timestamp is chosen by the publisher. Last-write-wins
	// below means a report stamped far in the future would be written once
	// and then block every genuine later report, so drop those.
	if reportTooFarInFuture(reportedAt) {
		return nil
	}
	// Canonicalise the scope syntax for the same reason: a value that is stored
	// differently from default_scope cannot be compared against it (see
	// normalizeScopeList).
	scope = normalizeScopeList(scope)
	if len(scope) > maxConfiguredScopeLen {
		return nil
	}
	// Last-write-wins: skip if the stored confirmation is newer-or-equal.
	if reportedAt != "" {
		var curAt sql.NullString
		row := s.db.QueryRow(`SELECT configured_scope_at FROM nodes WHERE public_key = ?`, pubkey)
		if row.Scan(&curAt) == nil && curAt.Valid && curAt.String != "" && curAt.String >= reportedAt {
			return nil
		}
	}
	if _, err := s.db.Exec(
		`UPDATE nodes SET configured_scope = ?, configured_scope_at = ? WHERE public_key = ?`,
		scope, reportedAt, pubkey); err != nil {
		return err
	}
	// Mirror to inactive_nodes (node may be there if recently moved by retention).
	_, err := s.db.Exec(
		`UPDATE inactive_nodes SET configured_scope = ?, configured_scope_at = ? WHERE public_key = ?`,
		scope, reportedAt, pubkey)
	return err
}

// RecordNaiveSkew is called when resolveRxTime() clamps a packet's envelope
// timestamp because the observer is emitting a zone-less local-time string
// off from UTC by more than 15 min (issue #1478). Stamps the observer's
// clock_skew_seconds / clock_skew_count_24h / clock_last_naive_at so the
// server can surface a ⚠️ chip + banner in the UI.
//
// The count is reset to 1 (not incremented) on the first event of a UTC day,
// otherwise incremented: it counts the events of the UTC day of
// clock_last_naive_at. deltaSec is signed: negative = observer
// clock is behind UTC, positive = ahead.
func (s *Store) RecordNaiveSkew(observerID string, deltaSec int64, now time.Time) error {
	if observerID == "" {
		return nil
	}
	nowStr := now.UTC().Format(time.RFC3339)
	y, m, d := now.UTC().Date()
	cutoff := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	// UPDATE first, INSERT only for an unknown observer, for the same reason
	// as upsertObserver: an attempted INSERT advances sqlite_sequence.
	updated, err := s.updateNaiveSkew(observerID, deltaSec, nowStr, cutoff)
	if err != nil || updated {
		return err
	}
	return s.insertNaiveSkew(observerID, deltaSec, nowStr, cutoff)
}

// updateNaiveSkew records a naive-clock event on an existing observer and
// reports whether there was one. The counter resets to 1 when the previous
// event is before the start of the UTC day (cutoff), otherwise increments.
func (s *Store) updateNaiveSkew(observerID string, deltaSec int64, nowStr, cutoff string) (bool, error) {
	res, err := s.db.Exec(`
		UPDATE observers SET
			clock_skew_seconds = ?,
			clock_last_naive_at = ?,
			clock_skew_count_24h = CASE
				WHEN clock_last_naive_at IS NULL OR clock_last_naive_at < ?
					THEN 1
				ELSE COALESCE(clock_skew_count_24h, 0) + 1
			END
		WHERE id = ?
	`, deltaSec, nowStr, cutoff, observerID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// insertNaiveSkew is RecordNaiveSkew's INSERT ... ON CONFLICT DO UPDATE
// fallback for an observer that has no row yet.
func (s *Store) insertNaiveSkew(observerID string, deltaSec int64, nowStr, cutoff string) error {
	_, err := s.db.Exec(`
		INSERT INTO observers (id, clock_skew_seconds, clock_skew_count_24h, clock_last_naive_at)
		VALUES (?, ?, 1, ?)
		ON CONFLICT(id) DO UPDATE SET
			clock_skew_seconds = excluded.clock_skew_seconds,
			clock_last_naive_at = excluded.clock_last_naive_at,
			clock_skew_count_24h = CASE
				WHEN clock_last_naive_at IS NULL OR clock_last_naive_at < ?
					THEN 1
				ELSE COALESCE(clock_skew_count_24h, 0) + 1
			END
	`, observerID, deltaSec, nowStr, cutoff)
	return err
}

// MQTTPacketMessage is the JSON payload from an MQTT raw packet message.
type MQTTPacketMessage struct {
	Raw       string   `json:"raw"`
	SNR       *float64 `json:"SNR"`
	RSSI      *float64 `json:"RSSI"`
	Score     *float64 `json:"score"`
	Direction *string  `json:"direction"`
	Origin    string   `json:"origin"`
	Region    string   `json:"region,omitempty"`      // optional region override (#788)
	Timestamp string   `json:"timestamp,omitempty"`   // observer receive time, resolved by handler
	RxRadioID string   `json:"rx_radio_id,omitempty"` // multi-radio observer: radio that heard it (#1869)
}

// BuildPacketData constructs a PacketData from a decoded packet and MQTT message.
// path_json is derived directly from raw_hex header bytes (not decoded.Path.Hops)
// to guarantee the stored path always matches the raw bytes. This matters for
// TRACE packets where decoded.Path.Hops is overwritten with payload hops (#886).
//
// Timestamp is server ingest time (time.Now()), NOT msg.Timestamp (#1370):
// PR #1233 (commit 498fbc03) routed the envelope timestamp into
// PacketData.Timestamp on the premise that uploader-stamped envelope time
// was trustworthy. Issue #1370 disproved that premise — observers with
// broken client clocks (staging Voodoo3 tx 304114: 4/5 obs stamped 18:42
// while genuine receive was 01:42) poisoned transmissions.first_seen /
// observations.timestamp and dragged the /api/channels lastActivity 7h
// into the past. Packet ordering is owned by the server clock; client
// clocks are untrusted. msg.Timestamp still flows into observer.last_seen
// via UpsertObserverAt — that's #1233's MAX/MIN guarded path and is fine.
func BuildPacketData(msg *MQTTPacketMessage, decoded *DecodedPacket, observerID, region string, regionSet *regionKeySet) *PacketData {
	pathJSON := "[]"
	// For TRACE packets, path_json must be the payload-decoded route hops
	// (decoded.Path.Hops), NOT the raw_hex header bytes which are SNR values.
	// For all other packet types, derive path from raw_hex (#886).
	if !packetpath.PathBytesAreHops(byte(decoded.Header.PayloadType)) {
		if len(decoded.Path.Hops) > 0 {
			b, _ := json.Marshal(decoded.Path.Hops)
			pathJSON = string(b)
		}
	} else if hops, err := packetpath.DecodePathFromRawHex(msg.Raw); err == nil && len(hops) > 0 {
		b, _ := json.Marshal(hops)
		pathJSON = string(b)
	}

	pd := &PacketData{
		RawHex:         msg.Raw,
		Timestamp:      time.Now().UTC().Format(time.RFC3339), // #1370 (counters #1233)
		ObserverID:     observerID,
		ObserverName:   msg.Origin,
		SNR:            msg.SNR,
		RSSI:           msg.RSSI,
		Score:          msg.Score,
		Direction:      msg.Direction,
		Hash:           ComputeContentHash(msg.Raw),
		RouteType:      decoded.Header.RouteType,
		PayloadType:    decoded.Header.PayloadType,
		PayloadVersion: decoded.Header.PayloadVersion,
		PathJSON:       pathJSON,
		RxRadioID:      msg.RxRadioID,
		DecodedJSON:    PayloadJSON(&decoded.Payload),
		DecodeError:    decoded.Payload.Error,
	}

	// Region priority: payload field > topic-derived parameter (#788)
	if msg.Region != "" {
		pd.Region = msg.Region
	} else {
		pd.Region = region
	}

	// Populate channel_hash for fast channel queries (#762)
	if decoded.Header.PayloadType == PayloadGRP_TXT {
		if decoded.Payload.Type == "CHAN" && decoded.Payload.Channel != "" {
			pd.ChannelHash = decoded.Payload.Channel
		} else if decoded.Payload.Type == "GRP_TXT" && decoded.Payload.ChannelHashHex != "" {
			pd.ChannelHash = "enc_" + decoded.Payload.ChannelHashHex
		}
	}

	if decoded.TransportCodes != nil {
		pd.Code1 = decoded.TransportCodes.Code1
		pd.Code2 = decoded.TransportCodes.Code2
		if decoded.TransportCodes.Code1 != "0000" {
			pd.IsTransportScoped = true
			pd.ScopeName = regionSet.matchScopeName(byte(decoded.Header.PayloadType), decoded.payloadRaw, decoded.TransportCodes.Code1)
		}
	}

	// Populate from_pubkey at write time (#1143). ADVERTs carry the
	// originating node's pubkey directly; other packet types stay NULL
	// (downstream attribution queries handle NULL gracefully).
	if decoded.Header.PayloadType == PayloadADVERT && decoded.Payload.PubKey != "" {
		pd.FromPubkey = decoded.Payload.PubKey
	}

	return pd
}

// ─── Writer-lock instrumentation (issue #1340) ────────────────────────────
//
// Make SQLite writer-lock starvation visible to operators. Per-component
// wait_ms / hold_ms / contention_total histograms, surfaced via
// /api/perf/write-sources under the "writer_perf" key. Component tags:
// neighbor_builder, mqtt_handler, prune_packets, prune_observers,
// prune_metrics, mbcap_persist (deferred — see PR body), vacuum.
//
// The single writer connection (SetMaxOpenConns(1)) means writes serialise
// inside the driver and the wait is invisible to Go. writerMu measures the
// wait Go can see (everyone queueing behind the current holder) by gating
// every wrapped call site through the same package-level mutex.

// WriterStatsSnapshot is a per-component wait/hold latency snapshot
// surfaced via /api/perf to make SQLite writer-lock starvation visible
// to operators (issue #1340). Times are in milliseconds.
type WriterStatsSnapshot struct {
	Count           int64   `json:"count"`
	ContentionTotal int64   `json:"contention_total"`
	WaitMsP50       float64 `json:"wait_ms_p50"`
	WaitMsP95       float64 `json:"wait_ms_p95"`
	WaitMsP99       float64 `json:"wait_ms_p99"`
	WaitMsMax       float64 `json:"wait_ms_max"`
	HoldMsP50       float64 `json:"hold_ms_p50"`
	HoldMsP95       float64 `json:"hold_ms_p95"`
	HoldMsP99       float64 `json:"hold_ms_p99"`
	HoldMsMax       float64 `json:"hold_ms_max"`
}

const (
	// writerSampleWindow bounds the per-component rolling window so a
	// long-running ingestor doesn't grow this unbounded.
	writerSampleWindow = 1024
	// contentionThresholdMs: wait_ms above this counts as a "contended"
	// write (per #1340 spec).
	contentionThresholdMs = 100.0
	defaultSlowWriterMs   = 500.0
)

// slowWriterThresholdMsAtomic — hold_ms threshold above which writes
// emit a [db-slow-writer] log line. Read on the hot path; written once
// at startup by SetSlowWriterThresholdMs.
var slowWriterThresholdMsAtomic atomic.Uint64

// SetSlowWriterThresholdMs sets the [db-slow-writer] log threshold.
// ms<=0 restores the 500ms default. Operators can also set
// CORESCOPE_DB_SLOW_WRITER_MS at process start — see initSlowWriterFromEnv.
func SetSlowWriterThresholdMs(ms float64) {
	if ms <= 0 {
		ms = defaultSlowWriterMs
	}
	slowWriterThresholdMsAtomic.Store(uint64(ms))
}

func getSlowWriterThresholdMs() float64 {
	v := slowWriterThresholdMsAtomic.Load()
	if v == 0 {
		return defaultSlowWriterMs
	}
	return float64(v)
}

// initSlowWriterFromEnv is called once from package init so operators can
// override the threshold via CORESCOPE_DB_SLOW_WRITER_MS without a
// Go-side Config change.
func initSlowWriterFromEnv() {
	v := os.Getenv("CORESCOPE_DB_SLOW_WRITER_MS")
	if v == "" {
		return
	}
	var ms float64
	if _, err := fmt.Sscanf(v, "%f", &ms); err == nil && ms > 0 {
		SetSlowWriterThresholdMs(ms)
	}
}

func init() { initSlowWriterFromEnv() }

type writerComponentStats struct {
	mu              sync.Mutex
	count           int64
	contentionTotal int64
	waitMs          []float64
	holdMs          []float64
	waitMax         float64
	holdMax         float64
}

func (c *writerComponentStats) record(waitMs, holdMs float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.count++
	if waitMs > contentionThresholdMs {
		c.contentionTotal++
	}
	if waitMs > c.waitMax {
		c.waitMax = waitMs
	}
	if holdMs > c.holdMax {
		c.holdMax = holdMs
	}
	c.waitMs = appendBoundedFloat(c.waitMs, waitMs, writerSampleWindow)
	c.holdMs = appendBoundedFloat(c.holdMs, holdMs, writerSampleWindow)
}

func appendBoundedFloat(s []float64, v float64, max int) []float64 {
	if len(s) < max {
		return append(s, v)
	}
	copy(s, s[1:])
	s[len(s)-1] = v
	return s
}

func (c *writerComponentStats) snapshot() WriterStatsSnapshot {
	c.mu.Lock()
	wait := append([]float64(nil), c.waitMs...)
	hold := append([]float64(nil), c.holdMs...)
	snap := WriterStatsSnapshot{
		Count:           c.count,
		ContentionTotal: c.contentionTotal,
		WaitMsMax:       c.waitMax,
		HoldMsMax:       c.holdMax,
	}
	c.mu.Unlock()
	sort.Float64s(wait)
	sort.Float64s(hold)
	snap.WaitMsP50 = nearestRankPercentile(wait, 0.50)
	snap.WaitMsP95 = nearestRankPercentile(wait, 0.95)
	snap.WaitMsP99 = nearestRankPercentile(wait, 0.99)
	snap.HoldMsP50 = nearestRankPercentile(hold, 0.50)
	snap.HoldMsP95 = nearestRankPercentile(hold, 0.95)
	snap.HoldMsP99 = nearestRankPercentile(hold, 0.99)
	return snap
}

func nearestRankPercentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	idx := int(p*float64(n-1) + 0.5)
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

type writerStatsAggregator struct {
	mu         sync.Mutex
	components map[string]*writerComponentStats
}

var writerStatsAgg = &writerStatsAggregator{
	components: make(map[string]*writerComponentStats),
}

func (a *writerStatsAggregator) get(component string) *writerComponentStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.components[component]
	if !ok {
		c = &writerComponentStats{}
		a.components[component] = c
	}
	return c
}

// reset clears all per-component samples. Test-only: lets a single
// scenario assert against a clean aggregator without prior-test noise
// in the same package run (TestWriterStarvationVisibleInPerf would
// otherwise mix this run's 5 starved samples with thousands of fast
// InsertTransmission samples from earlier tests and the p99 would
// collapse below the 50s threshold).
func (a *writerStatsAggregator) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.components = make(map[string]*writerComponentStats)
}

// ResetWriterStatsForTest wipes the per-component writer stats
// aggregator. Test-only; not safe to call from production code paths.
func ResetWriterStatsForTest() { writerStatsAgg.reset() }

func (a *writerStatsAggregator) snapshot() map[string]WriterStatsSnapshot {
	a.mu.Lock()
	keys := make([]string, 0, len(a.components))
	stats := make([]*writerComponentStats, 0, len(a.components))
	for k, v := range a.components {
		keys = append(keys, k)
		stats = append(stats, v)
	}
	a.mu.Unlock()
	out := make(map[string]WriterStatsSnapshot, len(keys))
	for i, k := range keys {
		out[k] = stats[i].snapshot()
	}
	return out
}

// WriterStatsSnapshot returns a per-component wait/hold/contention
// snapshot for exposure on /api/perf/write-sources (issue #1340).
func (s *Store) WriterStatsSnapshot() map[string]WriterStatsSnapshot {
	return writerStatsAgg.snapshot()
}

// recordWriterTiming aggregates a single sample under component and
// emits [db-slow-writer] if hold_ms > configured threshold (default
// 500ms). queryForLog is truncated to 200 chars.
func recordWriterTiming(component string, wait, hold time.Duration, queryForLog string) {
	waitMs := float64(wait.Nanoseconds()) / 1e6
	holdMs := float64(hold.Nanoseconds()) / 1e6
	writerStatsAgg.get(component).record(waitMs, holdMs)
	if holdMs > getSlowWriterThresholdMs() {
		q := queryForLog
		if len(q) > 200 {
			q = q[:200]
		}
		log.Printf("[db-slow-writer] component=%s duration=%.1fms query=%s", component, holdMs, q)
	}
}

// writerMu serialises every wrapped writer call so the wait the next
// caller sees is the wait the perf snapshot can attribute. The
// SQLite driver also enforces serial writes (SetMaxOpenConns(1)),
// but the wait inside the driver is invisible to Go — writerMu makes
// it Go-visible.
var writerMu sync.Mutex

// WriterExec wraps s.db.Exec with per-component wait/hold/contention
// instrumentation (issue #1340).
func (s *Store) WriterExec(component, query string, args ...interface{}) (sql.Result, error) {
	waitStart := time.Now()
	writerMu.Lock()
	wait := time.Since(waitStart)
	holdStart := time.Now()
	res, err := s.db.Exec(query, args...)
	hold := time.Since(holdStart)
	writerMu.Unlock()
	recordWriterTiming(component, wait, hold, query)
	return res, err
}

// WriterTx wraps Begin → fn → Commit under component tagging.
// hold_ms covers the whole tx so a slow body counts against its owner.
func (s *Store) WriterTx(component string, fn func(*sql.Tx) error) error {
	waitStart := time.Now()
	writerMu.Lock()
	wait := time.Since(waitStart)
	holdStart := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		hold := time.Since(holdStart)
		writerMu.Unlock()
		recordWriterTiming(component, wait, hold, "BEGIN")
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		hold := time.Since(holdStart)
		writerMu.Unlock()
		recordWriterTiming(component, wait, hold, "tx-body")
		return err
	}
	err = tx.Commit()
	hold := time.Since(holdStart)
	writerMu.Unlock()
	recordWriterTiming(component, wait, hold, "COMMIT")
	return err
}

// Wrap helpers below tag existing call sites with the canonical
// component names so the call sites read naturally. These keep the
// instrumentation out of the hot-path business logic.

// instrumentedExec is the package-internal pass-through used by call
// sites already inside db.go (PruneOldMetrics, RemoveStaleObservers,
// vacuum). Equivalent to WriterExec, kept short for readability.
func (s *Store) instrumentedExec(component, query string, args ...interface{}) (sql.Result, error) {
	return s.WriterExec(component, query, args...)
}

// epochSecondsForLastSeen parses an RFC3339 timestamp to a unix-second
// value for the transmissions.last_seen denormalized column (#1690).
// Falls back to the current time on parse failure so the column is
// never seeded with 0 for a brand-new row.
func epochSecondsForLastSeen(rfc3339 string) int64 {
	if t, err := time.Parse(time.RFC3339, rfc3339); err == nil {
		return t.Unix()
	}
	return time.Now().UTC().Unix()
}
