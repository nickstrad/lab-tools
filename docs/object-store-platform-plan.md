# Object Store platform integration plan

Inventory: 2026-12-02 UTC, `nickstrad/object-store` at
`f83b36810e34f1b7086549e0e58b78602ba7a6dd`, fresh clean checkout at
`/home/nick/Software/object-store`. This is a source inspection and plan;
no application files changed, no application builds/tests/campaigns ran, and
no live deployment is claimed. Nick retains Object Store landing authority.
Updated for Nick’s OTel SDK → Collector → VictoriaMetrics ruling on 2026-12-02.
This changes the planned telemetry path only; no app or cluster changes occurred.
The common campaign contract, host-wide budgets and sequencing live in
[the cross-repository plan](home-lab-platform-plan.md).

## What exists and what needs work

| Area | Existing source evidence | Platform work |
| --- | --- | --- |
| Toolchain | `go.mod`: Go 1.26.0, toolchain go1.26.11; Rapid 1.3.0; Cobra/pflag limited to objctl | Pin 1.26.11 compiler/image digest initially; preserve protocol standard-library and determinism gates |
| Development images | `Dockerfile`: digest-pinned Go 1.26.11 Bookworm, dev shell, compiler, Git, jq, Python, curl, SQLite headers; optional DuckDB 2.0.0; `compose.yaml` mounts source and runs `go run` | Separate compiled non-root runtime and source-containing test-runner images; neither current Docker target is a production image |
| Simulation CLI | `cmd/objsim/{main,scenarios}.go`, `internal/sim/simtoy/simtoy.go`: one named scenario and one int64 seed, event/state digests and failure replay | Useful runner smoke, but currently only toy-chaos scenarios are registered; full-store sweeps must use existing Go test interfaces |
| Store simulation | `internal/sim/simtest/{seeds,determinism}.go`, `test/e2e/harness_test.go` and E1–E8 scenarios | Map native seed environments, pinned regression seeds, subtests and full event logs into durable per-shard results |
| Properties/fuzz | Rapid properties including `TestPropRoundTrip`; native targets including `FuzzGF256`, `FuzzErasureCoding`, `FuzzClusterNemesis` | Bounded cases/time/workers; preserve Rapid failure records, explicit schedules, fuzz corpus and exact replay commands |
| Real-process tests | `test/e2e/{realcluster,tierr,objctl}_test.go`: opt-in `E2E_TIER_R=1`; tests build real binaries, use private temp data and loopback ports | Run in dedicated runner Jobs with sufficient memory and compiler/CGO for race binaries; avoid Docker-in-Docker and host mounts |
| Operations | `cmd/objctl/root.go`: health, members, buckets, object reads/writes, conditions, quotas, migrations; `--addr`, `--json`, `--timeout` | Reuse commands in thin operational scripts; add a narrow probe command if needed rather than making every image contain curl/jq |
| Load | `cmd/objload`, `internal/objload`: indefinite or finite open-loop load, bounded workers/keys/buckets/payloads, two mixes, seed and missed-arrival reports | Phase scheduling and durable machine-readable summaries/metrics; exit 0 alone is not a workload quality verdict |
| Telemetry | `docs/observability.md`, `internal/metrics/catalogue.go`: 83 bounded descriptors, OTLP/HTTP, direct Prometheus, CSV; one adapter/process | Add an OTel SDK adapter at the runtime boundary; send only to shared Collector, which exports to VictoriaMetrics; preserve metric names, stable identities, CSV and freshness |
| Packaging/canary | Compose development topology and local observability stack; no portable Kubernetes base or continuous independent canary found | Three stable peers with PVCs; clarify peer address refresh and health semantics; add objcanary using a separate expected-state ledger |

## Campaign commands and exact mapping

