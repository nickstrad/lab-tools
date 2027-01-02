# Mini Gateway platform integration plan

> **Prometheus is the selected backend as of 2026-12-03.** The active path is
> OpenTelemetry SDK → Collector → Prometheus remote write → Grafana.
> Use the [current deployment and verification runbook](../platform/observability/README.md)
> for new work. Keep the application SDK → Collector boundary and validate
> app metrics in Prometheus.

Inventory date: 2026-12-02 UTC. Source inspected read-only at
`/home/nick/Software/mini-gateway`, commit
`f97d830eaead71fd8547d24e7cadfcac2eaf31c1` (fresh clone of main).
No project code, configuration, database or test corpus was changed. Commands
below are source-verified recipes for future implementation; they were **not
executed** as campaigns in this mission. Shared scheduling, evidence retention,
quotas and rollout order belong to [the cross-repo plan](home-lab-platform-plan.md).
Metrics backend updated to Prometheus on 2026-12-03;
this changes documentation only, without app or cluster mutations.

## What exists and what must change

| Area | Existing source at the inspected revision | Required work and owner |
| --- | --- | --- |
| Toolchain | `go.mod`: Go 1.26, pgx/v5 5.13.0. README and `scripts/csv-assert.sh` require DuckDB CLI 1.5.x. | Mini Gateway pins exact compiler, DuckDB patch/checksum and image digests in test image; lab-tools records them per campaign. Do not silently use a newer DuckDB family. |
| Runtime | `cmd/mini-gateway`, `cmd/mgctl`, `cmd/loadgen`; JSON configuration and bounded shutdown. | Project adds production multi-stage image and optional load/canary images. No Dockerfile or portable Kubernetes package was found in this revision. |
| Local deployment | `deploy/dev/up.sh`, `docker-compose.yml`, `down.sh`: gateway is a host binary, Postgres and monitoring are Docker containers; DB uses tmpfs. | Preserve this workflow. Create a separate portable deployment base and lab overlay with durable Postgres PVC; never use `make run-down` as a persistent platform stop. |
| Simulation | `scripts/sweep.sh`, `internal/sim/simtest`, `test/e2e`, `cmd/mgsim`. | Reuse native ranges/replay, mount durable evidence, aggregate coverage honestly. `mgsim` is 11 toy echo + 5 database baseline scenarios, not the full gateway/fleet test suite. |
| Property/fuzz | Native model tests and Go fuzz targets; `scripts/fuzz.sh` and planted-bug tests. | Expose missing property case/range/seed controls in the project. Where that work touches the tests' generators, new and touched property tests follow [lab-tools' standard](../GO-CODING-APPROACH.md#tests-portability-and-handoff) (*Property-based tests & fuzzing*: rapid); mini-gateway's own conventions govern its module policy and are being updated separately in that repo. Export crashers and bounded fuzz cache. |
| Live tests | `scripts/tier-r.sh`, `test/e2e/realtier.go`, `test/bench/benchrun`: Docker-managed dependencies, real processes and isolated ports. | Project introduces an explicit externally provisioned dependency mode; platform runs owned PG17 dependencies and finite Jobs. Existing scripts cannot simply be placed in an unprivileged Kubernetes Job. |
| Telemetry | `/healthz`, `/stats`, `/metrics`, CSV, OTLP/HTTP JSON; `deploy/obs-dev/otelcol.yaml`, `scripts/obs-chain.sh`. | Add OTel SDK instrumentation at the obs/runtime boundary; export only to shared Collector, then Prometheus; preserve CSV, naming/merge laws and freshness. |
| Readiness | `internal/shell/admin.go` returns 503 only for failed health; degraded health is 200. `drain_test.go` proves 200 while draining; `tcp_test.go` proves admin answers while engine blocked. | Project adds explicit readiness semantics (accepting, not draining, fresh engine publication), independently tested. HTTP 200 from `/healthz` alone is insufficient. |
| Longevity | Existing open-loop load profiles, calibrated benchmark/soak scripts; no standalone SQL correctness canary found. | Project adds independent bounded SQL canary and machine-readable failures; lab-tools provides phase schedules and retained expected-state storage. |

The current development Postgres image is already pinned to
`postgres:17.11@sha256:2d2b8998d31037bf721cfdf764d76ba74171b4fab3431b7f72c27c56ddbdf9e3`.
Reuse that as a reviewed starting point, checking platform architecture and
security updates before implementation. `scripts/tier-r.sh` still uses mutable
`postgres:17`; record/resolve a digest for reproducible campaigns. The host's
installed Postgres 18 is not the required test dependency and must remain
undisturbed.

## Campaign mappings and evidence

The first platform campaign should run the existing test interfaces in an
immutable test image with the source revision, compiler, DuckDB and SQL assertion
files included. `/results` below is a retained campaign mount, with one distinct
subdirectory per shard and attempt; it is not an ephemeral container directory.
Set `MG_REQUIRE_DUCKDB=1` so DuckDB-backed Go tests cannot silently skip.

Small sweep, followed by SQL assertions only after preserving the test outcome:

```sh
MG_REQUIRE_DUCKDB=1 GOMAXPROCS=1 \
SWEEP_SEED_BASE=1 RUN_DIR=/results/shard-0/runs \
DST_ARTIFACTS=/results/shard-0/traces \
  scripts/sweep.sh -seeds 3 -run '^TestScenarioE2E$/^e2e-tx-integrity$'
scripts/csv-assert.sh /results/shard-0/runs/e2e-tx-integrity \
  test/analysis/e2e-tx-integrity/*.sql
scripts/report.sh /results/shard-0/runs
```

Use the explicit SQL-file form for partial profiles, as `scripts/chaos.sh`
already does: the no-SQL-argument form requires **every** scenario that has
assertions, including tier-R outputs, and intentionally fails if any is absent.
Keep an explicit expected-scenario list in the campaign so missing output does
not become a skipped check. A report over a selected subset may show uncovered
claims; retain that coverage honestly rather than demanding a whole-project
verdict from partial evidence.

The runner captures the exit code from every command; report generation must
not turn a failed sweep into a pass or prevent capture of earlier evidence.
For larger sweeps use `scripts/sweep.sh -seeds N -run '^TestScenario'` with
`SWEEP_SEED_BASE=B`. Indexed shard `i` maps to `B = initial + i*N` with explicit
integer/range validation. The script clears `DST_SEED` and maps its settings to
`DST_SEEDS`/`DST_SEED_BASE`; tests include their pinned `testdata/seeds.txt` seeds
in addition to the consecutive range. Pinned seeds may repeat across shards:
count unique `(package,test,scenario,seed)` coverage and retain attempts
separately. Each native deterministic check runs the seed twice and compares
trace/state digests; real-process load is never described as deterministic.

`internal/sim/simtest/determinism.go` prints the exact `REPLAY:` command with
package, anchored test/subtest selection, `-seed=N` and `-count=1`; preserve it
verbatim with revision/image/config. It also writes trace files when
`DST_ARTIFACTS` is set. Retain `sweep.log`, `sweep.digest`, traces, `run.csv`,
`metrics.csv`, `histograms.csv`, SQL failures and report output. CSV run IDs are
normally `<scenario>/<seed>/<arm>`; do not concatenate separate shards into a
single assertion root with duplicate run IDs. Assert each root separately and
aggregate at the platform metadata layer.

For CLI smoke/replay, `mgsim list` and `mgsim run echo-clean -seed 7 -trace`
are supported. Keep stdout/stderr, trace/state digests and exit semantics
(0 passed, 1 scenario failure, 2 usage). Do not invent a `mgsim --seed-range`
or CSV flag; full gateway/fleet CSV coverage comes from the test suites.

Small property checks can reuse:

```sh
DST_SEEDS=3 DST_SEED_BASE=1 DST_ARTIFACTS=/results/property/traces \
  go test -count=1 -run '^TestScenarioRandomFaultSchedules$' ./internal/sim/world

go test -count=1 -run '^TestCoreAgreesWithTheReferenceModelForEveryRule$' ./internal/admission
go test -count=1 -run '^TestFlightTableAgreesWithReferenceModel$' ./internal/coalesce
```

The world property test uses `simtest.Sweep` and deterministic replay. Admission
currently hardcodes 80 seeds (30 under `-short`) across its rules/configurations;
coalescing hardcodes 400 seeds (100 under `-short`). Repeating them with `-count`
repeats existing deterministic cases rather than generating new case coverage.
Project work should add bounded seed/range/case inputs and exact replay of a
reported configuration/seed, retaining current defaults and CI expectations.
Where that changes a test's generator, the property-test rule in the table
above applies. No general shrinking contract should be claimed for these
model tests as they stand; native Go fuzzing provides minimized failure
inputs where supported.

A bounded single-target fuzz profile can use:

```sh
GOMAXPROCS=1 go test -run '^$' -fuzz '^FuzzCoalesceOps$' \
  -fuzztime=60s -parallel=1 ./internal/coalesce
```

For the full existing fuzz driver use `FUZZ_SECONDS`, `FUZZ_REPORT`,
`FUZZ_RATE_FLOOR` and `FUZZ_MAX_RETRIES` from `scripts/fuzz.sh`; the latter has
specific bounded retry behavior for Go deadline errors and must not be replaced
with unconditional retry-on-failure. Set bounded worker/package concurrency in
the runner environment, retain the actual command and classify each native
result. Export `testdata/fuzz/<target>/` crash inputs and the relevant Go fuzz
cache from a writable scratch source tree before cleanup; read-only source
alone prevents standard Go crasher persistence. Bound cache, scratch and export
sizes, retaining full failures preferentially. Record slow simulation targets
classified as `seed-sweep` by the native driver without calling them successful
high-throughput fuzzing.

Race testing remains a separate resource class using
`tools/lint-rules/race-packages.txt`; benchmarks use a dedicated quiet window,
not the background sweep allocation. Keep `scripts/ci-fast.sh`, repository
lints and the local landing authority `scripts/gate.sh` intact. Lab campaigns
are supplemental evidence, not `counts_for_landing=true`; partial gate runs or
`GATE_OUT` overrides deliberately do not count as full project landing gates.

## Runtime, test and dependency images

Project-owned production image: pinned Go 1.26 patch/build image, compiled
`mini-gateway` plus optionally `mgctl`, explicit source/build metadata,
minimal pinned runtime base, CA certificates, non-root UID, read-only root
filesystem, writable bounded `/tmp` only where necessary, and executable as
PID 1 so SIGTERM reaches its existing drain handler. Preserve build metadata
currently read through Go build info; verify the recorded revision survives
container build settings. Separate tool images can package `loadgen` and the
future canary; compiler/source/Go modules/DuckDB are unnecessary in runtime.

Test image: exact source and module cache, Go compiler, DuckDB 1.5.x CLI,
Bash/coreutils/awk/sed/grep/find, Python where native scripts require it, project
SQL assertions and race toolchain. Include native `mgsim` for quick standalone
runs. A copied writable source/corpus workspace supports fuzz output without
modifying checkout or runtime images. No Docker socket, privileged container
or host-network dependency is part of the default runner contract.

Tier R currently creates three throwaway Postgres containers (main, burst,
SCRAM/TLS); e2e tests create additional containers and build/run gateways.
It sets `MG_TIER_R`, `MG_PG_ADDR`, `MG_PG_BURST_ADDR`, `MG_PG_SCRAM_ADDR`,
`MG_PG_SCRAM_PASSWORD` and `MG_TIER_R_PREFIX`, then runs
`go test -p 1 -count=1 -timeout 30m -v -run '^TestTierR' ./...`.
Although addresses are passed, some tests still own Docker lifecycle; those
environment variables alone are not a complete Kubernetes integration.

Refactor the project-specific live harness to distinguish dependency ownership:
existing local Docker mode remains unchanged; a new explicitly selected mode
accepts provisioned endpoints/certificates/fixtures and cannot delete external
resources. Lab-tools creates a campaign namespace, isolated PG17 fixture
instances with suitable authentication/max_connections/extensions, and waits
for authenticated readiness. Test-created gateways can remain subprocesses in
the test Job where isolation suffices. Keep live benchmark/fault drivers
project-specific. Cleanup removes only campaign-owned disposable resources
under the approved test lifecycle; preserve/export evidence first and never
point tests at the longevity DB. A full tier R run may exceed the small live
app budget, so calibrate a separate exclusive resource profile before admitting
it. Do not start Docker or run current destructive `down` helpers during this
mission.

## Portable package and lab overlay

Project base: one gateway Deployment, ClusterIP client/admin Services,
ConfigMap references, Secret mounts, service account without API token where
unneeded, probes, resource defaults and optional load/canary components.
Postgres 17 needs a one-replica StatefulSet and retained PVC with explicit
initialization/restore workflow. lab-tools pins image/base revisions and owns
namespace, local storage class, quotas, NetworkPolicies and host-specific values.
Long-lived `mini-gateway` and ephemeral campaigns use distinct namespaces/data.

Mount database password via existing `database.password_file`; client private
key/certificate and backend CA come from Secrets. Tenant SCRAM verifiers are
sensitive configuration too. The current JSON schema embeds tenant verifiers,
so either mount the complete confidential config as a Secret or add a tested
project-owned secret-file indirection; do not commit a ConfigMap containing
verifiers or generated passwords. Use `mgctl verifier -password -` and
`mgctl config check <file>` locally through safe stdin/file handling; never
place real passwords in process arguments, transcript files or Git. Use
backend TLS verification with CA/server name rather than copying test snakeoil
certificates or trust authentication. Load clients use `-tls verify-full` and
read passwords from stdin.

Bind inside-pod listeners to reachable pod interfaces but expose only ClusterIP.
NetworkPolicy permits gateway-to-Postgres, authorized client/load/canary-to-gateway,
restricted administrative access, gateway-to-Collector OTLP, and required DNS.
Only the Collector writes to Prometheus; the gateway gets no backend URL.
No ingress, hostPort,
NodePort or unauthenticated external admin endpoint. Admin access uses localhost
port-forward over tailnet SSH. Shared backend credentials **do not provide
per-tenant database-level isolation**; workloads must honor that documented scope.

Readiness must reject draining/stale engine states; add a dedicated ready
endpoint or a small compiled health command interpreting the health/snapshot
contract, with tests for SIGTERM and blocked engine. `/healthz` can serve as an
administrative liveness indication but must not produce a restart loop during
a DB outage. Measure snapshot freshness separately. Use startup probe for
initialization, conservative liveness thresholds, and PG authenticated readiness.
Set `terminationGracePeriodSeconds` above statement timeout + 1-second drain
bound plus final CSV/OTLP flush and endpoint propagation margin (start 45 seconds
for the example 30-second statement timeout; verify actual close bounds before
landing). Do not send a second signal in preStop: it forces immediate shutdown.

## Fleet budget and initial resources

Start exactly one replica, no HPA. Prefer `Recreate` or a tested zero-surge
rollout for the initial service, explicitly accepting brief availability loss.
Ordinary default Deployment surge can violate a static fleet budget: every
process applies the configured N independently, with no runtime coordination.
For any future rolling multi-instance rollout, budget the maximum simultaneous
old/new/terminating processes, unique instance IDs, pool limits, connection
creation rate, retry floor and tenant rate gates, then test the topology.

`internal/config/fleet.go` and `docs/fleet-guarantees.md` establish:

```text
pooled connections + maximum_processes * pool.max_cancels
  + admin/canary/direct-client reserve <= Postgres max_connections
```

The code's `BackendReserve` is 3; allocate additional explicit room for direct
canary/admin/migration traffic rather than assuming those three slots cover
all operational use. Cancel connections are outside the pool cap. A starting
candidate is PG max_connections=32, fleet.instances=1,
fleet.backend_connections=8, pool.connections=8, pool.max_cancels=2; reserve
remaining capacity and validate all config warnings. This is a calibration
proposal, not measured capacity. Fairness/coalescing/rate/retry claims weaken
or multiply across replicas exactly as the generated fleet guarantees state;
no global fairness or distributed hot-key single-flight claim is justified.

Initial live profile, mutually exclusive with the full Object Store live profile:

| Component | CPU limit | Memory limit | Initial request / durable storage |
| --- | --- | --- | --- |
| Gateway | 500m | 512 MiB | 100m / 128 MiB; no durable business data |
| Postgres 17 | 1000m | 1536 MiB | 250m / 512 MiB; retained 8 GiB PVC |
| Load generator | 350m | 384 MiB | 50m / 64 MiB; bounded exported summaries |
| SQL canary | 150m | 128 MiB | 25m / 32 MiB; retained 1 GiB independent expected-state store |

Aggregate limits: 2 CPUs, 2560 MiB, leaving 512 MiB of the 3 GiB profile for
small helper/operational needs. These are initial ceilings to measure, not
promises the software meets them. Set Postgres shared_buffers and connection
budgets accordingly (start 128 MiB shared_buffers, then measure). Do not admit
all tier-R dependencies under this live profile. Limit CSV growth via
`obs.csv.max_bytes`, bounded result export and retention; local PVC size is
not a physical disk quota. Monitor WAL, fixture growth and disk headroom.

## Telemetry, workloads and correctness canary

The active path is `gateway OTel SDK → shared OTel Collector → Prometheus`.
Configure the gateway's SDK with the Collector endpoint. Keep `/metrics`, CSV
and the existing development/CI observability workflow. Use the Collector
for all application metrics shipped to the shared Prometheus backend.

Existing `internal/obs/otlp/encode.go` and the OTLP worker implement custom
OTLP/HTTP JSON, **not** an OTel SDK; `go.mod` currently depends on pgx, not OTel.
The wire adapter already sends gauges, cumulative monotonic sums and cumulative
histograms (`aggregationTemporality: 2`). Point `obs.otlp.endpoint` to
`http://otel-collector.observability.svc:4318/v1/metrics` with a 10-second
interval as the interim compatibility path. Current config validation permits
plain HTTP only (`internal/config/validate.go`); TLS/gRPC support belongs to
the planned SDK adapter, not an existing capability. Keep this initial HTTP
leg private with NetworkPolicy. Preserve its bounded tenant fold,
queue/retry/drop/partial-success reporting and shutdown behavior. This can prove
Collector ingestion now without falsely declaring the SDK requirement complete.

Project work adds pinned OpenTelemetry Go SDK instrumentation/export behind the
existing obs/runtime boundary, preserving immutable snapshots and deterministic
simulation contracts. Keep SDK clocks, goroutines and I/O out of the core engine.
Map the catalogue to instruments with cumulative counter/histogram temporality,
explicit histogram boundaries and stable service/instance identity. Verify SDK
reader/export cadence, snapshot lifetime, counter resets and histogram buckets
against existing fixtures; do not replay a cumulative snapshot as a new increment
on each collection. SDK clients may use Collector OTLP gRPC on 4317 or HTTP on
4318; test the chosen SDK endpoint configuration and bounded shutdown flush.
SDK dependencies and instrumentation are later project changes, not part of this
docs-only mission. Future tracing also goes to the Collector, but no trace store
or durable trace retention is supplied by this metrics-backend plan.

Collector forwards metrics through its remote-write exporter to the shared
Prometheus remote-write endpoint
`http://lab-prometheus.observability.svc/api/v1/write`.
`deploy/obs-dev/otelcol.yaml` is naming evidence, not a config to copy wholesale:
its `prometheus` exporter, `send_timestamps: false` and `metric_expiration` apply
to the old scrape leg. Test the remote-write translation strategy (initial
candidate `UnderscoreEscapingWithoutSuffixes`) against the current names, which
already include `_total`; avoid duplicate suffixes. Allowlist stable project/app/
instance and bounded tenant labels, excluding run UUIDs, seeds, object keys, SQL
text and credentials. Verify timestamp and restart/reset behavior in Prometheus queries.
Use the existing `obs-chain` fixtures/SQL to add native JSON and SDK → Collector
→ Prometheus contract checks; CSV evidence paths remain unchanged.
Fleet counters/gauges sum, high-water marks take max and histogram buckets add;
retain the merge-law tests rather than generic sum-everything rules. Collector
fan-out allows adding another backend without application changes.

Track queue waits/occupancy, pool open+connecting and churn, admission sheds,
per-tenant fairness, AIMD state, coalescing hits/waiters, breaker transitions,
retry credit/refusals, drain outcomes, exporter queue/drops/retries, process
memory/goroutines/FDs and snapshot freshness. Keep completed campaign outcomes
in durable results even if no telemetry export occurs. Alert on source
publication/last-success and Collector exporter errors, queue saturation and
lag; successful backend queries or a healthy receiver alone do not establish
that the gateway is still publishing fresh samples.

Use bounded finite `loadgen` phases with explicit seed, duration, rate,
connections, outstanding cap, drain, summary JSON and CSV directory. Reuse
simple/errors, fan-in, zipf, noisy and storm profiles; record storm as closed
loop. Start at 5 requests/s and calibrate before increasing. Phase scheduler
can repeat idle/normal/peak/burst/recovery without changing generator internals;
record reconnect boundaries between invocations. A seed reproduces the offered
plan, not real network timing. Record target/achieved/late/unsent work and
expected errors. Exit 3 is `SHORTFALL`, exit 1 setup/runtime failure, exit 2
usage, exit 0 on schedule; `make load` wraps nonzero as make exit 2, so run the
binary directly to preserve cause. Do not hide finite phase failures in a
Deployment restart loop or retry them into a false success.

Proposed project-owned SQL canary uses a separate small fixture table/key
prefix and an independent persisted ledger outside the DB being checked.
It checks known SELECT results, a bounded rotating set of acknowledged committed
writes, transaction rollback, cancellation and expected SQLSTATEs, then verifies
session-state cleanup across alternating tenant reuse. Capture acknowledged,
ambiguous and definitely failed writes separately; never claim a lost reply
proves a lost commit. Restrict checks to supported transaction-pooling semantics
and use the existing tier-R lease reset/reseed tests as protocol evidence.
`lease.reset=always` plus explicitly reviewed reseed settings is a conservative
starting point; verify the effect on supported state, since `on-switch` allows
same-tenant carry-over and reseeding changes random-state behavior. One shared
backend role is not an authorization boundary between tenants. Expected error
profiles must not suppress unexpected row/checksum/isolation mismatches.

## Sequencing and acceptance

1. **Phase 2: native campaign adapter first.** Build test image, run 3 seeds of
   selected tier S e2e plus a property check, then a bounded 200-seed sweep with
   one active worker initially. Preserve CSV assertions and exact replay. Prove
   intentional native/planted failure is surfaced without altering production
   code; prove cancellation, timeout/OOM classification, incomplete shard
   coverage, restart-safe artifacts and minimized fuzz input replay. Increase
   parallelism only under common host quotas. Never equate repeated fixed
   property loops with expanded seed coverage.
2. **Phase 3: shared telemetry.** Prove native JSON compatibility and subsequent
   SDK → Collector → Prometheus metric naming/type/aggregation parity
   against unchanged CSV, host/pod metrics, stale-publisher detection,
   exporter failure alerts and notification/resolution delivery. Confirm an
   instant Job's durable result is discoverable even with no telemetry export.
   No per-application backend or Collector deployment is needed.
3. **Phase 4: ordinary deployment and finite live test.** Land production image,
   portable base, readiness fixes and dependency-driver interface through the
   project's existing review/gates. Deploy PG17 with retained storage and gateway
   alone, verify TLS/SCRAM, health semantics, normal `mgctl query`, PG pod restart
   persistence and gateway SIGTERM drain. Start optional load/canary separately;
   run a small finite profile and prove SHORTFALL/invariant failures survive
   collection. Validate zero-surge connection limits during upgrade. A full tier
   R/benchmark profile requires separately measured resource admission.
4. **Phase 5: real elapsed longevity.** Run seven days of bounded scheduled load
   with independent canary and baseline memory/FD/queue/WAL/disk trends. Then
   deliberately test scoped PG dependency interruption, pod restart, tenant
   skew, transaction holds, bursts and sequential compatible releases with
   time limits, restoration and incident bundles. No faults target control plane,
   SSH/Tailscale or unrelated networking. Document stop/restart/backup/restore
   and compatibility checks; retained PVC is not a backup or proof of safe
   schema rollback. Simulated 300-second soak and the existing 30-minute real
   soak are useful gates, not substitutes for seven elapsed days.

No Phase 2–5 acceptance is claimed as completed by this planning document.
