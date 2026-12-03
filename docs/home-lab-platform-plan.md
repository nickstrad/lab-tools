# Home Lab Platform: cross-repository implementation plan

> **Prometheus is the selected backend as of 2026-12-03.** The active path is
> OpenTelemetry SDK → Collector → Prometheus remote write → Grafana. The
> VictoriaMetrics design and milestones below record the superseded 2026-12-02
> plan. Use the [current deployment and verification runbook](../platform/observability/README.md)
> for new work. Keep the application SDK → Collector boundary and validate
> app metrics in Prometheus.

Updated 2026-12-02 under Nick's OTel/VictoriaMetrics ruling, read in full at
`~/briefs/home-lab-platform-otel-vm-ruling-2026-12-01.md`. This pass changes
planning documents only. No cluster or application changes are authorized.
The target is **OpenTelemetry SDK → shared Collector → VictoriaMetrics**.
The Collector is the sole telemetry ingestion/fan-out boundary; applications
never send directly to a metrics or trace backend. CSV evidence is unchanged.

## Current result and source baseline

Stage 1 k3s and Prometheus scripts remain intact. `platform/prometheus/` is a
kept alternative, not deleted or deprecated, but is no longer the primary
planned backend. Prometheus was never deployed; there is nothing to migrate.

The lab knowledge entries `data/home-lab-platform.md` and
`data/k3s-node-registration.md`, including the linked recovery writeup, were
read. Read-only live checks at **2026-12-02 02:08:23 UTC** confirmed:

- k3s active; node nickstradlab Ready, v1.37.2+k3s1, embedded containerd
  2.3.7-k3s1, InternalIP 100.70.66.48, no external IP.
- API https://100.70.66.48:6443; dedicated kubeconfig
  `/home/nick/.kube/lab-platform.yaml` owned by nick, mode 600.
- CoreDNS and local-path provisioner each Running/Ready; gateway API CRD
  installation Job completed. Only the four system/default namespaces exist.
  No observability namespace, Collector, VictoriaMetrics or Prometheus workload.
- `local-path` is the default StorageClass, **Delete** reclaim policy,
  WaitForFirstConsumer, no volume expansion. The planned `lab-local-retain`
  class does not yet exist: create a separate Retain class during a later
  authorized install, without changing the default class or existing PVCs.
- SSH/Tailscale active; 82 GiB root free, approximately 11 GiB RAM available.

[Actual command output](evidence/otel-vm-live-inventory-2026-12-02.txt) is the
baseline, not a generic Kubernetes assumption. Use `K3S_CONFIG_FILE=/dev/null`
for non-root bundled kubectl to avoid warnings reading root-owned server config.
The earlier node-registration race and sudo checkpoint are historical; do not
rerun installation as part of this docs-only pass. Service restart/reboot and
new metrics-path verification are not claimed by these read-only checks.

Prior work including installer 07d3577, bu-cloud/pplx, Muse KB 3f1f8b4 and
recovery documentation 361712f is preserved. Git authentication/publication was
resolved by Nick/Twin; the current planning branch starts from published 361712f.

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

Concurrent delivery is split into owned, dependency-ordered work in the
[chunk breakdown](home-lab-platform-chunks.md). Live claims/status are in
`~/AI/shared_state/home-lab-platform/`, following the current protocol and
Opus's announced CLI migration when it becomes live.

## Recommended sequence and ownership

1. Keep the verified existing k3s baseline. In a later authorized implementation,
   package the shared Collector and single-server VictoriaMetrics; prove OTLP
   ingestion, remote-write delivery, query/persistence and private access.
   Do not deploy either component during this plan update.
2. Build the smallest reusable campaign/evidence path in lab-tools. Each project
   first supplies a pinned test-runner image and documented native command map.
   Run deterministic simulation and property smoke campaigns before live apps.
3. Complete bounded Collector infrastructure collection and vmalert plus
   Alertmanager/notifications; test failure/evidence paths independently of
   telemetry timing. Keep one shared VictoriaMetrics backend for all projects.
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

Measured: 6 physical cores / 12 logical CPUs, about 12 GiB RAM, 82 GiB currently available
on a 98 GiB root filesystem. The initial inventory is retained in
[evidence](evidence/host-inventory-2026-12-01.txt). Logical CPUs are not twelve
independent physical cores. These are admission ceilings, not throughput claims.