The following commands are verified against source, **not executed in this
mission**. Run them inside a future immutable runner image at the inventoried
revision, from its source root. `/results` is a persistent evidence mount;
`/results/shard-000` must be unique per shard/attempt. Select `GOMAXPROCS=1` or
2 and Go `-p 1`/`-parallel 1` initially so package and subtest concurrency do
not multiply the Kubernetes Job concurrency.

```sh
# CLI smoke only; these are toy-network scenarios, not the full object store.
objsim -list
objsim -scenario toy-chaos-100 -seed 3

# Small complete per-test seed sweep, then expand only after calibration.
E2E_FULL_SEEDS=1 DST_SEEDS=10 DST_SEED_BASE=1 \
  DST_ARTIFACTS=/results/shard-000/eventlogs GOMAXPROCS=1 \
  go test ./test/e2e -run '^TestE1MultiRegionPutGetS$' \
  -count=1 -p 1 -parallel 1 -timeout 10m -json

# Explicit single-seed replay. Prefer the exact emitted REPLAY line when failing.
DST_ARTIFACTS=/results/replay/eventlogs GOMAXPROCS=1 \
  go test ./test/e2e -run '^TestE1MultiRegionPutGetS$' \
  -seed=3 -count=1 -p 1 -parallel 1 -timeout 10m

# Rapid smoke; scale 100 to 2,000 checks, then to a bounded longer campaign.
GOMAXPROCS=1 go test ./internal/erasure -run '^TestPropRoundTrip$' \
  -rapid.checks=100 -rapid.seed=3 -count=1 -p 1 -timeout 10m

# One native fuzz target, separate mode from properties/race/benchmarks.
GOMAXPROCS=1 go test ./internal/erasure -run '^$' -fuzz '^FuzzGF256$' \
  -fuzztime=5m -fuzzminimizetime=5s -parallel=1 -p 1 -timeout=7m

# A finite real-process profile; selected tests must run, never silently skip.
E2E_TIER_R=1 GOMAXPROCS=2 go test ./test/e2e \
  -run '^TestObjctlModelTierR$' -count=1 -p 1 -parallel 1 -v -timeout 20m
```

The submitter captures stdout/stderr and exit status without losing the test
status through a `tee` pipeline. Use `go test -json` event records to count
actual passed/failed/skipped seed subtests; preserve the raw stream. CLI
`objsim` returns 0 for success/help/list, 1 for verification failure, 2 for
invalid flags/scenario. Do not count help/list as seed coverage. The CLI
prints event/state SHA-256 digests and a log tail on failure; full-store
`simtest` additionally writes full logs when `DST_ARTIFACTS` is set, plus PIN
and exact anchored REPLAY lines. Require artifact writes to succeed before
accepting a complete evidence bundle; test failure still stays failed if
artifact collection also fails.

`simtest.Seeds` selects explicit `-seed` first, then `DST_SEED`, otherwise
ordered deduplicated package-local `testdata/seeds.txt` plus `DST_SEEDS`
consecutive seeds starting at `DST_SEED_BASE` (defaults three from one).
Validate positive counts and int64 range overflow in the submitter. A manifest
range is not automatically the actual coverage: pinned seeds add coverage,
and end-to-end tests normally take scenario-specific fractions of unpinned
seeds. `E2E_FULL_SEEDS=1` bypasses that sharing. The end-to-end harness itself
uses four subtest shards selected by `uint64(seed) % 4`; that is independent
of platform Job sharding. Preserve the exact `shard=N/seed=N` replay path.
For platform indexed Jobs, assign disjoint consecutive native ranges, then
deduplicate pinned seeds in aggregate counts without deleting their evidence.
Alternatively invoke one explicit seed per runner unit when precise resume
coverage matters more than process startup cost. Do not infer passed seeds
from the declared range or count an interrupted shard as success.

