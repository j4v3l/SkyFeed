---
layout: default
title: Performance evidence
---

# Performance evidence

- Host: Apple M3 Pro, darwin/arm64, Go 1.27.0
- Date: 2026-08-27
- Samples: five Go benchmark runs unless noted; longer one-second samples were
  used for the state pipeline and seven samples for the mixed-rule/render paths

| Benchmark | Observed range | Allocations |
|---|---:|---:|
| Decode synthetic aircraft JSON | 5.239–5.399 µs/op | 2,795–2,796 B, 23 allocs |
| Normalize/publish 1,000 aircraft | 116.6–123.5 µs/op | 410,609–410,610 B, 22 allocs |
| Metadata-only immutable snapshot reuse | 142.5–165.5 ns/op | 768 B, 1 alloc |
| Distance/bearing | 70.92–72.62 ns/op | 0 B, 0 allocs |
| Evaluate 5,000 exact rules over 1,000 aircraft | 213.2–233.8 µs/op | 3,990–4,067 B, 6 allocs |
| Evaluate representative 5,000-rule mixed set over 1,000 aircraft | 7.947–8.459 ms/op | 2,048 B, 2 allocs |
| Evaluate 5,000 best-effort enrichment rules | 216.8–221.8 µs/op | 496 B, 2 allocs |
| Unique-ICAO churn (100 new aircraft/batch) | 49.00–50.31 µs/op | 90,872–90,927 B, 158–159 allocs |
| Combined replay pipeline | 350.0–453.6 µs/op (median 368.6 µs) | 410,879–410,915 B, 18 allocs |
| Render layered aircraft card | 1.547–1.813 µs/op | 1,088 B, 51 allocs |
| ADSBDB cache hit | 67.33–69.31 ns/op | 0 B, 0 allocs |
| SQLite rollup upsert | 22.60–24.41 µs/op | 448–449 B, 8 allocs |
| Publish one 1,000-aircraft feeder snapshot | 90.10–103.3 ns/op | 768 B, 1 alloc |
| Aggregate 100 feeders × 250 observations | 8.566–8.962 ms/op | 13,765,430–13,767,982 B, 75,818–75,829 allocs |
| Stress aggregate 100 feeders × 1,000 observations | 43.39–44.67 ms/op | 56,241,004–56,247,012 B, 309,412 allocs |

The measured means have substantial margin against the 25 ms snapshot and
10 ms rule targets, including the representative mixed rule set after compiled
callsign-prefix lookup replaced the linear scan. They are not presented as p99
evidence for the intended Raspberry Pi-class host. That release claim requires
the target-host run.

The 10× HTTP fixture replay published 100 snapshots in 9.942 seconds and the
50× replay published 100 in 2.110 seconds without queue accumulation. A
30-second, 10×, 1,000-aircraft soak completed 300 iterations with goroutines
1→1, file descriptors 5→5, and live heap 2,130,952→248,688 bytes after GC.
This is a smoke soak, not a substitute for the required 24-hour ARM64 run.

The 2026-08-27 replay rerun published 100 snapshots in 9.925 seconds at 10×
and 2.089 seconds at 50×. A separate 15-second, 100×-cadence rule-engine smoke
completed 1,500 iterations with goroutines 1→1, file descriptors 5→5, and live
heap 2,457,336→260,256 bytes after GC. Aggregate rebuilding is coalesced to at
most four times per second; emergency rules still run on each feeder
publication rather than waiting for the aggregate.

The wider, semantically correct report row makes one isolated SQLite upsert
slower than the earlier narrow row. This is accepted in [ADR 0009](adr/0009-provenance-and-rollup-batching.md):
15-second coalescing reduces expected report writes by about 93%, so aggregate
database work is lower while provenance and emergency-transition semantics are
correct.

PGO remains excluded under [ADR 0007](adr/0007-pgo-deferred.md): no
representative intended-host CPU profile exists yet.

## 2026-08-28 multi-feeder optimization

The measurements below compare the unchanged `v0.1.1` tree with the optimized
`dev` tree on the same Apple M3 Pro using eight samples and the official Go
`benchstat` tool (`golang.org/x/perf` revision `19be9d8e6c70`).

