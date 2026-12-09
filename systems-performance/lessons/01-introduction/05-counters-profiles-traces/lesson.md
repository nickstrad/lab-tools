# Chapter 1, lesson 5 — Counters, profiles and traces

**Introduction | 5–8 minutes | mini-gateway.** Lesson 4 counted outcomes and measured request duration. Two successful requests can have nearly identical end-to-end latency while spending their time in entirely different stages.

**Predict:** If two requests each take about 0.6 seconds and both succeed, can their success counters and total latency reveal whether they waited for a backend lease or a backend response?

**Tools introduced:** No new executable. New use of [Bash grouped commands](../../../tools/index.md#bash) and [time for stage durations](../../../tools/index.md#time). Reused: [timeout](../../../tools/index.md#timeout), [sleep](../../../tools/index.md#sleep), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [/dev/zero](../../../tools/index.md#dev-zero), [/dev/null](../../../tools/index.md#dev-null).

## 1. Run two requests with the delay in different places

From the root of your lab-tools checkout on Ubuntu:

```bash
bash systems-performance/lessons/01-introduction/05-counters-profiles-traces/run.sh
```

The runner now sources the [shared request fixture](../../../shared/request-fixture.sh), extracted for Chapter 2's hypothesis experiment. The original invocation and cases are unchanged. See the [fixture entry](../../../tools/index.md#request-fixture) and [Bash source](../../../tools/index.md#bash).

No database, running gateway, sudo or installation is needed. The script checks prerequisites before work. It simulates two sequential requests. Each performs the same 8 MiB checksum, with one 0.6-second sleep placed in either the lease-wait or backend-response phase. The lease and backend names represent an illustrative application boundary, not actual PostgreSQL or pool activity.

Each case uses `timeout -k 1s 8s` to bound the child: eight seconds to initial termination and one additional second before forced termination if necessary. Bash's `time` times the wrapper and its child as a whole, then separately times each named phase within the child. `TIMEFORMAT` supplies a label and `%3R` prints elapsed seconds to three decimal places. The backend's grouped commands `{ sleep "$2"; head -c 8388608 /dev/zero | sha256sum; }` include both the simulated delay and checksum. The counter starts at zero per case, increments on entry and counts success only after the checksum completes.

## 2. Interpret three kinds of evidence

A smoke run in a separate Linux environment produced these values, in seconds:

| Request | Started / successful | Lease span | Backend span | Total |
| --- | --- | ---: | ---: | ---: |
| lease-slow | 1 / 1 | 0.601 | 0.016 | 0.620 |
| backend-slow | 1 / 1 | 0.001 | 0.613 | 0.616 |

Check that the digests match, both cases finish successfully, and the larger stage duration moves with the deliberate sleep. The overall timings need not be identical; startup, logging and scheduling account for differences. Stop if the script reports a failed case. Do not increase load to force an observation.

| Signal | Question it answers | What it cannot establish alone |
| --- | --- | --- |
| Counter | How many requests started or succeeded during the observed interval? | Which particular phase delayed an individual request |
| Stack profile | Which functions or call stacks account for sampled CPU, or where are goroutines waiting in a suitable waiting/stack profile? | A specific request's ordered timeline; CPU profiles generally miss sleeping time |
| Trace | Where did this request spend its elapsed time, and in what order did stages occur? | Why the backend was slow internally, unless finer spans or other evidence exist |

The script emits actual counter values and a simple, local span-duration log. The labels associate each pair of sequential spans with its enclosing request; this is a minimal trace-like timing exercise, not a distributed trace exporter or Go execution trace. No stack profile is collected today. For example, a Go CPU profile would likely show hashing rather than the artificial sleep, whereas a goroutine stack snapshot taken during that sleep could show the waiting call stack. Neither proves the same request caused a production incident.

The answer to the prediction is **no**: the outcome counters and total duration are nearly indistinguishable. The named phase timings reveal the deliberate difference.

## 3. Apply it to mini-gateway

Start with request counts and successful-response latency to detect a symptom. Use spans around backend lease acquisition and backend response to locate the delay. If lease wait dominates, inspect pool occupancy and lease-holding transactions; if backend response dominates, investigate the socket and database. Use an appropriate CPU or wait profile to investigate code/resource cost at the implicated process. The example stages are serial; in a real service spans can overlap, so do not sum arbitrary span durations as request latency.

Google's [SRE monitoring chapter](https://sre.google/sre-book/monitoring-distributed-systems/) distinguishes user-visible symptoms from internal causes and uses latency, traffic, errors and saturation to guide triage. The [Go diagnostics guide](https://go.dev/doc/diagnostics) explains when profiles and traces answer different questions.

**Cleanup:** No files, listeners or services are created. Each child has a deadline; if interrupted, allow the bounded child to finish. No telemetry pipeline or actual gateway is accessed.

[Optional follow-up](optional.md)