Some E7 checks enforce aggregate availability floors only across enough seeds
(e.g. ten or more); replacing every sweep with single-seed executions loses
those aggregate checks. Keep a bounded multi-seed E7 profile as well as precise
single-seed replay. Preserve explicit nemesis schedules and shrunk inputs;
`FuzzClusterNemesis` encodes its simulation seed in the first eight bytes for
long inputs, so saving only a separately printed seed is insufficient.

Property and fuzz runners need writable scratch copies for framework failure
files under package `testdata`, with an exit/cancellation collector copying
them to `/results` before removing the owned scratch tree. Export the fuzz
cache corpus separately from failure corpus, cap its bytes and growth, and
record the package/target plus Go's emitted replay syntax. Rapid must retain
its printed seed/check count and any generated failure/replay file. Existing
repo source remains read-only. A process killed by OOM may not execute cleanup;
periodic export/checkpoint and post-pod reconciliation must mark missing
artifacts incomplete, never fabricate successful collection.

`agent_work/gates/gate.sh` already records JSON/log evidence, commit-derived
seeds, G2 properties (2,000 checks), G3 fuzz, G4 race, G5 (500 seeds), G5R real
processes, and the host-side Compose check. `ci-fast.sh` intentionally keeps
CI small. Preserve those gates and their landing semantics: a Kubernetes
campaign is additional evidence, not a claim that the Docker-gated
`counts_for_landing` contract passed. In particular, do not fake
`/.dockerenv`/`OBJSTORE_DEV_CONTAINER` or mount a host Docker socket to satisfy
that check. Full Tier R includes nine processes and race instrumentation;
run it alone under a separately calibrated resource class, not alongside the
3 GiB longevity allocation. Existing source notes timing sensitivity after
heavy sweeps, so record host load and run live timing checks before heavy
background work.

## Runtime images and deployment topology

Object Store should own a pinned multistage runtime image containing compiled
`objnode`, optional `objctl`/probe, CA certificates and a declared non-root UID.
Use a small runtime base pinned by digest, immutable image digest references,
explicit `/data` ownership, a read-only root filesystem and bounded writable
`/tmp`. Verify CGO-disabled product builds against the current dependency
rules; race/test images need the compiler and CGO toolchain. Separate runner
image includes exact source revision, Go 1.26.11, required module cache,
existing test/gate scripts and optionally the pinned DuckDB analysis tool.
Record build flags and revision labels; production images must omit the
`e2efault` build tag. Do not use `go run` on startup or rely on bind-mounted
source, source-tree binary paths, root-owned caches or a mutable `:local` tag.

Start with three single-replica StatefulSets, one each for logical regions
`a`, `b`, `c`, with `-k 2 -m 1`, persistent `/data`, and fixed advertised
`host:7946` identities. Expose both TCP and UDP 7946 for peer traffic and
8080 for private HTTP. Use ClusterIP client service(s), peer DNS, no host
networking/ports and no ingress. Give each PVC a retained local storage class
and retention policy; stopping/redeploying never deletes it. Default object
size is 32 MiB and stripe 1 MiB; start with a smaller explicitly configured
object ceiling (e.g. 1 MiB) for bounded synthetic traffic and document this
as a lab profile, not a protocol limit.

There are three important source-based packaging decisions:

1. **DNS/IP changes:** `internal/noderuntime/runtime.go` caches resolved UDP
   addresses in `rt.addrs`. Successful sends do not expire the cache; it is
   invalidated on a local `WriteToUDP` error, which does not reliably report
   a remote dead pod. TCP dials resolve the hostname separately per request.
   Therefore a stable StatefulSet DNS name alone does not establish UDP
   recovery after Pod IP changes. Preferred portable fix: bounded cache TTL
   and refresh/invalidation tests outside the deterministic protocol core.
   A possible initial packaging alternative is one stable ClusterIP peer
   Service per single-replica StatefulSet, advertising that Service DNS and
   exposing TCP/UDP 7946; test UDP conntrack failover and preserve Service
   identity. Do not claim either approach works until a replacement-pod test
   proves membership and acknowledged-object recovery from surviving peers.
