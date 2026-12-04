# CoreScope native SQLite before/after benchmark

This standalone harness measures two exact application revisions using native
CGO SQLite. It contains no production application changes or database-conversion
path. A separate exact harness revision supplies the same test-only overlays to
both archived application trees; neither application branch needs to contain
the harness. All three revisions are recorded and verified. An A/A run qualifies
the controller and supplies no performance-improvement claim.

This first slice has portable control and native overlay checks. A reviewed,
committed harness must pass the Linux A/A pilot before a candidate matrix.
No new B performance result or L capacity result is claimed here.

The automatic S smoke uses the exact PR head for both application builds and the
harness. This A/A run qualifies the PR's code even if its base branch has moved.
Update the PR branch and rerun to qualify a newer upstream revision.

Checking the primary or diagnostic request in the PR description selects a
comparison. Its baseline defaults to the base commit recorded in that PR event.
Its candidate and harness default to the PR head. Manual dispatch defaults to
baseline `2df9ac7a70bcc6757c5caaf5e5ddafcad7374e2d` and uses the dispatch
commit for candidate and harness. Both request methods accept independent
baseline, candidate and harness overrides. Each commit can come from the PR fork
or the upstream repository. The job verifies the event workflow before running
the selected harness. The manifest labels matching
production source hashes as A/A and different hashes as a before/after comparison.
Incompatible table or column layouts fail validation.

Unchecked markers leave automatic smoke at its defaults. Editing unrelated
description text skips measurement and keeps the `benchmark` check name
available for the last measured result on that commit.

## Sources and prerequisites

- Pass full lowercase 40-character commits with `--baseline-sha`,
  `--candidate-sha` and `--harness-sha`. Mutable refs are rejected. The executable
  harness files must match `--harness-sha` (UTF-8 text with LF normalization);
  dirty, missing, unexpected and symlinked harness files fail verification.
- Use one isolated Linux host, Python 3.12+, Go 1.27.2, a C compiler, Git and
  coreutils. Both revisions use the same compiler and `-trimpath` build flags.
  The fixed compiler keeps repeat runs comparable. Record a new qualification
  when updating the pin. SQLite versions and PRAGMAs come from real connections.
- The host needs at least four CPUs and 8 GiB physical RAM. The *available*
  memory guard requires 8 GiB before preparation: the 6 GiB measured envelope
  plus coordinator/generator and host headroom. Nominal installed RAM is not
  evidence that this much is available.
- All L runs, and all primary and diagnostic profiles, require an owned cgroup-v2 subtree with `cpu`,
  `memory` and `io` delegated. The coordinator belongs in a sibling of the
  measured child. Every measured application child enters the common
  **3-CPU / 6-GiB** envelope before execution. Required counters and effective
  limits are checked before corpus generation. No service or system-wide
  cgroup changes are performed by this script.
- Use a fresh output directory whose name begins `corescope-bench-`. Corpus
  disk guards are S:4, B:12 and L:128 GiB currently free, then at least eight
  times the actual generated database size before each restore. These are
  conservative guards, not measured corpus sizes or capacity assurances.

Do not run alongside another heavy benchmark. Keep all data synthetic and use
only the owned local application processes. No MQTT broker or production
endpoint is contacted. The server keeps its native read-only SQLite connection;
the ingestor alone performs application writes and retention.

## Commands

Use the runner from the reviewed harness checkout. `REPO` must have all three
commit objects; it may be a different checkout. The **Native SQLite benchmark**
workflow has its own manual dispatch with a profile and three optional full commit
SHAs. Application candidates can come from branches without the harness.

```sh
python3 "$HARNESS/scripts/sqlite-benchmark/run.py" --repo "$REPO" \
  --harness-sha "$HARNESS_SHA" --baseline-sha "$BASELINE_SHA" \
  --candidate-sha "$BASELINE_SHA" --corpus S --profile smoke --pairs 1 \
  --warmup 2 --seconds 10 --ingest-rate 50 --http-rate 20 \
  --cgroup "$CORESCOPE_BENCH_CGROUP" --output /tmp/corescope-bench-aa-pilot
```

After the A/A pilot and a reviewed application fix, run five alternating B pairs:

```sh
python3 "$HARNESS/scripts/sqlite-benchmark/run.py" --repo "$REPO" \
  --harness-sha "$HARNESS_SHA" --baseline-sha "$BASELINE_SHA" \
  --candidate-sha "$CANDIDATE_SHA" --corpus B --profile primary --pairs 5 \
  --ingest-rate 50 --http-rate 20 --cgroup "$CORESCOPE_BENCH_CGROUP" \
  --output /tmp/corescope-bench-sqlite-primary
```

Primary defaults to 60 seconds of warmup and 180 measured seconds. Both revisions
receive the same generated event file, rate and durations. Primary timings on
shared GitHub-hosted runners are indicative. Confirm small differences on a
dedicated idle Linux host using the same commands and resource limits. Five pairs contain
40 minutes of load windows plus preparation, validation and startup. Do not run
this matrix until the harness and application candidate have been reviewed.