| Class | CPU ceiling | Memory envelope | Initial policy |
| --- | --- | --- | --- |
| OS, SSH/Tailscale, k3s, system pods | reserve roughly 2 CPUs | 3 GiB | Protect administration; kubelet already reserves 1.5 CPU/1.5 GiB plus eviction headroom |
| Shared observability | 2 CPUs | 2 GiB aggregate limits | VictoriaMetrics 1024 MiB + Collector 768 MiB + vmalert 128 MiB + Alertmanager 128 MiB = 2048 MiB; no simultaneous Prometheus allocation |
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

Planned observability subdivision (limits, measured acceptance still required):
VictoriaMetrics 900m CPU/1024Mi, Collector 700m/768Mi, vmalert 200m/128Mi,
Alertmanager 200m/128Mi = 2 CPU/2Gi. Initial requests respectively
250m/512Mi, 200m/384Mi, 50m/64Mi, 50m/64Mi = 550m/1Gi.
Collector memory limiter should start below its cgroup ceiling (e.g. 600Mi
with 128Mi spike allowance); batch and queue sizes require load validation.
VictoriaMetrics cache allowance (candidate `-memory.allowedBytes=768MiB`) is
not a process RSS cap; the 1024Mi container limit and measured headroom matter.
If this profile OOMs or drops telemetry at baseline rate, reduce cardinality/
collection or stop background work and explicitly rebudget before expansion.

Storage allocation against the **82 GiB currently free**: observability 15 GiB
(VictoriaMetrics 12 GiB, Collector future spool allowance 2 GiB, Alertmanager
state 1 GiB), Object Store 12 GiB, Postgres 8 GiB, two independent canary ledgers
2 GiB, results 10 GiB, image/build/log working space 8 GiB = **55 GiB**, leaving
about **27 GiB**. Keep 20 GiB host free. Both app datasets count even when stopped.
The existing Prometheus alternative has its own 15Gi request; running both
backends simultaneously is outside this budget and requires a separate decision.

## Collector and VictoriaMetrics implementation design (not deployed)

Use maintained upstream Helm charts for Collector Contrib and single-server
VictoriaMetrics, with operator dependencies disabled/absent; pin chart versions,
image digests and rendered values during implementation. Upstream releases
**Collector Contrib v0.166.0 and VictoriaMetrics v1.157.0** were inspected as
configuration reference candidates on December 2, not installed or yet accepted
as deployment pins. No Grafana, vmagent, VictoriaMetrics operator or cluster-mode
vminsert/vmselect/vmstorage split is needed for this one-machine lab.

Place a single Collector Contrib DaemonSet pod on nickstradlab in observability,
with a ClusterIP Service `otel-collector` exposing OTLP gRPC 4317 and HTTP 4318
(`/v1/metrics`, later signal paths as supported). This one pod serves both
application ingestion and the current one-node infrastructure collection; do
not accidentally collect host metrics once per replica. A future multi-node
layout needs per-node agents and a deliberate gateway routing decision.
Configure `otlp`, `hostmetrics`, `kubeletstats`, and `k8sattributes` explicitly,
collecting every 10–15 seconds. Use the node's actual tailnet IP for authenticated
kubelet HTTPS on 10250, service-account RBAC and validated CA/serving certificate;
test certificate SANs and RBAC against this k3s rather than enabling insecure
verification by default. Pod IP association or validated k8s.pod.uid resources
must work through the Service; do not assume source IP survives every proxy.

Hostmetrics uses only required read-only host filesystem mounts with correct
root_path; no hostNetwork, host PID access or privileged pod unless a named
receiver demonstrably requires it and a later review approves that scope.
Scope Kubernetes RBAC to required pod/namespace/node metadata and nodes/stats.
A singleton cluster-state receiver remains optional; avoid duplicate collection.
Memory limiter, attribute filtering, batch processor and bounded export queues
are first-class components. Drop unbounded attributes on resource AND datapoint
levels before exporting; disable unrestricted `target_info`/scope metadata.
Allow bounded project/service/instance/region/mode/outcome labels plus reviewed
per-metric catalogue dimensions: Object Store node_id, Gateway bounded tenant/
component/reason, and histogram bucket boundaries. Preserve these distinctions
when applying the allowlist; dropping them can collapse unrelated series. Stable
instance means a configured peer/fleet identity, never a UUID. Seed, object key,
run UUID, SQL/error text and credentials belong in evidence, not metric labels.