2. **Bootstrap/readiness:** `/_health` returns HTTP 200 when the Health call
   succeeds; the JSON `Ready` flag is not translated to a failing HTTP status.
   `Node.Ready()` means started/not stopped, not three-peer convergence.
   Initial readiness should parse health and enforce the profile's useful
   readiness condition; add a narrow probe binary/CLI or explicit readiness
   endpoint. Separate liveness from cluster convergence to avoid restart
   storms during partitions. Peer discovery must publish not-ready addresses
   and permit bootstrap traffic; do not require readiness before publishing
   the peer endpoints needed to become ready. Startup probe gets a bounded
   bootstrap grace. Runtime shutdown defaults to 20s; set termination grace
   above that (initially 40s), and verify traffic drain on actual SIGTERM.
3. **Region scope:** three nodes, one per region, support the baseline
   *unrouted* 2+1 bucket layout. Region-routed buckets place all k+m shards
   within their chosen region (`internal/node/mux.go`, `scope` in node.go).
   Existing routed Tier R topology explicitly uses nine nodes, three per
   region (`routedRealOptions` in `test/e2e/tierr_test.go`). Thus do not claim
   migration coverage from the three-node baseline. Keep regional migration
   simulation first, with larger live topology in an isolated scheduled
   campaign once capacity is measured. All configurations remain one
   physical failure domain.

Portable Kustomize bases can live in object-store; lab-tools pins their
revision and owns environment overlays, budgets and common telemetry endpoints.
Application service accounts do not need Kubernetes API access; disable token
mounts. Network policies allow only peer TCP/UDP, selected client workloads,
DNS and telemetry export. The peer/HTTP protocols are unauthenticated: namespace
privacy is part of this initial deployment, not a claim of application auth.

## Telemetry, variable load and independent canary

Nick's target is `objnode OTel SDK -> shared OTel Collector -> VictoriaMetrics`.
The Collector is the only application telemetry ingestion point and the fan-out
point for future backends; objnode never receives a VictoriaMetrics address.
This supersedes the earlier direct-scrape alternative and Collector-to-Prometheus
scrape recommendation. `platform/prometheus/` stays unchanged as a kept platform
alternative, not a deprecated component. It was never deployed, so no data
migration is required. The target backend here is VictoriaMetrics.

The current `internal/telemetry/otel.go` is a hand-written OTLP/HTTP JSON
adapter, **not** OpenTelemetry SDK instrumentation; `go.mod` has no OTel SDK
dependency. It already emits gauges and cumulative monotonic sums
(`aggregationTemporality: 2`) and can provide an interim compatibility path into
the Collector. Configure `-observability`, `-observability-adapter otel`, interval
10s, timeout 2s, and the full settings URL
`http://otel-collector.observability.svc:4318/v1/metrics` with explicit
`insecure:true` inside the private cluster. The exporter validates the full
`/v1/metrics` path, so a base URL alone is insufficient. This is compatibility
work, not fulfillment of Nick's SDK requirement by relabeling the existing code.

Project work adds a pinned OTel Go SDK behind the existing runtime/telemetry
adapter boundary, mapping the bounded catalogue into equivalent instruments
and preserving snapshot semantics. Keep SDK goroutines, clocks and transport
out of the deterministic protocol core and simulator. Select cumulative
aggregation for monotonic counters and any future histograms; test gauges,
start timestamps and counter resets across process restart. SDK OTLP export
can use Collector gRPC `otel-collector.observability.svc:4317` or HTTP on 4318,
with SDK-specific endpoint configuration tested rather than assuming the
current adapter's full-URL option has identical semantics. Bounded queues,
timeouts, shutdown flush and rejection reporting must preserve the current
runtime contracts. SDK dependency introduction needs normal project review;
this mission does not change application code.

