# API benchmark: v3.20.0 vs v3.21.0

**2 slower, 6 faster, 0 failed**, 6 quicker with a smaller answer, 3 within noise, 60 unchanged.

| | Base | Head |
|---|---|---|
| Ref | `v3.20.0` | `v3.21.0` |
| Commit | `7056993a4d196abe80a938f234119b973c8b0ab0` | `1559e050a82059f89c7720c082703e8e37937aec` |

- Date: 2026-12-20 11:09 UTC
- Machine: Linux-7.0.0-1021-aws-x86_64-with-glibc2.43, Intel(R) Xeon(R) 6975P-C, 4 logical CPUs
- Toolchain: go version go1.27.5 linux/amd64, Python 3.14.4
- Dataset: seed 1, 50000 packets, 500000 observations, 2000 nodes, 30 observers, 7 days
- Runs: 5 rounds per version in alternating order, 30 warm requests per endpoint per round, one request at a time
- Rounds where the server was still busy when measuring began: base 0, head 0

The dataset fills `resolved_path` by the rule of the v3.21.0 ingestor. v3.20.0 stored it by another rule, so read its node paths row with that in mind.

## Process

| Metric | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| Startup (ms) | 5334 | 4527 | -15% | faster |
| Peak memory (MiB) | 1013 | 755 | -25% | faster |

## Cold (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 5.0 | 5.2 | +3% | same |
| packets grouped | 7.5 | 8.0 | +6% | same |
| packets of a node | 2.9 | 3.0 | +5% | same |
| packet detail | 0.6 | 0.7 | +5% | same |
| nodes | 9.2 | 9.1 | -1% | same |
| node detail | 12.5 | 5.0 | -60% | faster |
| node health | 2.2 | 2.1 | -5% | same |
| node analytics 7d | 35.4 | 70.2 | +98% | slower |
| node paths | 362 | 340 | -6% | same |
| node reach 7d | 441 | 488 | +11% | within noise |
| node neighbors | 1.1 | 1.0 | -6% | same |
| bulk health | 1.8 | 1.7 | -5% | same |
| observers | 370 | 372 | +1% | same |
| channels | 16.8 | 16.6 | -1% | same |
| channel messages | 5.7 | 7.2 | +26% | slower |
| analytics rf | 0.5 | 0.5 | +5% | same |
| analytics rf 24h | 28.2 | 28.6 | +1% | same |
| analytics topology | 25.7 | 12.2 | -53% | smaller answer |
| analytics topology 24h | 263 | 28.1 | -89% | smaller answer |
| analytics channels | 2.3 | 2.2 | -3% | same |
| analytics channels 24h | 9.5 | 9.9 | +4% | same |
| analytics hash sizes | 3.5 | 3.6 | +0% | same |
| analytics subpaths | 476 | 33.9 | -93% | faster |
| analytics distance | 1007 | 0.4 | -100% | smaller answer |
| neighbor graph | 0.3 | 0.2 | -28% | same |

## Warm p50 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 2.2 | 2.1 | -5% | same |
| packets grouped | 0.5 | 0.5 | -1% | same |
| packets of a node | 1.5 | 1.5 | +3% | same |
| packet detail | 0.4 | 0.4 | +1% | same |
| nodes | 0.3 | 0.3 | +1% | same |
| node detail | 6.9 | 2.5 | -64% | faster |
| node health | 1.3 | 1.3 | -1% | same |
| node analytics 7d | 24.0 | 23.1 | -4% | same |
| node paths | 376 | 349 | -7% | same |
| node reach 7d | 0.1 | 0.1 | +5% | same |
| node neighbors | 0.9 | 0.9 | -2% | same |
| bulk health | 1.0 | 1.0 | +0% | same |
| observers | 0.2 | 0.2 | +2% | same |
| channels | 0.1 | 0.1 | +2% | same |
| channel messages | 0.5 | 0.5 | +18% | same |
| analytics rf | 0.3 | 0.3 | +1% | same |
| analytics rf 24h | 0.3 | 0.3 | +4% | same |
| analytics topology | 22.2 | 10.1 | -54% | smaller answer |
| analytics topology 24h | 10.1 | 4.2 | -59% | smaller answer |
| analytics channels | 1.9 | 1.9 | -1% | same |
| analytics channels 24h | 0.4 | 0.4 | +1% | same |
| analytics hash sizes | 2.5 | 2.5 | -0% | same |
| analytics subpaths | 0.3 | 0.3 | -2% | same |
| analytics distance | 0.6 | 0.3 | -60% | same |
| neighbor graph | 0.4 | 0.3 | -29% | same |

