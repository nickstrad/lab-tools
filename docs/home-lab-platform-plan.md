# Home Lab Platform: cross-repository implementation plan

Prepared 2026-12-02 from the December 1 brief/design and current source, after
Stage 1 implementation and the Stage 2 sudo check. This is a plan, not a claim
that campaigns, application deployments, OTel, notifications or longevity runs
have been implemented. Object Store and Mini Gateway source is unchanged.

## Current result and source baseline

Stage 1 provides pinned k3s/containerd bootstrap, private cluster verification,
pinned Helm bootstrap and persistent Prometheus deployment/API verification.
Independent review passed implementation `a7a9f4f`; see
[review evidence](evidence/stage1-review.md) and the
[operations runbook](../runbooks/home-lab-platform.md).
Stage 2 installer exited 3 before changes because sudo requires Nick's password.
Exact command: `sudo /home/nick/Software/lab-tools/infra/k3s/install.sh`.
No live node, pod, query, image-digest or restart success is asserted.

Lab-tools initially had local installer commit `07d3577` absent from remote;
origin/main `aec82e4` contained newer bu-cloud/pplx work. Their histories were
merged without replacing either. Main publication status and the subsequent
Muse documentation merge are tracked in STATE.md. Local HTTPS Git lacks write
credentials; the connected GitHub app's tree creation returned 403, so local
landing is distinct from successful publication.

Application inspection baselines:

| Repository | Inspected revision | Detailed inventory and proposed changes |
| --- | --- | --- |
| Object Store | `f83b36810e34f1b7086549e0e58b78602ba7a6dd` | [Object Store plan](object-store-platform-plan.md) |
| Mini Gateway | `f97d830eaead71fd8547d24e7cadfcac2eaf31c1` | [Mini Gateway plan](mini-gateway-platform-plan.md) |

Both were cloned under `/home/nick/Software` as requested and inspected without
changing project files. The linked plans name native commands and source
locations; examples are source-derived, not claims of campaign execution.
Nick retains Object Store landing ownership. Implement its proposed changes
through Nick's normal review/landing flow, not an automatic lab rollout.

## Recommended sequence and ownership

1. Finish privileged k3s install, verify node/private bindings, deploy Prometheus,
   prove a self-scrape API query and retained PVC, then perform the safe service
   restart check. Preserve the sudo checkpoint if Nick has not authenticated.
2. Build the smallest reusable campaign/evidence path in lab-tools. Each project
   first supplies a pinned test-runner image and documented native command map.
   Run deterministic simulation and property smoke campaigns before live apps.
3. Add bounded shared OTel collection and Alertmanager/notifications; test the
   failure/evidence path independently of scraping. Extend the existing chart,
   not a second Prometheus stack. This completes monitoring beyond self metrics.
4. Prepare runtime images and application packaging in each project. Resolve
   readiness and dependency-driver gaps before calling either app deployable.
   Deploy one project at a time on this host; validate ordinary use with traffic
   generators and canaries disabled, then enable them separately.
5. Run finite live experiments, then an actual seven-day baseline for each app.
   Only after baseline acceptance introduce scoped faults and sequential releases.
   Concurrent longevity for both projects is conditional on measured capacity.

Lab-tools owns environment overlays, quotas, deployment orchestration, campaign
submission/results, collection, alert routing, evidence retention and runbooks.
Projects own correctness contracts, simulator/test interfaces, workload clients,
canaries, runtime/test images and portable application bases. Start with small
Kustomize bases in the app repos and pinned references in `apps/<project>/`.
Keep home-lab addresses, quotas and deployment selection in lab-tools. Do not
copy app bases into lab-tools. Third-party Postgres packaging can start as a
small pinned manifest/StatefulSet with an immutable upstream image; do not
introduce a database operator. A generic indexed Job template is sufficient
until two actual consumers demonstrate a need for a reusable local Helm chart.
No custom controller, service mesh, Grafana, Loki or GitOps system is needed.

## Campaign and evidence contract

