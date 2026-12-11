# Chapter 2, lesson 2 — USE method

**Methodologies | 5–8 minutes | mini-gateway (provisional).** Last lesson isolated lease wait from backend response time. Today examine the lease pool as a resource: averaging its occupancy can hide requests that waited or were rejected.

**Predict:** Four requests arrive either one at a time or all in one burst. With one backend lease and one waiting slot, can the burst have LOWER average lease utilization but more saturation and errors?

**Tools introduced:** [Go CLI](../../../tools/index.md#go-cli) and [Go time package](../../../tools/index.md#go-time-package). The runner now uses the [shared Go fixture runner](../../../tools/index.md#go-fixture-runner), extracted in [Concurrency sweep](../03-concurrency-sweep/lesson.md). Reused [Bash](../../../tools/index.md#bash), [timeout](../../../tools/index.md#timeout) and [/dev/null](../../../tools/index.md#dev-null).

## 1. Run two arrival patterns against the same resource

From the root of lab-tools on Ubuntu:

```bash
bash systems-performance/lessons/02-methodologies/02-use-method/run.sh
```

Prerequisites: Bash, GNU timeout and a working local Go toolchain. The runner checks for the commands first. If Go is missing, use the [official Go installation guide](https://go.dev/doc/install) separately before continuing. No gateway, PostgreSQL, telemetry, sudo or external dependency is needed. The runner sources [the shared helper](../../../shared/run-go-fixture.sh), which compiles [main.go](main.go) with `go run -p=2` (at most two concurrent build tasks) and limits the Go runtime to two logical processors with GOMAXPROCS. Local toolchain only; module downloads disabled. `timeout -k 2s 90s` allows for a cold build, then terminates the owned process group if necessary. The experiment itself takes about three seconds.

The fixture is a serial admission model with real elapsed timings, not a production connection pool:

- Capacity: one active lease, one waiting position. Each accepted operation holds the lease for approximately 150 ms using Go's time.Sleep. This represents a held connection, not CPU work.
- Spaced: four single arrivals with idle gaps of 150 ms after each completed operation except the last.
- Burst: four arrivals admitted as a batch before service begins; one gets the lease, one is queued, and the other two receive intentional admission rejections.
- Both observation windows target 1,500 ms and include idle time; actual measured window is the denominator. If scheduling causes a large overrun the program reports it. The offered count, capacity, service duration and target window stay fixed; only arrival pattern changes. The spaced pattern is completion-paced, not an independent open-loop load generator.

## 2. Ask USE questions for the lease pool

Brendan Gregg's [USE method](https://www.brendangregg.com/usemethod.html) begins by checking utilization, saturation and errors for each resource. Here the resource is a software limit (one lease), not the host CPU.

Actual smoke-test values from a separate Linux environment, not your machine:

| Signal | Spaced | Burst |
| --- | ---: | ---: |
| Window (ms) | 1500.6 | 1502.0 |
| Busy lease time (ms) | 602.3 | 300.8 |
| Utilization (%) | 40.1 | 20.0 |
| Peak waiting requests | 0 | 1 |
| Requests that waited | 0 | 1 |
| Total queue wait (ms) | 0.0 | 150.4 |
| Admission rejections | 0 | 2 |
| Completed / offered | 4/4 | 2/4 |

- **Utilization:** `100 * busy_ms / window_ms`. This measures the share of the observed interval that the single lease was held. For a fixed pool of N equivalent slots, use the sum of their held durations divided by N times the observation interval. Neither number is CPU usage.
- **Saturation:** peak number of admitted requests waiting for capacity, plus total wait of those queued requests. Peak is an event-derived count, not an average or a sampled gauge. The wait total excludes rejected requests; zero queued wait does not prove zero unmet demand.
- **Errors:** count intentional admission rejections (not backend failures), alongside offered and completed counts. Check offered = completed + rejected in these drained windows. A successful process exit means the fixture behaved as expected, not that all simulated requests succeeded.

The burst has LOWER average occupancy because half its requests never acquired a lease. Yet it had a full waiting queue, a measurable wait and two rejected requests. The lease was fully occupied during its busy period. The average alone misses this short bottleneck; the three signals together reveal it. Check the actual interval and scope before comparing; rerun if there is an overrun warning.

## 3. Apply the method to mini-gateway

For a real pool, identify evidence for leased-slot time over capacity, queue depth and lease wait, and admission errors/timeouts separately. Align those measurements to the same pool or shard and interval; if an actual metric is absent, mark it unknown. Also track successful query rate. Do not equate a low CPU chart or low mean pool occupancy with spare capacity at every instant. A larger pool may shift saturation to PostgreSQL. Today no live service metrics or real queue concurrency were measured.

Amazon describes overload protection by rejecting excess work to preserve useful successful responses in its [load-shedding engineering article](https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/). Our tiny fixture demonstrates only the admission-accounting principle, not its production effectiveness.

**Cleanup:** no services, sockets, database records or experiment output files. Go may populate its normal local build cache; leave that shared cache alone. The finite runner owns its child processes and sets a deadline. No host configuration is altered.

[Optional follow-up](optional.md)