## Warm p95 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 9.7 | 2.5 | -74% | within noise |
| packets grouped | 0.5 | 0.5 | +1% | same |
| packets of a node | 2.1 | 2.2 | +3% | same |
| packet detail | 0.5 | 0.5 | +5% | same |
| nodes | 0.4 | 0.4 | -8% | same |
| node detail | 8.6 | 4.0 | -53% | faster |
| node health | 1.9 | 1.9 | +1% | same |
| node analytics 7d | 33.2 | 35.5 | +7% | same |
| node paths | 429 | 391 | -9% | same |
| node reach 7d | 0.2 | 0.2 | -0% | same |
| node neighbors | 1.0 | 1.0 | +1% | same |
| bulk health | 1.5 | 1.5 | -0% | same |
| observers | 0.3 | 0.3 | -3% | same |
| channels | 0.2 | 0.2 | -9% | same |
| channel messages | 0.6 | 0.6 | +10% | same |
| analytics rf | 0.4 | 0.4 | +5% | same |
| analytics rf 24h | 0.4 | 0.4 | +1% | same |
| analytics topology | 29.6 | 11.7 | -60% | smaller answer |
| analytics topology 24h | 11.1 | 4.9 | -56% | within noise |
| analytics channels | 2.0 | 2.0 | -1% | same |
| analytics channels 24h | 0.4 | 0.5 | +8% | same |
| analytics hash sizes | 3.2 | 3.2 | -1% | same |
| analytics subpaths | 0.4 | 0.3 | -3% | same |
| analytics distance | 0.8 | 0.3 | -61% | same |
| neighbor graph | 0.5 | 0.4 | -20% | same |

## Answer size (KiB)

| Endpoint | Base | Head | Change |
|---|---:|---:|---:|
| packets | 58.5 | 60.5 | +3% |
| packets grouped | 44.2 | 44.2 | +0% |
| packets of a node | 75.6 | 77.6 | +3% |
| packet detail | 13.7 | 13.7 | +0% |
| nodes | 398.3 | 398.0 | -0% |
| node detail | 27.9 | 27.9 | -0% |
| node health | 32.6 | 33.2 | +2% |
| node analytics 7d | 125.7 | 125.5 | -0% |
| node paths | 63.3 | 63.3 | +0% |
| node reach 7d | 5.9 | 5.9 | +0% |
| node neighbors | 35.4 | 28.1 | -21% |
| bulk health | 18.4 | 18.2 | -1% |
| observers | 16.3 | 16.3 | +0% |
| channels | 1.9 | 1.9 | +0% |
| channel messages | 30.7 | 52.7 | +72% |
| analytics rf | 33.1 | 33.1 | +0% |
| analytics rf 24h | 18.4 | 18.4 | +0% |
| analytics topology | 2758.1 | 1286.8 | -53% |
| analytics topology 24h | 1263.8 | 527.9 | -58% |
| analytics channels | 166.6 | 166.6 | +0% |
| analytics channels 24h | 25.9 | 25.9 | -0% |
| analytics hash sizes | 586.9 | 586.9 | +0% |
| analytics subpaths | 13.7 | 15.6 | +14% |
| analytics distance | 63.5 | 59.1 | -7% |
| neighbor graph | 865.5 | 539.4 | -38% |

## Not ready at the first request

These answered 202, 429 or 503 first. Their cold time includes the wait for the first complete answer, asked for every 0.25 s.

- base, analytics distance

## Reading this report

Values are medians over the rounds. **Cold** is the first request for that URL after a server start; the operating system's file cache is not cleared, and the server precomputes some analytics itself, so those are already warm. **Warm** repeats the same request. "slower" and "faster" need a change of more than 10% and 1 ms (or MiB), with no overlap between the rounds of the two versions; "within noise" passed the first test and not the second. "smaller answer" was quicker, but returned over 5% less data, so it is not counted as faster.