Profiling is a **separate diagnostic invocation**, never a headline elapsed run:

```sh
python3 "$HARNESS/scripts/sqlite-benchmark/run.py" --repo "$REPO" \
  --harness-sha "$HARNESS_SHA" --baseline-sha "$BASELINE_SHA" \
  --candidate-sha "$CANDIDATE_SHA" --corpus B --profile diagnostic --pairs 1 \
  --warmup 10 --seconds 60 --ingest-rate 50 --http-rate 20 \
  --cgroup "$CORESCOPE_BENCH_CGROUP" --output /tmp/corescope-bench-sqlite-profiles
```

## Workload and correctness

S contains 30,000 transmissions / 90,000 observations. B contains 128,000 /
2,048,000, 2,000 nodes and 128 observers over eight days. The generator uses the
baseline's actual schema, decoder, ingestion APIs and SQLite adapter. The
firmware reference is MeshCore `a366955cb2f67b8e6842d4f00d2b6a554dddd88a`.
Protocol construction and encryption reuse the existing tested helpers.

The paths request uses a separately recorded `paths_node`: the first synthetic
repeater with retained canonical longest paths under both ascending and
descending observation-ID tie orders. Small native S/B controls verify this
coverage against the generated SQL data. Reach and RX coverage retain their
original node target. This avoids measuring empty path responses when fanout
and loading order select a different representative observation.

B/L fanouts are 50%×4, 20%×22, 20%×23 and 10%×50 (mean 16). Nullable observers,
fractional signal values, integral scores, and one-/two-/three-byte hop hashes
are included. Observation identities are unique under both SQLite and the
unchanged in-memory loader's observer/path dedup rule; bounded deterministic
path retries preserve NULL/fanout counts and fail on exhaustion. Integer scores
retain common baseline behavior; this harness does not patch production code.

One recorded offset freshens receipt times for each pair. Signed wire content
and hashes stay unchanged. The recorded input is 50% new transmissions, 30%
additional observations, 15% duplicates and 5% late observations. The ingestion
queue remains bounded at 1024; HTTP concurrency at 64. **Any dropped schedule or
unexpected request/write error, including warmup, fails the run.** No rate is
automatically lowered. An overloaded run remains failed if a later common rate
is chosen for a separately labeled experiment.

The concurrent HTTP mix has 100 slots: nodes 20, channels/messages 15, observers
5, observer metrics 10, paths/reach/neighbors/RX coverage 20, packets/details 15,
analytics 10, and stats/healthz 5. All traffic goes through the real handlers.
Queries must return meaningful data; fixed pages must have their expected size,
and healthz must be ready with loaded rows. Expired detail requests become an
explicit expected-404 class after retention starts. Retention uses the actual
application method, followed by a verified empty pass. A separate 200-envelope
handler control proves durable writes from the real callback.

Both full and hot startup must load the complete retained S/B corpus, computed
independently from SQLite. B expects 112,000 transmissions / 1,792,000 observations
under the common seven-day retention, 2048 MiB store and 3072 MiB server limits.
S/B coverage overrides are refused. Every application table undergoes ordered
logical digest checks before and after replay, including the current
`tx_rewrite_feed`, `key_backfill_state`, `key_backfill_done` and `client_node_names`
tables (22 application tables on v3.15.0). The pinned dispatch baseline has 26, including
`observer_radios`, `observation_radios`, `observer_neighbor_reports` and
`catalog_keys`. The
synthetic corpus retunes one observer's main radio, tags two observations on
its auxiliary radio, and gives it a report naming a known synthetic neighbor.
One unpromoted synthetic channel proposal exercises catalog evidence.
The original 18 canonical tables remain required; additional tables are discovered from
SQLite, and added, removed or changed column inventories fail validation.
SQLite's internal bookkeeping tables are excluded. The source and recorded
input must remain unchanged. Operational receipt times alone are excluded from post-run parity.
The harness never rewrites production sources or issues its own schema migrations.

Each pair keeps its own immutable, freshened input until both legs pass validation.
The controller records and rechecks the SHA-256 in `corpus-offset.json` before
removing that pair’s database. The canonical source is verified again at the end.
Index-only candidate changes are allowed; table/column drift within either leg
or between candidates is unsupported and fails. Use separate A/A runs for
the v3.15.0 and current application schemas. The manifest records each observer
identity once, whether implicit, explicitly named `rowid`, or declared as
`idx INTEGER PRIMARY KEY`. Freshening applies the single pair offset to rewrite-feed
`created_at` and backfill `started_at`/`done_at` as lifecycle times; their digests remain fully
checked, and cursor, fingerprint and rewritten-count values are unchanged.
Client-name `observed_at` and `ingested_at` receipt times receive the same offset;
the reported `repeater_clock` remains unchanged. Radio history bounds and neighbor
`received_at` are freshened. The device-supplied neighbor `reported_at` stays fixed.
The catalog worker sets both `first_seen` and `updated_at` from its local clock.
Both move by the same offset while the proposal and its evidence counts stay fixed.
Certain-liveness timestamps are derived from the freshened packet receipt times, with no additional persisted
column to shift on this upstream revision.