Proposed `campaigns/v1` documents are trusted local specifications, not an
untrusted remote shell API. A command is an argv array; do not concatenate
arbitrary strings into shell commands. Validate inputs before creating resources.
Reject missing immutable image digests, unknown modes and unbounded concurrency,
resources or deadline. Each runner declares supported fields; do not invent seed
flags for tools that do not have them. The linked per-project mappings are the
adapter specification, including their limitations.

Minimum manifest fields:

| Field | Meaning |
| --- | --- |
| project, mode, sourceRevision, imageDigest, toolchain | Immutable provenance; mode is simulation/property/fuzz/live/race/benchmark |
| command, args, environmentRef, scenario | Exact trusted native invocation; secret references only, never secret values |
| seeds/cases, shardCount, shardIndex, concurrency | Native coverage intent and deterministic, non-overlapping shard assignment where supported |
| resources, deadlineSeconds, backoffLimit | Explicit CPU/memory/ephemeral storage; initially one active shard and no automatic test retry |
| dependencies, namespace, fixtureVersion | Isolated real services where needed; none implied for simulation |
| artifactPaths, expectedExitSemantics, retention | Output/corpus/replay contract and bounded storage |
| notificationPolicy, workloadContext | Digest/failure routing and concurrent host activity |

Use Jobs for finite work, indexed Jobs only when independent shards are actually
supported, and CronJobs only for explicitly requested recurrence. Use Deployments
for continuous canaries/drivers, never to represent a finite test's result.
Default `backoffLimit: 0`, active deadline, explicit parallelism 1, CPU worker
limits and memory limits. Preserve each attempt separately before retrying an
infrastructure error; a retry must not turn a functional failure into a pass.
Object Store's objsim registry is currently toy-only: real store campaigns use
its Go test/simtest interfaces. Mini Gateway tier S is deterministic; tier R
uses real processes and must be described as live integration, even when seeded.

A thin initial interface should expose `run`, `list`, `status`, `logs`, `results`,
`replay` and `cancel`. Start with scripts plus a documented JSON schema/validator
and structured result files. Add a small Go CLI only if lifecycle/error handling
outgrows shell, following GO-CODING-APPROACH.md. Do not replace project test
frameworks or import project internal packages into platform tooling.

Persist `/results/<campaign>/<shard>/<attempt>/` on a dedicated retained local
PVC, separate from app PVCs and independent of the Object Store under test.
Save the resolved manifest, source/image/toolchain, timestamps, exact argv and
replay command, seed intervals/case count, native CSV/digests/counterexamples,
stdout/stderr, pod identity/events/termination reason and completion status.
Use separate shard directories and atomic temp-file/rename finalization; do not
allow concurrent writers to overwrite one shared status document. A single
aggregator maintains a JSON index initially; SQLite is optional later.

Statuses: queued, running, passed, failed, incomplete, canceled, infrastructure
error. Missing shard output is incomplete, never passed. A Job Complete flag
without its required durable success manifest is incomplete. Explicit assertion
failure/counterexample is failed; image-pull/scheduling/node loss/OOM are
infrastructure errors, with the original reason retained; record deadline expiry
as incomplete with timeout reason unless the project explicitly defines it as a
functional contract violation. Record signal/exit code separately from outcome.
Periodic progress and logs must survive abrupt pod loss; do not depend solely on
an EXIT trap. Cancellation records intent, captures available evidence, stops
only owned Jobs/pods, reconciles final status, and never deletes the results PVC.

Native fuzzing gets one named target/package per shard, bounded `-fuzztime`,
`-parallel`, `GOMAXPROCS`, minimization time and disk/corpus export. Preserve
failure inputs and exact `go test -run=FuzzName/hash` replay in artifacts. Use a
writable test source/work directory and export both failure corpus and useful
cache corpus before cleanup. Keep race testing separate, with CGO/toolchain
requirements and smaller concurrency; run benchmarks in a reserved quiet window.

Initial results budget: 10 GiB total, successes summarized for 14 days, routine
logs bounded per attempt, failures retained for 90 days within the aggregate
cap and exported before removal. On approaching cap, reject new campaigns and
request archival; do not silently delete unique failure evidence. Keep a small
manifest/index after bulky success logs expire. Download through Tailscale SSH
with `scp -r nick@nickstradlab:<documented-export-path> ./lab-results/` after a
scoped exporter has copied the requested results out of the PVC. Never publish a
world-readable host directory. Exact export path is implementation work.

