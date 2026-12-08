# Systems Performance roadmap

Brendan Gregg, *Systems Performance*, second edition: [publisher table of contents](https://www.informit.com/store/systems-performance-9780136821649). Six original mini-experiments per numbered chapter, 96 total, plus optional orientation. The numbered chapter and lesson names are the canonical paths relative to lessons/. Chapter targets are choices, not assumptions about deployed services.

At the beginning of each chapter choose one repo and operation, record it here, and verify tools/permissions. Setup can be a separate short session. Keep all core experiments independent of optional work. Repo links use https://github.com/nickstrad/ followed by the repository name.

## 01-introduction

**Target:** mini-gateway (selected). Follow an ordinary accepted query through queue, backend lease and sockets. Prerequisites: Bash, Git, coreutils, vmstat if available; no deployed gateway needed for synthetic exercises. [Netflix triage](https://netflixtechblog.com/linux-performance-analysis-in-60-000-milliseconds-accc10403c55).

1. `01-map-one-request` — Map request boundaries and waiting sites.
2. `02-elapsed-vs-cpu` — Compare elapsed, user and system time; client CPU is not server CPU.
3. `03-host-baseline` — Compare 15–30 seconds of vmstat and process activity at idle and during a small bounded workload. Find the largest change.
4. `04-operation-timing` — Time individual operations; count completions, failures and timeouts; identify timing boundaries.
5. `05-counters-profiles-traces` — Compare what a counter, stack profile and trace can answer; inspect one available signal.
6. `06-repeat-the-baseline` — Repeat and explain variation; identify the next experiment.

## 02-methodologies

**Provisional target:** mini-gateway; one ordinary accepted query through admission and the backend pool. Chapter 2 choices offered once at the end of Chapter 1 on December 7, 2026. Retain this target unless the learner explicitly chooses another; use a labeled bounded fixture if the real service is unavailable.

Candidates: mini-gateway (pool backlog), object-store (peer latency), systems-trinkets (queue/cache). Prerequisites: fixed workload, resource measure. [USE method](https://www.brendangregg.com/usemethod.html).

1. `01-test-a-hypothesis` — Hypothesis, alternative and discriminating observation.
2. `02-use-method` — Utilization, saturation, errors; interval and scope.
3. `03-concurrency-sweep` — Concurrency 1, 2, 4 within budget; throughput, queueing, latency.
4. `04-latency-distribution` — Sort durations or histogram; quantify sample count.
5. `05-littles-law` — Compare average in-flight work with throughput × mean response time in a steady interval.
6. `06-alternating-trials` — Alternate A/B, vary one setting; compare noise.

## 03-operating-systems

Candidates: backupctl (publishing), mini-gateway (socket lifecycle), lab-tools (host services). Prerequisites: procfs, ps, optional strace/lsof.

1. `01-process-identity` — Parent, threads, executable, host/container PID.
2. `02-system-calls` — Trace a short fixture and interpret three syscalls.
3. `03-file-descriptors` — Inspect owned process fd entries: files, pipes, sockets.
4. `04-namespaces-and-cgroups` — Compare isolation and accounting boundaries.
5. `05-running-and-waiting` — Compare process states and scheduling counters.
6. `06-graceful-shutdown` — Signal a disposable instance; listener and work completion.

## 04-observability-tools

Candidates: mini-gateway (queue telemetry), object-store (CSV/OTLP), backupctl (process counters). Prerequisites: verify active Collector receiver, exporter, backend, interval. [Google SRE monitoring](https://sre.google/sre-book/monitoring-distributed-systems/), [Collector configuration](https://opentelemetry.io/docs/collector/configuration/).

1. `01-counter-rates` — Two readings, reset check, matching scope and rate.
2. `02-sampling-intervals` — Compare short burst at two sampling intervals.
3. `03-collector-pipeline` — Trace one enabled signal through receiver, processor, exporter.
4. `04-verify-signal-delivery` — Locate one test operation's signal at destination.
5. `05-correlate-signals` — Align app latency with resource evidence and consider alternatives.
6. `06-observer-overhead` — Light versus heavier observation, compare workload and collector cost.

## 05-applications

Candidates: mini-gateway (pool waits), systems-trinkets (queues), mansio (Go/SQLite). Prerequisites: fixed request and available runtime timing/profiler. [AWS load shedding](https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/).

1. `01-operation-phases` — Time phases and account for overlap.
2. `02-queue-and-pool-waits` — Compare two modest concurrency levels.
3. `03-runtime-profiles` — Identify execution or wait site.
4. `04-warmup-and-cache` — Compare early and steady measurements.
5. `05-batch-size` — Change one batch/concurrency setting; successful throughput, latency, memory.
6. `06-measured-application-change` — Propose or reject a change; name regression workload.

## 06-cpus

Candidates: mini-gateway (Go workers), object-store (encoding/repair), systems-learnings (hashing/LSM). Prerequisites: lscpu, affinity, cgroup version/quota; short bounded worker. [Uber automaxprocs](https://github.com/uber-go/automaxprocs), [Go 1.25 runtime changes](https://go.dev/doc/go1.25#container-aware-gomaxprocs).

1. `01-cpu-capacity` — Logical CPUs, allowed set, quota.
2. `02-cpu-percentages` — One thread; thread, process, host denominators.
3. `03-runnable-delay` — Tiny worker sweep on one allowed CPU.
4. `04-cpu-throttling` — Disposable workload at two limits; cpu.stat deltas and units.
5. `05-context-switches` — Compare switches, CPU seconds and useful work.
6. `06-worker-budget` — Repeat reference workload with promising worker count/quota.

## 07-memory

Candidates: mini-gateway (heap/buffers), walfleet (SQLite cache), walflip (snapshot history). Prerequisites: meminfo, RSS, cgroups, PSI; capped allocations. [Meta memory offloading](https://engineering.fb.com/2022/06/20/data-infrastructure/transparent-memory-offloading-more-memory-at-a-fraction-of-the-cost-and-power/).

1. `01-memory-accounting` — Host available, cache, RSS, cgroup usage.
2. `02-page-faults` — Reserve and touch small range; compare virtual size/RSS/faults.
3. `03-go-heap-vs-rss` — Compare runtime heap and process RSS.
4. `04-memory-pressure` — PSI and memory.events during capped workload.
5. `05-oom-evidence` — Inspect a supplied OOM capture; connect cgroup, exit and Pod status.
6. `06-memory-budget` — Baseline/peak, headroom, untested workload.

## 08-file-systems

Candidates: backupctl (sync), systems-learnings (WAL/SSTables), walfleet (SQLite VFS). Prerequisites: small owned fixture, findmnt/df.

1. `01-path-to-mount` — Follow path to mount and filesystem.
2. `02-cache-and-reads` — Repeated reads and I/O evidence; cache uncertainty.
3. `03-metadata-cost` — Small files versus aggregate file.
4. `04-sync-boundary` — Buffered write versus explicit sync, disposable data only.
5. `05-storage-paths` — Compare two available paths and cache context.
6. `06-file-layout-tradeoff` — Choose batching/layout/sync policy with durability caveat.

## 09-disks

Candidates: backupctl (snapshot writes), systems-learnings (compaction), object-store (shards). Prerequisites: lsblk, iostat, optional fio; only small disposable regular files.

1. `01-device-topology` — Map filesystem to block device and hidden layers.
2. `02-disk-counters` — iostat operations, bytes, queue, latency, busy time.
3. `03-io-request-size` — Two request sizes, IOPS/throughput/latency.
4. `04-io-depth` — Requested versus achieved depth.
5. `05-correlate-io-latency` — Align app operation and device/filesystem evidence.
6. `06-storage-comparison` — Repeat informative comparison; explain access pattern and outstanding I/O.

## 10-network

Candidates: mini-gateway (two TCP connections), object-store (peers), systems-trinkets (pipelining). Prerequisites: ss/ip, bounded local client, isolated delay fixture. [Cloudflare packet processing](https://blog.cloudflare.com/how-to-receive-a-million-packets/).

1. `01-socket-path` — Listener, destination, interface, service hop.
2. `02-connection-reuse` — Setup versus response wait.
3. `03-socket-queues` — Sample send/receive queues and state.
4. `04-retransmissions` — Compare counter deltas, socket versus host scope.
5. `05-deadlines-and-delay` — Isolated test delay, deadline/cancellation, cleanup.
6. `06-connection-budget` — Compare reuse/pool/concurrency tradeoffs.

## 11-cloud-computing

Candidates: mini-gateway (host/Pod), object-store (logical peers), lab-tools (k3s/Collector). Prerequisites: inspect allocatable, requests/limits; disposable capped workload. [Kubernetes resources](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/).

1. `01-process-container-vm` — Compare kernel, namespaces and resource controls.
2. `02-requests-and-limits` — Predict and inspect scheduling versus cgroup enforcement.
3. `03-neighbor-interference` — Short capped neighbor, compare latency/pressure.
4. `04-native-vs-container` — Same operation, startup/storage/network path.
5. `05-instance-sizing` — Translate measured needs into candidate cloud specification.
6. `06-failure-domain-and-portability` — Single node limitations; what to rerun elsewhere.

## 12-benchmarking

Candidates: mini-gateway (offered vs successful), systems-learnings (operation counts), backupctl (snapshot fixture). Prerequisites: bounded driver, pinned dataset/build, raw samples.

1. `01-benchmark-design` — Decision, mix, warmup, success rule, interval.
2. `02-validate-the-driver` — Known fixture; counts, timeout and rates.
3. `03-open-vs-closed-loop` — Slow target; offered rate and coordinated omission.
4. `04-repeatable-ab-trials` — Alternate trials and show variation.
5. `05-load-generator-limits` — Client/server resource use; shifted bottleneck.
6. `06-reproducible-benchmark` — Package command, samples, revision and scoped conclusion.

## 13-perf

Candidates: mini-gateway, object-store, backupctl. Prerequisites: compatible perf, allowed events/symbols; saved capture if unavailable. [Meta Strobelight](https://engineering.fb.com/2025/01/21/production-engineering/strobelight-a-profiling-service-built-on-open-source-technology/).

1. `01-perf-availability` — Tiny perf stat run, permitted events and symbols.
2. `02-performance-counters` — Count events, inspect multiplexing.
3. `03-cpu-profile` — Short low-frequency sample; hot path.
4. `04-stack-cost` — Caller/callee, self versus inclusive costs.
5. `05-profile-comparison` — Before/after, work and elapsed time.
6. `06-on-cpu-vs-waiting` — Compare profile with wall-clock latency; next measurement.

## 14-ftrace

Candidates: backupctl, mini-gateway, walfleet. Prerequisites: tracefs, available events, permissions, isolated tracing instance or saved capture. [Kernel Ftrace](https://docs.kernel.org/trace/ftrace.html).

1. `01-tracepoint-discovery` — Choose event family/filter.
2. `02-filtered-event-capture` — Brief isolated trace, stop and release.
3. `03-wakeup-to-running` — Follow thread wakeup and switch; interval.
4. `04-request-timeline` — Align request marker and kernel events using compatible clock.
5. `05-function-graph` — Entry, return, duration and scope.
6. `06-explain-a-wait` — Timeline explanation and discriminating event.

## 15-bpf

Candidates: mini-gateway (socket waits), object-store (peer/file latency), backupctl (sync). Prerequisites: BPF permission/tracepoints, compatible bpftrace; capped keys; no weakening restrictions. [Meta Strobelight](https://engineering.fb.com/2025/01/21/production-engineering/strobelight-a-profiling-service-built-on-open-source-technology/).

1. `01-bpf-capabilities` — Discover available tracepoints and fields.
2. `02-count-events` — Filtered count, cross-check userspace.
3. `03-latency-histogram` — Start/end events, units, population.
4. `04-investigate-a-wait` — Scheduler, filesystem or network probe.
5. `05-probe-overhead` — Compare cost, event rate, output and map growth.
6. `06-reusable-probe-tool` — Go command design or implementation, bounded duration/cleanup.

## 16-case-study

Candidates: mini-gateway (latency), object-store (repair), systems-learnings (LSM). Prerequisites: real open question, bounded workload, pinned build.

1. `01-frame-the-problem` — Symptom, impact, alternatives, predicted evidence.
2. `02-reproduce-the-symptom` — Pinned build and bounded input.
3. `03-discriminate-causes` — Cheapest decisive measurement.
4. `04-change-one-factor` — Repeat baseline; correctness/errors/throughput.
5. `05-challenge-the-finding` — Workload variant, shifted cost or cache/client limits.
6. `06-write-the-investigation` — Reproducible blog draft and reusable diagnostic recipe.