### Exact metrics export path

Choose the Contrib **`prometheus_remote_write`** exporter, instance ID
`prometheus_remote_write/vm`, to the single-server endpoint
**`http://victoria-metrics.observability.svc:8428/api/v1/write`**.
The older component spelling `prometheusremotewrite` is an alias in the inspected
v0.166.0; use the version's documented canonical spelling. This is remote-write
protocol, not a Prometheus server dependency. The VM ClusterIP Service and port
are planned names; neither exists yet. Illustrative exporter fragment only:

```yaml
exporters:
  prometheus_remote_write/vm:
    http:
      endpoint: http://victoria-metrics.observability.svc:8428/api/v1/write
      tls:
        insecure: true # private cluster transport; never a public listener
    translation_strategy: UnderscoreEscapingWithoutSuffixes
    target_info:
      enabled: false
    disable_scope_info: true
    resource_constant_labels:
      included: [service.name, service.namespace, service.instance.id, node_id, region]
    remote_write_queue:
      enabled: true
      queue_size: 1000
      num_consumers: 1
    max_batch_request_parallelism: 1
```

The eventual metrics pipeline is receivers → memory limiter → k8sattributes →
allowlist/filter transforms → batch → `prometheus_remote_write/vm`. Explicitly
allow pod-interface listening on OTLP ports within the pod, never host ports.
Use remote-write v1 with cumulative monotonic sums and cumulative explicit-bucket
histograms; incompatible temporalities/types can be dropped by this exporter.
Validate gauges, resets, timestamps, histogram buckets and naming end to end
against CSV before accepting an SDK or exporter change. If SDK defaults produce
deltas, select cumulative temporality or implement/test conversion; do not
silently lose data. Do not copy `send_timestamps` or `metric_expiration` from the
old pull-style Prometheus exporter into this different component.

Start with bounded in-memory export queues; a Collector restart can lose queued
metrics, and exhaustion/rejection must alert. This does not lose authoritative
campaign results, which stay on their own PVC. The 2 GiB spool allowance is
reserved for a later tested exporter `wal` configuration with a real disk bound
or admission/stop mechanism; a PVC request, `buffer_size` or truncation interval
is not a hard WAL byte limit. Do not blindly apply generic `sending_queue` or
file_storage recipes to this exporter. Prove retry/backpressure/outage behavior
and report dropped samples before claiming durable telemetry. SDK queues must
also be bounded and failure must not block application correctness indefinitely.

No vmagent initially: Collector already receives SDK data and collects node
telemetry; adding vmagent would duplicate collection/queueing. No VM direct
scrapes of applications and no app remote-write/VM endpoint configuration.
If a legacy Prometheus-format source must be read, only a Collector Prometheus
receiver may scrape it as a temporary compatibility input. VM's native OTLP
endpoint (`/opentelemetry/v1/metrics`) could be a later Collector-only exporter
alternative after compatibility evaluation, but is not the selected initial
path. Fan-out to additional metrics/trace/log backends is configured behind the
Collector without changing app destinations. Metrics-only VM is not a trace/log
store; do not enable unsupported signal pipelines until their backends exist.

### VictoriaMetrics retention, storage and query access

Plan one replica with retained local PVC, `-storageDataPath=/storage` and
`-retentionPeriod=30d`. **Do not translate Prometheus retentionSize=10GB into a
fictional VictoriaMetrics byte-retention flag.** VM's time retention and monthly
partition cleanup do not enforce a 12 GiB directory ceiling; retained data can
extend past the nominal period until whole partitions expire. Keep roughly 20%
working space within the proposed 12 GiB envelope: target data+index usage below
9 GiB and budget the rest for merges/operational variation. Calibrate disk/day,
series churn and sample rate through a representative week, accounting for the
partition deletion boundary; shorten retention or reduce ingestion before
projected usage exceeds the envelope, not after the disk fills.

Candidate `-storage.minFreeDiskSpaceBytes=21474836480` protects a 20 GiB free
space floor on the backing root filesystem by stopping writes when reached.
It is neither automatic cleanup nor a per-PVC quota; other host writers can
still consume that space. Alert/admission-stop before the floor (e.g. 25 GiB
free or VM directory over 9 GiB), stop new campaigns and reduce optional
workloads. Never delete app data as automatic recovery. Local-path PVC requests
are not enforced quotas; a hard per-directory cap needs separately tested
filesystem quotas or a dedicated bounded volume during later implementation.
No quota/filesystem changes occur in this pass. Account for index/merge overhead,
Collector queues, images, backups and both stopped app datasets.

