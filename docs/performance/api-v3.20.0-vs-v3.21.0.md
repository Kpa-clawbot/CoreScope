# API benchmark: v3.20.0 vs v3.21.0

**3 slower, 4 faster, 0 failed**, 7 quicker with a smaller answer, 11 within noise, 52 unchanged.

| | Base | Head |
|---|---|---|
| Ref | `v3.20.0` | `v3.21.0` |
| Commit | `7056993a4d196abe80a938f234119b973c8b0ab0` | `1559e050a82059f89c7720c082703e8e37937aec` |

- Date: 2026-12-19 22:14 UTC
- Machine: Windows-11-10.0.26300-SP0, Intel64 Family 6 Model 186 Stepping 3, GenuineIntel, 12 logical CPUs
- Toolchain: go version go1.26.1 windows/amd64, Python 3.14.3
- Dataset: seed 1, 50000 packets, 500000 observations, 2000 nodes, 30 observers, 7 days
- Runs: 5 rounds per version in alternating order, 30 warm requests per endpoint per round, one request at a time
- Rounds where the server was still busy when measuring began: base 0, head 0

## Process

| Metric | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| Startup (ms) | 6896 | 5317 | -23% | faster |
| Peak memory (MiB) | 1001 | 754 | -25% | faster |

## Cold (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 16.9 | 22.5 | +33% | within noise |
| packets grouped | 7.8 | 7.9 | +2% | same |
| packets of a node | 6.1 | 4.1 | -32% | within noise |
| packet detail | 0.9 | 1.0 | +11% | same |
| nodes | 12.6 | 8.1 | -36% | within noise |
| node detail | 6.4 | 4.9 | -24% | within noise |
| node health | 2.6 | 2.5 | -4% | same |
| node analytics 7d | 26.3 | 68.7 | +162% | slower |
| node paths | 318 | 387 | +22% | slower |
| node reach 7d | 468 | 499 | +6% | same |
| node neighbors | 1.0 | 0.9 | -8% | same |
| bulk health | 1.9 | 1.9 | +1% | same |
| observers | 775 | 736 | -5% | same |
| channels | 51.3 | 59.9 | +17% | within noise |
| channel messages | 8.5 | 11.2 | +33% | within noise |
| analytics rf | 0.6 | 0.6 | -8% | same |
| analytics rf 24h | 31.9 | 32.6 | +2% | same |
| analytics topology | 36.3 | 14.8 | -59% | smaller answer |
| analytics topology 24h | 254 | 22.3 | -91% | smaller answer |
| analytics channels | 1.8 | 1.9 | +10% | same |
| analytics channels 24h | 10.0 | 9.3 | -8% | same |
| analytics hash sizes | 3.3 | 3.3 | +0% | same |
| analytics subpaths | 455 | 23.8 | -95% | faster |
| analytics distance | 756 | 0.4 | -100% | smaller answer |
| neighbor graph | 0.9 | 0.5 | -51% | same |

## Warm p50 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 3.3 | 3.4 | +5% | same |
| packets grouped | 0.6 | 0.6 | -1% | same |
| packets of a node | 3.0 | 3.5 | +16% | same |
| packet detail | 0.6 | 0.6 | -2% | same |
| nodes | 0.5 | 0.5 | -12% | same |
| node detail | 5.5 | 3.9 | -29% | faster |
| node health | 2.4 | 2.5 | +5% | same |
| node analytics 7d | 26.9 | 25.9 | -4% | same |
| node paths | 321 | 380 | +18% | slower |
| node reach 7d | 0.2 | 0.1 | -30% | same |
| node neighbors | 0.9 | 0.8 | -13% | same |
| bulk health | 1.1 | 1.4 | +26% | same |
| observers | 0.2 | 0.3 | +8% | same |
| channels | 0.2 | 0.2 | +14% | same |
| channel messages | 0.4 | 0.8 | +72% | same |
| analytics rf | 0.5 | 0.5 | +3% | same |
| analytics rf 24h | 0.4 | 0.4 | +3% | same |
| analytics topology | 22.4 | 9.3 | -58% | smaller answer |
| analytics topology 24h | 9.7 | 3.3 | -66% | smaller answer |
| analytics channels | 1.5 | 1.5 | -0% | same |
| analytics channels 24h | 0.5 | 0.4 | -9% | same |
| analytics hash sizes | 2.6 | 2.7 | +1% | same |
| analytics subpaths | 0.3 | 0.3 | +5% | same |
| analytics distance | 0.6 | 0.4 | -34% | same |
| neighbor graph | 0.9 | 0.6 | -39% | same |