Revisions whose archived server explicitly opens a persisted storage selection
also build their native migrator once. Before either timed server startup, it
adopts that leg's disposable SQLite copy with accounts disabled and no PostgreSQL
service or credentials. Setup runs inside the same resource budget, in the
separate `storage_setup` phase; startup still measures a new process with warm OS
cache. The baseline-generated corpus and paired source files stay unchanged.

Native adoption may add the required `observers_identity_autoincrement_v1`
physical-layout marker. `storage-setup-validation.json` records adoption and
full-row verification time, plus full before/after counts and digests. Every
original migration entry and every
application row (including observer rowids) must remain identical; unknown or
missing ledger entries fail. After replay, `validation-after.json` retains full
native digests, while `validation-after-comparable.json` accounts only for that
verified marker. The ledger is checked again before paired comparison. No table
is excluded, and adoption failures stop the run before server startup.

## Diagnostics and artifacts

The diagnostic test overlay calls the real server `main` and the real ingestor
workload. It writes CPU, heap, mutex and block profiles directly to private files
during the diagnostic measured window. Heap is captured after GC; mutex sampling
uses fraction 5 and block sampling 10,000 ns. `ENABLE_PPROF` is forced off, so the
application's optional all-interface profiling listener is never opened.
Both app and test binaries are built with `-trimpath`.

Raw profiles stay under each run's `.profiles/` directory and are not uploaded.
`go tool pprof -top` produces public summaries with local mapping paths removed.
Diagnostic runs are comparison-ineligible because sampling adds overhead.
The format, source provenance and file capture helpers can be reused by another
native adapter; this harness intentionally has only the SQLite adapter.

`db-pool.json` records actual ingestor `database/sql` WaitCount and WaitDuration
deltas across the measured window, with sample bounds and pool limit. They are
separate from request latency and writer-lock statistics. The existing server
does not expose its pool handle to the test launcher; server DBStats are
**unobserved**, not assumed zero or inferred by subtracting latency percentiles.
Server CPU/heap/mutex/block profiles still capture its actual execution.

The public bundle includes:

| File | Evidence |
|---|---|
| `manifest.json` | Three exact refs, harness/production/binary hashes, shared settings, workload, A/A or before/after scope |
| `ingest.jsonl`, `requests.jsonl`, `websocket.jsonl` | Raw event timings and outcomes; no packet bodies |
| `summary.csv` | Separate queue, service and schedule-to-complete distributions; p99 only at ≥1000 samples |
| `paired-summary.json` | Per-pair candidate/baseline ratios, without pooling requests or dividing by nonpositive baselines |
| `startup*.json`, `*validation*.json`, `retention*.json` | Loaded-count, durable-effect, full-table parity and retention checks |
| `resources.csv`, `processes.csv`, `resource-final.json` | Cgroup CPU/memory/I/O, RSS/PSS, database/WAL bytes; native peak reset per leg |
| `summary-resources.csv` | Per-phase sampled memory maximum and the per-leg kernel high-water mark observed through that phase. The kernel peak is blank when the counter is unavailable. |
| `db-pool.json`, `profiles/*-top.txt`, `profile-capture.json` | Pool wait deltas and separately labeled diagnostic profiles |
| `failure-*.json`, `resource-error.json` | Bounded sanitized failures; arbitrary logs remain private |

`.runtime/`, databases, input event bodies, credentials, raw profiles and raw logs
are private. Upload only `public/`. Warm OS caches are explicit; cgroup I/O is
accounting, not physical disk traffic. WAL size is retained file footprint,
not generated write volume. Five pairs provide observed spread, not an
engine-wide speed guarantee. No OS-cold or long-soak result is implied.

## Planned 18-million-observation qualification

L defines 1,125,000 transmissions / 18,000,000 observations, 5,000 nodes and 512
observers over 30 days. Its complete repeating path-key period is covered by
generator controls. The actual corpus/restore/profile run has **not** been
qualified at this scale. B must pass first.

An L run refuses to start without both `--expected-loaded-transmissions` and
`--expected-loaded-observations`. Those must be reviewed fixed cache targets
declared before comparing candidates, not copied afterward from an incomplete
load. Both full/hot startup and both revisions must meet them exactly under
identical limits. The report labels this as bounded cache coverage and never
claims that all retained L rows were loaded. If upstream cannot sustain those
targets, the qualification fails; the count gate is not relaxed.

Before authorizing L, review actual free RAM/disk, measured B database size and
resource use, then the proposed cache/retention targets and maintenance duration.
The script enforces the 128-GiB disk floor, 8-GiB currently available RAM, cgroup
limit/counter checks, and the later eight-times-actual-file-size guard. These do
not prove sufficient capacity or authorize a large run on a busy workstation.

## Focused controls

```sh
python3 -m unittest discover -s scripts/sqlite-benchmark -p 'test_*.py'
```

Builds execute the actual generator and shared profile/endpoint controls in both
compiled variants before preparation. No production source file is changed by
the overlays; the source hashes are checked again at completion. The automatic
PR run exercises the bounded S workload on both native builds.