Use a new reviewed Retain local-path class rather than the current default
Delete class. Plan an observability quota that admits VM, Collector and optional
alerting components (up to three PVCs/15Gi requests), not the unchanged retained
Prometheus alternative's one-PVC quota. Do not invoke its prerequisites/deploy
script to bootstrap the new backend. Backups leave this host; one host/local
volume remains one physical failure domain. There is no existing Prometheus
PVC or metrics history to migrate.

VM query API is `http://victoria-metrics.observability.svc:8428/api/v1/query`;
use native `/vmui/` privately through localhost kubectl port-forward and Tailscale
SSH. No ingress, NodePort, host port or public unauthenticated access. Network
policies allow application namespaces to Collector 4317/4318, Collector to VM
8428, required DNS/Kubernetes API/kubelet access, and authorized query/alert
clients to VM. Applications receive no direct backend path. NetworkPolicy is
L3/L4, so a query client allowed on VM8428 also needs trust or a later read-only
proxy for HTTP-path restrictions; it is not write authorization. App service
accounts do not receive Kubernetes port-forward/admin privileges.

### Error surfacing and acceptance

The Collector can scrape its own and VM's bounded operational metrics through
its Prometheus receiver and remote-write them into the same backend. A successful
scrape or exporter process alone is insufficient: send a bounded known OTLP test
metric through each receiver and query the expected value/labels in VM, then
exercise backend unavailability, export rejection and recovery. Check last sample
age explicitly; push telemetry has no inherent app `up` series. Durable campaign
completion records remain authoritative even when a job finishes between samples.

Plan **vmalert** to query VM and evaluate alert rules, then send notifications
to Alertmanager after Nick selects a destination and supplies secrets outside
Git. Recording rules/writes from vmalert remain disabled initially, keeping
Collector the sole metrics ingestion route. Test firing and resolution of
freshness, OOM/restart, capacity and correctness alerts; group campaign failures
and send completion digests separately. Expected 404/412/rejection/fault context
must not suppress correctness failures. External heartbeat is still needed for
total host/power loss. Telemetry of the pipeline cannot independently prove its
own outage; preserve CLI/result evidence and external notification checks.

Incident bundles retain source/image, campaign/workload spec, expected/actual
result, seed/replay, timestamps, logs/events, resource observations and VM
PromQL-compatible query results. Exclude credentials and unbounded metric labels.

References checked for this plan:
- [Collector v0.166.0 remote-write exporter and config](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.166.0/exporter/prometheusremotewriteexporter/README.md)
- [VictoriaMetrics single-server storage, retention, remote write and query API](https://docs.victoriametrics.com/victoriametrics/single-server-victoriametrics/)
- [VictoriaMetrics v1.157.0 storage flag definitions](https://github.com/VictoriaMetrics/VictoriaMetrics/blob/v1.157.0/app/vmstorage/main.go)
- [Collector Kubernetes components and access](https://opentelemetry.io/docs/platforms/kubernetes/collector/components/)

## Acceptance gates and sequencing

| Gate | Required evidence before advancing |
| --- | --- |
| Bootstrap / design Phase 1 | Actual node Ready, bound private listeners, storage-class semantics and SSH/Tailscale still active; collect service-restart/recovery proof only in a later authorized operational pass. Reboot recovery explicitly deferred pending Nick's authorization. |
| Campaigns / Phase 2 | For each project: small seed sweep and property run, then a larger bounded sweep with exact native coverage; intentional failure in a disposable test fixture yields preserved replay; reproduce it; cancel owned work; show missing-shard/incomplete reporting and artifact survival after pod loss. Fuzz mode exports/replays a known failure corpus where supported. |
| Observability / Phase 3 | Real host/pod CPU/memory/disk/restart/freshness signals, each app's bounded metrics, durable campaign summaries even for a job shorter than scrape interval, alert delivery/resolution and missing-telemetry test. Known SDK/OTLP metrics traverse Collector remote write and query correctly in VictoriaMetrics; data survives backend restart and measured growth fits retention/storage envelopes. Check rejection/queue loss, cumulative histograms/resets, labels and absence of direct app backend traffic. |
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