## Conservative budget for this host

Measured: 6 physical cores / 12 logical CPUs, about 12 GiB RAM, 83 GiB available
on a 98 GiB root filesystem. The initial inventory is retained in
[evidence](evidence/host-inventory-2026-12-01.txt). Logical CPUs are not twelve
independent physical cores. These are admission ceilings, not throughput claims.

| Class | CPU ceiling | Memory envelope | Initial policy |
| --- | --- | --- | --- |
| OS, SSH/Tailscale, k3s, system pods | reserve roughly 2 CPUs | 3 GiB | Protect administration; kubelet already reserves 1.5 CPU/1.5 GiB plus eviction headroom |
| Shared observability | 2 CPUs | 2 GiB aggregate limits | Current Prometheus/reloader max 1600 MiB; later Collector 256 MiB + Alertmanager 128 MiB must fit or be measured/rebudgeted |
| Selected app plus dependency/load/canary | 2 CPUs | 3 GiB aggregate limits | Run Object Store OR Gateway/Postgres first; detailed subdivisions in linked plans |
| Background campaign | 2 CPUs | 2 GiB aggregate limits | One active shard, start at 1 CPU request; no simultaneous heavy build or benchmark |
| Unassigned burst/recovery headroom | remainder | roughly 2 GiB | Keep free; do not treat this as another app allocation |

Use namespace ResourceQuota/LimitRange to enforce aggregate requests and limits,
including init/sidecar containers, bounded Jobs/pods/PVC count and ephemeral
storage. Background pods receive a lower non-preempting priority; continuous
service pods get a higher priority, but quotas and headroom provide the primary
protection. Avoid aggressive preemption that can destroy campaign evidence.
A test that cannot fit 2 GiB must be explicitly scheduled in a separate larger
resource window with the application stopped safely; do not raise limits silently.
Never run compilation/fuzzing with host-CPU autodetected worker counts.

Provisional storage allocation against the 83 GiB initial free space:
Prometheus 15 GiB envelope (10 GB retained blocks + overhead), Object Store
three 4 GiB PVC requests, Postgres 8 GiB, two independent canary ledgers at
1 GiB each, evidence 10 GiB, and image/build/log working space 8 GiB:
55 GiB total, leaving about 28 GiB. Stop admission at 20 GiB
free. Both app datasets remain counted even when one app is stopped. Local-path
PVC sizes are requests, not enforced filesystem quotas. Measure actual paths,
WAL and image caches; add tested filesystem quotas later if needed. Bound object
count/payloads, SQL fixture rows, WAL churn and fuzz corpus in the producers.
Never reclaim space by deleting app volumes or unique failed-run evidence.

## Shared telemetry, error surfacing and private access

Keep the existing Prometheus chart with 15-second scrape, 30-day/10-GB block
retention and persistent retained storage. Initially only self-scrape is enabled.
Add one OTel Collector Contrib per machine for hostmetrics/kubeletstats and
k8sattributes, with only required host mounts and scoped read RBAC. Start at a
10–15 second collection interval, memory limiter and batch processor. A singleton
cluster-state receiver is optional when it adds missing data; do not multiply
cluster-wide receivers per node. Pin collector images/chart/config and test the
actual component names/version before deployment.

Expose OTLP receivers and app scrape endpoints as ClusterIP only. Choose one
path for each metric to avoid double counting direct scrape and OTLP export.
Prefer direct Prometheus scrape where the native adapter is complete; send
existing OTLP/HTTP to the shared Collector and scrape its bounded Prometheus
exporter where appropriate. Preserve each project's existing CSV evidence path.
Update NetworkPolicy deliberately for app-to-collector and collector/Prometheus
scrape flows; initial observability policy permits only its own namespace.
No hostNetwork exporter with a wildcard unauthenticated listener. No public
Service/Ingress, tracing UI or remote shell API. UI access uses the documented
localhost port-forward plus Tailscale SSH tunnel.

