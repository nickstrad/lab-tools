# Chapter 2, lesson 3 — Concurrency sweep

**Methodologies | 5–8 minutes | mini-gateway (provisional).** Last lesson showed why mean pool occupancy can conceal queued and rejected requests. Today vary client concurrency against a fixed-size pool and measure successful throughput and waiting together.

**Predict:** When the pool has only two leases, will going from two to four concurrent clients double throughput again, or mainly increase waiting?

**Tools introduced:** [Go concurrency](../../../tools/index.md#go-concurrency), [shared Go fixture runner](../../../tools/index.md#go-fixture-runner). Reused [Go CLI](../../../tools/index.md#go-cli), [Go time package](../../../tools/index.md#go-time-package), [Bash](../../../tools/index.md#bash), [timeout](../../../tools/index.md#timeout), [/dev/null](../../../tools/index.md#dev-null).

## 1. Run one controlled sweep

From the root of lab-tools on Ubuntu:

```bash
bash systems-performance/lessons/02-methodologies/03-concurrency-sweep/run.sh
```

Requires a local Go toolchain, Bash and GNU timeout. If Go is missing, see the [official installation guide](https://go.dev/doc/install) separately. No external modules, actual database, gateway, telemetry or sudo needed. The [runner](run.sh) sources [shared/run-go-fixture.sh](../../../shared/run-go-fixture.sh), extracted from the prior USE runner. That earlier lesson still works unchanged from the caller's perspective. Bash's source makes the function available locally; the helper checks prerequisites and runs `go run -p=2` with a local toolchain, dependency downloads disabled and GOMAXPROCS=2. The build parallelism flag and runtime setting limit build tasks and simultaneous execution of Go code, not the number of in-flight requests. `timeout -k 2s 90s` bounds compile plus execution with a two-second termination grace. The measured trials themselves take about 2.4 seconds.

In [main.go](main.go), each trial has 12 identical requests, two available leases and a 100 ms simulated backend service time. One, two, then four goroutines act as closed-loop clients: each submits its next request only after its previous one completes. A buffered channel of capacity two acts as the lease limit. Sending to it blocks when full; a receive releases a slot. Each request measures from just before acquisition to just after release, and records the acquisition delay separately. The start channel releases the clients together; WaitGroup waits for all of them to finish. The workload sleeps rather than consuming substantial CPU; no real network or disk service is exercised.

## 2. Compare successful throughput and delay

Actual smoke-test measurements on a separate Linux environment (Go 1.23.2), not your host:

| Clients | Completed | Elapsed (ms) | Successful req/s | Mean wait (ms) | Max wait (ms) | Mean latency (ms) |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 12 | 1203.5 | 9.97 | 0.00 | 0.00 | 100.29 |
| 2 | 12 | 601.9 | 19.94 | 0.00 | 0.00 | 100.30 |
| 4 | 12 | 602.4 | 19.92 | 83.68 | 100.91 | 184.07 |

First confirm 12 completions in each row and a successful script exit. The fixture validates its samples; it deliberately has no rejection path or per-request deadline. A wrapper timeout or failure invalidates the run, rather than counting unfinished work as success.

Throughput = completed / elapsed seconds, where the trial clock spans the start signal through completion of all workers. Mean wait = sum of acquisition delays / completed. The waiting measurement includes channel operation and scheduling overhead; a displayed 0.00 is rounded, not proof of zero cost. Mean latency includes that wait, simulated service and release overhead. Max wait is one observation, not a percentile.

With one client, only one lease is used: roughly 10 requests/s. Two clients use both slots: roughly 20 requests/s. Four clients cannot increase the pool's theoretical service capacity (2 / 0.1 seconds = 20 requests/s); more time is spent waiting instead. At most four requests can be outstanding in this fixture, including those holding leases. It is not the finite waiting-slot/rejection model from yesterday. Real timers and scheduling vary, and the 12-request trials include startup and drain, so do not treat a tiny difference between the two fastest rows as a performance regression.

## 3. Apply the result to mini-gateway

If real query concurrency rises while successful throughput flattens and lease wait grows, the pool or something holding its leases deserves investigation. Measure backend response time, query mix and admission errors before deciding to resize the pool. More PostgreSQL connections can move the bottleneck downstream. A closed-loop generator also reduces its offered rate as latency rises; it does not model independent arrivals under overload. Amazon's [load-shedding article](https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/) distinguishes delivered useful work from excess offered load. That is why successful completions matter as much as latency.

**Cleanup:** The fixture exits after 36 total requests, with no services, listeners, records or output files. Leave Go's normal shared build cache alone. The runner's deadline covers its owned child processes. No settings of your real pool are changed.

[Optional follow-up](optional.md)