Collector metrics output uses the remote-write exporter and exact VictoriaMetrics
single-server endpoint defined in the shared plan:
`http://victoria-metrics.observability.svc:8428/api/v1/write`.
No direct objnode backend connection or parallel direct scrape is part of the
planned path. Preserve names with a tested remote-write translation policy
(initial candidate `UnderscoreEscapingWithoutSuffixes`), stable `node_id` and
`region`, and an explicit resource-label allowlist. Drop `boot_id` from the
metrics export, not from CSV/evidence, and retain proper counter reset semantics.
Seeds, object keys, run UUIDs and raw errors must never become metric labels.
The old Prometheus-exporter `send_timestamps`/`metric_expiration` configuration
is not a remote-write configuration: validate actual timestamps, staleness and
source-last-success alerts end to end. Restrict NetworkPolicy to app → Collector;
only the Collector may write metrics to VictoriaMetrics. Backend additions
remain Collector configuration changes, without app-specific backend code.

Keep CSV for finite offline experiments unchanged: per-node private 0700
directories, `max_file_bytes` and `keep_files` bounded, sync enabled; export
finalized segments before teardown. Preserve exact uint64 CSV values,
sequence/boot metadata and DuckDB 2.0.0 reports. Existing `make test-otel`, CSV
tests and `TestObjnodeOTelPrometheus` supply reusable assertion ideas, but their
old scrape topology is not proof of the new path. Add a shared-stack contract
check covering native JSON and SDK export → Collector → VictoriaMetrics query,
metric names/types, reset handling and sample timestamps, with known CSV
counters as independent evidence. OTLP/remote-write numeric conversion does not
replace CSV's exact uint64 evidence. Do not deploy a per-app metrics backend or
Collector. Retain existing local development/CI adapters and tests.

Observe gossip transitions/timeouts, runtime queue depth/capacity, RPC timeouts,
metadata/shard inventory, repair activity/budgets, OCC discards and saga states,
plus host/pod CPU, RSS, restarts, OOM and disk growth. Existing durations and
counts yield means only; add bounded latency histograms at runtime/HTTP edges
if tail analysis is required. Avoid object keys, seeds, run UUIDs and raw error
strings as metric labels. Job evidence remains authoritative even if a
short process exits before its telemetry is exported.

Reuse `objload`, initially `-rate 2 -workers 2 -keys 100 -buckets 2 -size 1K-4K
-profile mixed -seed 1 -duration 10m` with all three private HTTP peers in
`-addr`. Later a scheduler alternates idle/normal/peak/burst/recovery by running
bounded phases with saved phase definitions and offered/achieved/missed
summaries. Its seeded request sequence does not make real responses
deterministic. Current exit 0 means merely that **some** request succeeded;
`Summary.Succeeded` tests `2xx > 0`, so substantial errors/shortfall can coexist
with zero exit status. Classify expected 404/412 separately, persist the whole
summary, and add machine-readable output plus explicit policy thresholds
before using it as campaign acceptance. Workload Deployment restarts must not
hide failures from a finite experiment. Bound object growth despite fixed key
counts: versions, tombstones, repair and metadata can still accumulate.

Proposed `objcanary` is distinct from test-suite canaries and from objload.
It writes unique immutable fixtures into a separate bounded unrouted bucket,
records expected bytes/checksum, ETag, acknowledged response, source peer and
timestamps in its own retained ledger, then checks byte-identical reads via
all peers after the documented convergence window. Never write the only
expected-state copy into the store being tested. Mark ambiguous/time-out writes
as unknown until reconciled; do not claim a failed reply proves no commit.
Persist intent before sending and acknowledgement after receiving; on canary
restart reconcile the uncertain interval. Treat temporary 404/unavailable
responses within the declared window separately from wrong bytes (immediate
correctness failure) and prolonged missing acknowledged data. Do not impose
linearizability or arbitrary near-zero convergence bounds on this leaderless
store. Adopt protocol-specific windows from tested scenarios, then calibrate
real lab behavior without silently extending thresholds after failures.