## Warm p95 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 5.7 | 6.7 | +18% | within noise |
| packets grouped | 0.8 | 0.9 | +7% | same |
| packets of a node | 6.4 | 5.8 | -10% | same |
| packet detail | 1.4 | 1.2 | -16% | same |
| nodes | 0.8 | 0.7 | -10% | same |
| node detail | 8.8 | 5.5 | -38% | within noise |
| node health | 4.4 | 5.1 | +16% | same |
| node analytics 7d | 34.6 | 42.6 | +23% | within noise |
| node paths | 386 | 485 | +26% | within noise |
| node reach 7d | 0.3 | 0.3 | -18% | same |
| node neighbors | 1.4 | 1.1 | -22% | same |
| bulk health | 2.1 | 2.2 | +7% | same |
| observers | 0.4 | 0.4 | -1% | same |
| channels | 0.3 | 0.4 | +22% | same |
| channel messages | 0.6 | 0.9 | +42% | same |
| analytics rf | 0.7 | 0.7 | -1% | same |
| analytics rf 24h | 0.6 | 0.6 | -1% | same |
| analytics topology | 43.7 | 30.2 | -31% | smaller answer |
| analytics topology 24h | 26.3 | 5.4 | -79% | smaller answer |
| analytics channels | 2.4 | 2.5 | +3% | same |
| analytics channels 24h | 0.7 | 0.7 | -6% | same |
| analytics hash sizes | 4.8 | 4.1 | -13% | same |
| analytics subpaths | 0.5 | 0.5 | -3% | same |
| analytics distance | 1.0 | 0.5 | -47% | same |
| neighbor graph | 12.1 | 0.9 | -92% | within noise |

## Answer size (KiB)

| Endpoint | Base | Head | Change |
|---|---:|---:|---:|
| packets | 45.4 | 47.4 | +4% |
| packets grouped | 44.2 | 44.2 | +0% |
| packets of a node | 48.9 | 50.9 | +4% |
| packet detail | 13.7 | 13.7 | +0% |
| nodes | 384.9 | 398.0 | +3% |
| node detail | 27.9 | 27.9 | +0% |
| node health | 21.7 | 22.3 | +3% |
| node analytics 7d | 125.7 | 125.5 | -0% |
| node paths | 64.8 | 65.2 | +1% |
| node reach 7d | 5.9 | 5.9 | +0% |
| node neighbors | 35.4 | 28.1 | -21% |
| bulk health | 18.4 | 18.2 | -1% |
| observers | 16.3 | 16.3 | +0% |
| channels | 1.9 | 1.9 | +0% |
| channel messages | 30.7 | 52.7 | +72% |
| analytics rf | 33.1 | 33.1 | +0% |
| analytics rf 24h | 18.4 | 18.4 | -0% |
| analytics topology | 2758.1 | 1286.8 | -53% |
| analytics topology 24h | 1263.8 | 527.9 | -58% |
| analytics channels | 166.7 | 166.7 | +0% |
| analytics channels 24h | 26.0 | 26.0 | -0% |
| analytics hash sizes | 586.9 | 586.9 | +0% |
| analytics subpaths | 13.7 | 15.6 | +14% |
| analytics distance | 63.5 | 59.1 | -7% |
| neighbor graph | 865.5 | 539.4 | -38% |

## Not ready at the first request

These answered 202, 429 or 503 first. Their cold time includes the wait for the first complete answer, asked for every 0.25 s.

- base, analytics distance

## Reading this report

Values are medians over the rounds. **Cold** is the first request for that URL after a server start; the operating system's file cache is not cleared, and the server precomputes some analytics itself, so those are already warm. **Warm** repeats the same request. "slower" and "faster" need a change of more than 10% and 1 ms (or MiB), with no overlap between the rounds of the two versions; "within noise" passed the first test and not the second. "smaller answer" was quicker, but returned over 5% less data, so it is not counted as faster.