| Benchmark | v0.1.1 median | Optimized median | Change |
|---|---:|---:|---:|
| Normalize/publish 1,000 aircraft | 119.49 µs, 425.0 KiB | 99.73 µs, 104.4 KiB | 16.5% faster, 75.4% fewer bytes |
| Combined 1,000-aircraft replay | 444.9 µs, 441.5 KiB | 364.0 µs, 105.2 KiB | 18.2% faster, 76.2% fewer bytes |
| Heterogeneous 5,000-rule evaluation | 11.354 ms, 1,002 allocs | 9.193 ms, 2 allocs | 19.0% faster, 99.8% fewer allocations |
| Aggregate 100 × 250 observations | 10.623 ms, 13.144 MiB | 3.777 ms, 8.044 MiB | 64.5% faster, 38.8% fewer bytes |
| Aggregate 100 × 1,000 observations | 53.48 ms, 54.18 MiB | 21.62 ms, 32.67 MiB | 59.6% faster, 39.7% fewer bytes |

The 25,000-observation aggregate now uses a median 265 allocations per rebuild,
down from 75,904. The 100,000-observation stress case uses a median 4,256,
down from 312,257. Both retain immutable published snapshots; no memory still
reachable by readers is pooled or reused.

New representative coverage records:

- a generated 1,000-aircraft readsb payload decodes and normalizes in
  1.88–1.93 ms;
- the full 100-feeder pipeline (aggregate, rules, and accepted track sample)
  completes in 8.36–8.62 ms for 25,000 observations;
- four feeder rule evaluations complete in about 0.29 ms together, down from
  about 1.34 ms before per-scope locking; engine mutex contention is below 5%
  of the recorded contention profile;
- off-cycle track observations take about 5 ns with zero allocations;
- reusable agent encoding is 1.18–1.43 ms, decoding is 2.93–3.46 ms, and the
  signed SQLite-backed ingress path is about 3.32 ms for 1,000 aircraft.

The 10× and 50× HTTP replay reruns published 100 snapshots in 9.930 seconds and
2.085 seconds. A 10-second, 100×-cadence smoke soak completed 1,000 iterations
with goroutines 1→1, file descriptors 5→5, and no retained-heap growth after
GC. These results do not replace the required 24-hour soak on the intended
ARM64 deployment host.

## 2026-12-22 track retention

A full history holds 180 samples. A bounded circular buffer now reuses the
oldest slot and copies points in time order only for a reader or when the
buffer grows. Each track starts with at most 32 slots. Handoff history still
uses the separate 12-interval limit.

On Linux AMD64 with Go 1.27.5 and `GOMAXPROCS=4`, the same 5,000-aircraft
benchmark ran five times per revision for 500 samples per run. The window
fills during the benchmark, so the figures include initial allocations.

| Metric | Before | Circular buffer |
| --- | ---: | ---: |
| Median time per sample | 4.696 ms | 0.637 ms |
| Range across runs | 4.674–4.739 ms | 0.622–0.683 ms |
| Median allocated bytes per sample | 410,153 | 309,193 |

Reproduce the track benchmark and run the synthetic community exercise from
the repository root. The second command builds a test binary. GNU time reports
peak resident memory and user and system CPU time on Linux.

```sh
GOMAXPROCS=4 go test -run '^$' -count=5 -benchtime=500x -benchmem \
  -bench '^BenchmarkStoreObserveSampleFiveThousand$' ./internal/track
go build -o ./bin/community ./test/community
GOMAXPROCS=4 /usr/bin/time -v ./bin/community -duration 15m
```

The exercise publishes 100 simulated feeders with 250 observations each.
Adjacent feeders overlap by half, producing 12,625 distinct aircraft per
batch. It rebuilds the aggregate once a second, evaluates 500 watch rules,
samples tracks and checks delivery counts, handoff history and the 5,000-track
limit. It forces garbage collection once a minute to report live heap.
It omits HTTP, encoding, database writes, Discord and external providers.
Use the deployment host for the full-service ARM64 checks.

### Community exercise results

Both runs completed 900 batches in 15 minutes, with 5,000 tracks and one
application goroutine at completion. The Linux process figures use
`getrusage` on the compiled child, including user and system CPU time and
maximum resident set size. Each row is one run on the same AMD64 machine
with four Go processors. Build time is excluded.

| Track storage | CPU seconds | Peak RSS | Final file descriptors |
| --- | ---: | ---: | ---: |
| Previous slice implementation | 11.09 | 256.7 MiB | 6 |
| Bounded circular buffer | 9.87 | 188.6 MiB | 6 |

Peak RSS was 26.5% lower in the second run. Go heap growth while the track
window fills is expected. These results describe the synthetic pipeline only.
Use the [release checklist](release-readiness.md) for deployment acceptance.