Keep fixed fixtures across restarts/releases, cap fixture count/bytes, and
never overwrite/delete fixtures during an active durability assertion. A
separate approved fixture lifecycle can retire old assertions after evidence
is exported. Start at one small write/minute plus bounded reads; canary outage
must itself alert. Finite canary fixtures and simulated planted failures prove
the detection path without destructive faults on persistent lab data.

## Initial allocation and acceptance sequence

Provisional Object Store longevity namespace cap: **2 CPU, 3 GiB RAM**, deployed
separately from Mini Gateway until measured. This is a starting limit, not a
capacity claim. A concrete allocation fitting the cap is three peers each
requesting 250m/384Mi, limited to 500m/768Mi, plus loadgen 100m/64Mi requested,
250m/128Mi limit, and canary 50m/64Mi requested, 100m/128Mi limit. Total limits
are 1.85 CPU/2560Mi, leaving room within the namespace for small operational
Jobs; admission must still enforce the aggregate cap. Add per-container limits
and an appropriate LimitRange. Do not schedule build/race/full nine-node Tier R
inside this longevity quota. Propose 3 x 4Gi data PVC requests plus 1Gi canary
ledger, counted against the common host storage budget; local-path requests
are not hard filesystem quotas. Use bucket quotas, low-rate traffic and host
free-space admission checks; stop traffic/campaign admission before the host
floor, preserving data.

1. **Phase 2 / native runner evidence:** build the test runner and execute ten
   seeds of one full-store scenario, one Rapid property and a bounded fuzz
   target; require nonzero actual coverage. Expand to 100 then 500 seeds after
   observing runtime/RSS. Preserve source/image/toolchain, exact environments,
   test paths, full failure logs/digests, replay commands and corpus. Demonstrate
   an intentional test failure through a dedicated fixture, cancellation,
   missing shard reporting and artifact survival after pod deletion. No
   destructive real-volume test is needed to validate the reporting path.
2. **Phase 3 / telemetry and notification:** prove native OTLP compatibility
   and then SDK → Collector → VictoriaMetrics ingestion/query; an HTTP request
   counter increases, stable node/region identities survive restarts, boot IDs do not
   create series, freshness alerts fire on a stopped exporter, and correctness
   notification plus resolution delivery works. Prove result records survive
   a job shorter than one collection/export interval. Compare a CSV/DuckDB run with known
   expected counters independently of the live metrics backend.
3. **Phase 4 / live service:** production image starts non-root on a new PVC;
   three peers converge, normal objctl PUT/GET and stale conditional-write
   rejection work, data survives scale-down/redeploy, shutdown drains, no
   public listener appears, and metrics are queryable. Replacement Pod IP
   test is a release blocker for the chosen peer-address design. Enable low
   finite load and an independent canary only after ordinary use passes.
   Three-node tests do not certify routed migrations or physical HA.
4. **Phase 5 / longevity:** collect an actual seven-day baseline with bounded
   traffic cycles, fixture-ledger continuity, memory/disk trend checks and
   complete incident evidence. Then schedule one controlled peer restart at a
   time, scoped pod-only partitions and bounded contention on disposable
   fixtures. Preserve SSH/Tailscale/control plane and unrelated networks.
   Test mixed-version wire/disk compatibility and canary continuity before
   sequential rollout; take backups and do not claim rollback safety for
   incompatible persisted state. Destructive disk-pressure/wipe experiments
   need separate explicit approval and dedicated test volumes.

Recommended first Object Store change is the image/test-runner contract plus
probe and UDP address-refresh tests; implement the minimal campaign path in
lab-tools alongside it. Keep the full runtime/canary deployment behind those
acceptance checks. This mission makes recommendations only; subsequent Object
Store changes must follow Nick's review/landing process.
