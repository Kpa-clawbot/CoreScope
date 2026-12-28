# API benchmark

Compares the API latency, startup time and peak memory of two CoreScope versions on the same synthetic mesh. Run it before a release, or to back a performance claim in a pull request.

```bash
python3 scripts/api-bench/run.py --base v3.20.0 --head v3.21.0
python3 scripts/api-bench/run.py --base upstream/master      # against your working tree
```

It needs Go, a C compiler (the SQLite driver is cgo) and Python 3.9 or newer. There is nothing to install and no Docker. Refs must exist locally, so fetch them first.

| File | Role |
|------|------|
| `run.py` | Builds both versions, runs the servers, measures |
| `dataset.py` | Generates the synthetic database |
| `stats.py` | Verdicts and the report |
| `test_api_bench.py` | Tests, run by `test-all.sh` through `tests/unit/test-api-bench.js` |

## On GitHub Actions

The **API benchmark** workflow (`.github/workflows/api-bench.yml`) runs the same script on a GitHub runner. Start it before you tag a release, with the previous tag as base:

```bash
gh workflow run api-bench.yml -f base=v3.21.0                          # against master
gh workflow run api-bench.yml -f base=origin/master -f head=pull/123/head
```

The report is in the summary of the run. The raw samples and the server logs are in its `api-bench` artifact. A slower metric gives a warning. The run fails only when an endpoint failed or the benchmark could not finish.

`pull/<number>/head` builds and runs the code of that pull request on the runner, so read the change first.

## What it does

1. Builds the server and `corescope-migrate` of both refs. Sources, binaries and databases stay in `~/.cache/corescope-api-bench`; delete it to free the space. Run 1 benchmark at a time, because runs share that directory and the port.
2. Generates 1 database from a seed: 50,000 packets, 500,000 observations, 2,000 nodes and 30 observers over 7 days. Each version gets its own copy, migrated by its own `corescope-migrate`.
3. Runs 5 rounds. A round starts 1 server, waits until the packet store is loaded and the process is idle, and then requests 25 URLs one at a time: once cold, then 30 times warm. The version that goes first alternates per round.
4. Writes `report.md`, `results.json` and the server logs to `test-results/api-bench`.

Only 1 server runs at a time. Once the background load completes, the benchmark checks both packet and observation counts against the generated dataset. A missing observation count or a mismatch in either direction fails the run before timing requests. Errors and empty answers also fail the run.

## Verdicts

A metric is **slower** or **faster** when the medians differ by more than 10% and by more than 1 ms (or 1 MiB), and no round of one version overlaps a round of the other. With overlap it is **within noise**. **Smaller answer** means quicker, but with over 5% less data than the base returned, so it does not count as faster. The report lists the answer size of each endpoint.

Exit status: 0 for no regression, 1 when a metric is slower, 2 when an endpoint failed. A run has 77 metrics, so repeat it before acting on a single surprising row. Use at least 5 rounds and leave the machine alone while it runs. To see how noisy a machine is, compare a version with itself:

```bash
python3 scripts/api-bench/run.py --base v3.21.0 --head v3.21.0
```

## Limits

- **Cold** means the first request after a server start, including the wait when the server first answers "still computing". The file cache of the operating system is not cleared. The server precomputes some analytics by itself, so their cold request is already warm. The `24h` variants are not precomputed.
- Not measured: MQTT ingest, concurrent clients, WebSocket and the browser.
- Absolute times belong to 1 machine. Compare versions within a report, not numbers between reports.
- The mesh is synthetic: uniform traffic and flood routes only. `resolved_path` is filled by the rule of the ingestor, also for a version that stored it by another rule. A change that depends on the traffic of a real mesh needs a measurement on real data.
- Peak memory is measured on Linux and Windows. Elsewhere it is left out, and a fixed wait replaces the idle check.

To keep a result, copy `report.md` to `docs/performance/api-<base>-vs-<head>.md`.