Stable labels: project, service, instance/region, mode and bounded outcome.
Seeds, run UUIDs, object keys, tenant-generated text and raw errors stay in
artifacts. Use durable finalized result summaries to export campaign progress;
short-lived Jobs must not depend on surviving a scrape interval. Preserve
structured bounded logs as evidence; do not add a log platform in v1.

Add Alertmanager after Nick selects an iPhone-friendly destination and supplies
credentials outside Git. Revise observability PVC quota deliberately if its
notification state needs another PVC. Alert on unexpected invariant failures,
missing telemetry, stale campaigns, OOM/restarts, disk/memory exhaustion and
sustained unexpected errors. Keep expected 404/412, rejection, cancellation and
fault-window context separate from correctness violations. Group/deduplicate
seed failures by campaign/scenario and send completion digests separately from
persistent service alerts. Test both firing and resolution, not just config load.
A heartbeat outside this machine is separately needed to detect host/power loss.

Incident bundle = source/image + campaign/workload spec + expected/actual oracle
result + seed/replay + timestamps + logs/events + resource observations + relevant
Prometheus queries. Never include credentials, client TLS keys or tenant secrets.

## Acceptance gates and sequencing

| Gate | Required evidence before advancing |
| --- | --- |
| Bootstrap / design Phase 1 | Actual node Ready, bound private listeners, retained storage, Prometheus Ready/self-query JSON, resolved image IDs, SSH/Tailscale still active, safe k3s service restart and repeated checks. Reboot recovery explicitly deferred pending Nick's authorization. |
| Campaigns / Phase 2 | For each project: small seed sweep and property run, then a larger bounded sweep with exact native coverage; intentional failure in a disposable test fixture yields preserved replay; reproduce it; cancel owned work; show missing-shard/incomplete reporting and artifact survival after pod loss. Fuzz mode exports/replays a known failure corpus where supported. |
| Observability / Phase 3 | Real host/pod CPU/memory/disk/restart/freshness signals, each app's bounded metrics, durable campaign summaries even for a job shorter than scrape interval, alert delivery/resolution and missing-telemetry test. Prometheus data survives restart and stays within measured disk budget. |
| Deployment / Phase 4 | Each immutable runtime image starts non-root where supported, ordinary client operations work without generator/canary, health reflects readiness, graceful stop works, PVC data survives stop/redeploy, telemetry works. Independent canary catches a disposable injected wrong-result fixture. Initial finite workload records offered/achieved/errors/SHORTFALL as applicable. |
| Longevity / Phase 5 | Actual seven-day baseline with workload cycles, bounded data/CPU/memory, independent correctness evidence, documented gaps/outages. Then controlled pod restart, scoped partition/resource contention and sequential release tests with recovery/incident evidence. No destructive disk test or administrative networking target. |

A three-pod store is still one host failure domain. Mini Gateway's static fleet
budget must include all replicas, rollout surge and cancellation connections;
start with one replica and no unrestricted autoscaling. Neither project exposes
a health status currently sufficient for naive HTTP readiness; resolve the
project-specific semantics described in their plans. Do not claim readiness,
rollback safety, durability across host loss or seven-day evidence by inspection.

Before a stateful upgrade, test mixed wire/disk compatibility and restore a
backup in disposable storage. Prefer sequential Object Store upgrades and a
Gateway strategy that cannot exceed the backend budget. Rollback is conditional
on persisted-state compatibility. Ordinary stop scales workload down while
retaining PVCs. Backups leave the host; the object store under test is never the
only store of its evidence. No application code changes or fault experiments
are authorized as part of this planning mission.

## Remaining decisions

Choose notification destination/secret delivery, immutable-image registry/access,
backup destination/retention, and a separately approved reboot verification
window. Benchmark the initial one-app budget before enabling simultaneous
services. Decide whether Object Store gets TTL-aware peer resolution or stable
per-peer Service addresses, and whether Gateway tier R gains an external-Postgres
driver or a dedicated explicitly isolated Docker campaign route. These are
implementation choices with acceptance tests in the per-repo plans, not blockers
to starting the deterministic simulation/evidence work.
