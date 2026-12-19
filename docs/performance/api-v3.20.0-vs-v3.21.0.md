# API benchmark: v3.20.0 vs v3.21.0

**3 slower, 11 faster, 0 failed**, 16 within noise, 47 unchanged.

| | Base | Head |
|---|---|---|
| Ref | `v3.20.0` | `v3.21.0` |
| Commit | `7056993a4d196abe80a938f234119b973c8b0ab0` | `1559e050a82059f89c7720c082703e8e37937aec` |

- Date: 2026-12-19 21:54 UTC
- Machine: Windows-11-10.0.26300-SP0, Intel64 Family 6 Model 186 Stepping 3, GenuineIntel, 12 logical CPUs
- Toolchain: go version go1.26.1 windows/amd64, Python 3.14.3
- Dataset: seed 1, 50000 packets, 500000 observations, 2000 nodes, 30 observers, 7 days
- Runs: 5 rounds per version in alternating order, 30 warm requests per endpoint per round, one request at a time
- Rounds where the server was still busy when measuring began: base 0, head 0

## Process

| Metric | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| Startup (ms) | 6938 | 5862 | -16% | faster |
| Peak memory (MiB) | 989 | 766 | -23% | faster |

## Cold (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 6.2 | 4.3 | -30% | within noise |
| packets grouped | 8.7 | 9.3 | +6% | same |
| packets of a node | 3.6 | 3.7 | +2% | same |
| packet detail | 1.6 | 1.3 | -22% | same |
| nodes | 10.7 | 13.3 | +24% | within noise |
| node detail | 6.2 | 4.4 | -29% | within noise |
| node health | 4.0 | 2.9 | -29% | within noise |
| node analytics 7d | 35.3 | 94.5 | +168% | slower |
| node paths | 360 | 433 | +20% | within noise |
| node reach 7d | 500 | 531 | +6% | same |
| node neighbors | 1.4 | 1.0 | -26% | same |
| bulk health | 2.8 | 2.8 | -1% | same |
| observers | 824 | 810 | -2% | same |
| channels | 49.4 | 49.7 | +1% | same |
| channel messages | 8.1 | 9.5 | +17% | within noise |
| analytics rf | 0.4 | 0.4 | -2% | same |
| analytics rf 24h | 34.5 | 22.6 | -34% | within noise |
| analytics topology | 26.6 | 12.2 | -54% | within noise |
| analytics topology 24h | 262 | 22.8 | -91% | faster |
| analytics channels | 1.8 | 1.7 | -6% | same |
| analytics channels 24h | 9.8 | 13.5 | +37% | within noise |
| analytics hash sizes | 3.0 | 3.1 | +2% | same |
| analytics subpaths | 457 | 24.4 | -95% | faster |
| analytics distance | 2.2 | 0.5 | -79% | faster |
| neighbor graph | 0.9 | 0.5 | -46% | same |

## Warm p50 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 3.8 | 3.2 | -15% | same |
| packets grouped | 0.5 | 0.7 | +20% | same |
| packets of a node | 4.3 | 3.0 | -31% | within noise |
| packet detail | 1.1 | 0.7 | -32% | same |
| nodes | 0.5 | 0.5 | -3% | same |
| node detail | 6.0 | 3.9 | -36% | faster |
| node health | 2.8 | 2.6 | -7% | same |
| node analytics 7d | 27.8 | 31.9 | +15% | within noise |
| node paths | 343 | 406 | +18% | slower |
| node reach 7d | 0.2 | 0.2 | -29% | same |
| node neighbors | 1.1 | 0.9 | -21% | same |
| bulk health | 1.8 | 1.4 | -21% | same |
| observers | 0.3 | 0.2 | -9% | same |
| channels | 0.2 | 0.2 | -22% | same |
| channel messages | 0.6 | 0.5 | -11% | same |
| analytics rf | 0.5 | 0.4 | -8% | same |
| analytics rf 24h | 0.3 | 0.4 | +21% | same |
| analytics topology | 24.7 | 10.3 | -58% | faster |
| analytics topology 24h | 9.7 | 3.7 | -62% | faster |
| analytics channels | 1.6 | 1.6 | +1% | same |
| analytics channels 24h | 0.5 | 0.4 | -20% | same |
| analytics hash sizes | 2.8 | 2.7 | -2% | same |
| analytics subpaths | 0.3 | 0.3 | +6% | same |
| analytics distance | 0.7 | 0.4 | -47% | same |
| neighbor graph | 1.0 | 0.6 | -40% | same |

## Warm p95 (ms)

| Endpoint | Base | Head | Change | Verdict |
|---|---:|---:|---:|---|
| packets | 11.5 | 5.1 | -56% | within noise |
| packets grouped | 0.9 | 0.8 | -3% | same |
| packets of a node | 7.8 | 5.7 | -27% | within noise |
| packet detail | 1.3 | 1.4 | +5% | same |
| nodes | 0.8 | 0.7 | -7% | same |
| node detail | 9.1 | 5.0 | -45% | faster |
| node health | 4.7 | 6.3 | +34% | within noise |
| node analytics 7d | 48.3 | 49.7 | +3% | same |
| node paths | 419 | 480 | +15% | slower |
| node reach 7d | 0.4 | 0.4 | +0% | same |
| node neighbors | 1.3 | 1.3 | +2% | same |
| bulk health | 2.5 | 2.2 | -13% | same |
| observers | 0.3 | 0.4 | +11% | same |
| channels | 0.3 | 0.3 | +5% | same |
| channel messages | 0.8 | 0.8 | +4% | same |
| analytics rf | 0.7 | 0.6 | -12% | same |
| analytics rf 24h | 0.6 | 0.5 | -4% | same |
| analytics topology | 48.2 | 33.4 | -31% | faster |
| analytics topology 24h | 31.9 | 6.7 | -79% | faster |
| analytics channels | 2.7 | 2.6 | -6% | same |
| analytics channels 24h | 0.7 | 0.7 | -0% | same |
| analytics hash sizes | 9.7 | 4.3 | -55% | within noise |
| analytics subpaths | 0.6 | 0.5 | -14% | same |
| analytics distance | 1.2 | 0.5 | -54% | same |
| neighbor graph | 11.7 | 0.9 | -93% | within noise |

## Not ready at the first request

These answered 202, 429 or 503 first. Their cold time is that of the first complete answer, so it leaves out the work done in the background.

- base, analytics distance

## Reading this report

Values are medians over the rounds. **Cold** is the first request for that URL after a server start; the operating system's file cache is not cleared, and the server precomputes some analytics itself, so those are already warm. **Warm** repeats the same request. "slower" and "faster" need a change of more than 10% and 1 ms (or MiB), with no overlap between the rounds of the two versions; "within noise" passed the first test and not the second.
