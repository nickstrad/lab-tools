# Home Lab Platform — concurrent chunks

> **Prometheus is the selected backend as of 2026-12-03.** The active path is
> OpenTelemetry SDK → Collector → Prometheus remote write → Grafana. The
> VictoriaMetrics design and milestones below record the superseded 2026-12-02
> plan. Use the [current deployment and verification runbook](../platform/observability/README.md)
> for new work. Keep the application SDK → Collector boundary and validate
> app metrics in Prometheus.

Published breakdown for Nick's December 1 coordination brief, after the reviewed
OTel/VictoriaMetrics pivot landed as `f1dc65d`. Read the
[shared plan](home-lab-platform-plan.md), [Object Store plan](object-store-platform-plan.md)
and [Mini Gateway plan](mini-gateway-platform-plan.md) for detailed contracts.
The live baseline is k3s Ready on one physical host; the new telemetry backend
is planned, not deployed. Prometheus scripts remain a kept alternative.

## Ownership and scope

**Astra/Sol owns shared platform, scheduling, evidence and acceptance plumbing;
Opus/Sonnet owns project-native images, SDK integration, readiness, packaging and
canaries.** This separates file ownership while allowing both sides to start
immediately. Fresh subagent per implementation chunk, independent review before
landing, and normal project gates still apply. Side ownership is assignment,
not an active claim. Object Store landing remains Nick's responsibility; an
owner can prepare reviewable commits, but cannot mark an unlanded project
change done. Record that handoff as blocked/review with the exact revision.

This request executes only c00: documentation, board seeding and coordination
verification. The other rows define future bounded work, not a claim that Astra
has started it. Opus follows its own execution brief and claims before dispatch.
No cluster mutations occurred while producing this breakdown. Packaging chunks
produce offline artifacts; **only c14, c15 and c21–c25 describe live execution**
(and only within the stated safe scope). Future owner instructions and Nick's
hard limits still govern execution; a dependency is not permission to delete data.

Dependencies below must be **landed and pushed** before the dependent chunk
starts acceptance/landing. Exploration of a dependent interface may happen
read-only earlier; do not claim unfinished integration as passing. Multi-repo
done requires the app change landed through its own owner, immutable image
publication if required, and the lab-tools overlay/evidence pushed. Missing
registry access, notification credentials or sudo becomes an explicit blocker.

## Execution lanes

- Wave 1 after c00: Astra c01/c02; Opus c05/c06/c09/c10. Distinct files/repositories
  allow real overlap; simultaneous heavy builds must still honor host headroom.
- Wave 2: Astra c03/c04/c12; Opus c07/c08/c11/c18/c19 as dependencies permit.
- Wave 3: Astra c14/c20 and then c15; Opus c13/c16/c17. Independent review/render
  can overlap platform commissioning without shared writes.
- Wave 4: Opus c21 then c22; Astra c23 within campaign quota. The c21→c22 edge
  serializes live app stacks; stopped app PVCs stay counted in disk budget.
- Wave 5: Astra c24 actual elapsed baselines, then Opus c25 controlled faults.
  No seven-day result is fabricated and no destructive experiment is implicit.

Concurrency is scheduling permission only after dependencies, ownership and
capacity are satisfied. One background shard at 2 CPU/2 GiB plus one app at 2 CPU/3 GiB and
observability at 2 CPU/2 GiB remain the conservative ceilings. Full tierR/race/build/
benchmark work that cannot fit gets an exclusive separately measured window.
Namespace quotas and priority do not substitute for observing host pressure.

## Chunk index

| ID | Title | Owning side | Must land first |
| --- | --- | --- | --- |
| `c00-chunk-breakdown` | Publish chunk plan and coordination handoff | Astra/Sol | Reviewed pivot f1dc65d |
| `c01-platform-contracts` | Freeze runner and telemetry interfaces | Astra/Sol | `c00-chunk-breakdown` |
| `c02-platform-foundation` | Package namespaces, retained storage and resource classes | Astra/Sol | `c00-chunk-breakdown` |
| `c03-victoriametrics-package` | Package persistent single-server VictoriaMetrics | Astra/Sol | `c02-platform-foundation` |
| `c04-collector-package` | Package the shared OTLP Collector | Astra/Sol | `c01-platform-contracts`, `c02-platform-foundation` |
| `c05-object-images` | Build Object Store runtime and test-runner image contract | Opus/Sonnet | `c00-chunk-breakdown` |
| `c06-gateway-images` | Build Gateway runtime and test-runner image contract | Opus/Sonnet | `c00-chunk-breakdown` |
| `c07-object-sdk` | Add Object Store SDK telemetry at the adapter boundary | Opus/Sonnet | `c01-platform-contracts` |
| `c08-gateway-sdk` | Add Gateway SDK telemetry at the obs boundary | Opus/Sonnet | `c01-platform-contracts` |
| `c09-object-runtime-gaps` | Resolve Object Store readiness and peer-address recovery | Opus/Sonnet | `c00-chunk-breakdown` |
| `c10-gateway-readiness` | Make Gateway readiness reject drain and stale engine state | Opus/Sonnet | `c00-chunk-breakdown` |
| `c11-gateway-live-harness` | Separate tier R dependency ownership from Docker | Opus/Sonnet | `c06-gateway-images`, `c01-platform-contracts` |
| `c12-campaign-runner` | Implement finite Jobs and durable campaign results | Astra/Sol | `c01-platform-contracts`, `c02-platform-foundation` |
| `c13-native-campaign-profiles` | Map both projects into native simulation/property/fuzz profiles | Opus/Sonnet | `c05-object-images`, `c06-gateway-images`, `c12-campaign-runner` |
| `c14-observability-commission` | Install and verify the new shared telemetry path | Astra/Sol | `c03-victoriametrics-package`, `c04-collector-package` |
| `c15-alert-delivery` | Package and verify alert evaluation and notifications | Astra/Sol | `c14-observability-commission` |
| `c16-object-package` | Package the three-peer Object Store topology | Opus/Sonnet | `c05-object-images`, `c07-object-sdk`, `c09-object-runtime-gaps`, `c02-platform-foundation` |
| `c17-gateway-package` | Package Gateway with retained Postgres17 | Opus/Sonnet | `c06-gateway-images`, `c08-gateway-sdk`, `c10-gateway-readiness`, `c02-platform-foundation` |
| `c18-object-canary` | Build an independent immutable-object correctness canary | Opus/Sonnet | `c05-object-images`, `c01-platform-contracts` |
| `c19-gateway-canary` | Build independent SQL correctness and reuse canary | Opus/Sonnet | `c06-gateway-images`, `c01-platform-contracts` |
| `c20-workload-scheduler` | Add bounded workload phases and durable summaries | Astra/Sol | `c01-platform-contracts`, `c05-object-images`, `c06-gateway-images` |
| `c21-object-live-acceptance` | Verify ordinary Object Store use and finite live experiment | Opus/Sonnet | `c14-observability-commission`, `c16-object-package`, `c18-object-canary`, `c20-workload-scheduler` |
| `c22-gateway-live-acceptance` | Verify ordinary Gateway use and finite PG17 experiment | Opus/Sonnet | `c14-observability-commission`, `c17-gateway-package`, `c19-gateway-canary`, `c20-workload-scheduler`, `c11-gateway-live-harness`, `c21-object-live-acceptance` |
| `c23-campaign-acceptance` | Prove replay, failure, cancellation and result survival for both projects | Astra/Sol | `c13-native-campaign-profiles`, `c14-observability-commission` |
| `c24-longevity-baselines` | Collect actual seven-day baselines sequentially | Astra/Sol | `c15-alert-delivery`, `c21-object-live-acceptance`, `c22-gateway-live-acceptance`, `c23-campaign-acceptance` |
| `c25-controlled-faults-releases` | Run scoped recovery and sequential compatible release experiments | Opus/Sonnet | `c24-longevity-baselines` |

## Deliverables, acceptance and concurrency

### c00-chunk-breakdown — Publish chunk plan and coordination handoff

- **Produces / owned paths:** docs/home-lab-platform-chunks.md; plan link; seeded shared_state board; STATE checkpoint.
- **Acceptance:** Fresh review, push, one status per id, both protocol signatures and verification of both KB stores.
- **Concurrency and ownership reason:** Coordination-only; gives both sides stable interfaces and ownership before implementation.

### c01-platform-contracts — Freeze runner and telemetry interfaces

- **Produces / owned paths:** docs/contracts/ campaign/result schema and native command mapping; immutable image, artifact, OTLP naming/temporality contracts.
- **Acceptance:** Examples validate; unknown/missing fields fail clearly; actual seed coverage, incomplete/retry/cancel semantics, cumulative metrics and bounded catalogue labels agreed in file log.
- **Concurrency and ownership reason:** First Astra lane; Opus image and runtime-gap work can proceed from published plans without editing contract files.

### c02-platform-foundation — Package namespaces, retained storage and resource classes

- **Produces / owned paths:** platform/foundation/ manifests; namespace/LimitRange/ResourceQuota/priority/network-policy bases; runbook.
- **Acceptance:** Offline render verifies Retain class separate from current Delete default, app/background/observability budgets and preserved PVCs; no default storage-class mutation.
- **Concurrency and ownership reason:** Parallel with c01 and Opus app work; shared host policy has one platform owner.

### c03-victoriametrics-package — Package persistent single-server VictoriaMetrics

- **Produces / owned paths:** platform/victoriametrics/ pinned chart/digests/values/install/verify previews and operations notes.
- **Acceptance:** Render one private replica, retained storage, 30d retention and honest disk-floor behavior; known-sample query verifier; no operator or existing Prometheus edits.
- **Concurrency and ownership reason:** Can overlap c04 after foundation; distinct component paths and the common 2 CPU/2Gi envelope prevent separate budget assumptions.

### c04-collector-package — Package the shared OTLP Collector

- **Produces / owned paths:** platform/otel-collector/ pinned Contrib chart/config; OTLP4317/4318, remote-write, kubeletstats/hostmetrics/k8sattributes; verifier.
- **Acceptance:** Validate candidate release schema, receiver RBAC/cert plan, bounded labels/queues and cumulative remote-write to VM8428/api/v1/write; no direct backend app path.
- **Concurrency and ownership reason:** Parallel with c03 and Opus SDK adapters; owner controls the sole ingestion/fan-out interface.

### c05-object-images — Build Object Store runtime and test-runner image contract

- **Produces / owned paths:** Object Store production/test Dockerfiles and build/revision documentation; immutable image references.
- **Acceptance:** Compiled non-root runtime omits dev compiler and e2efault; runner preserves exact Go/Rapid/fuzz/sim tooling and writable evidence export; record digest/provenance.
- **Concurrency and ownership reason:** Immediate Opus lane beside Astra contracts/foundation; touches image/build files, not SDK/runtime fixes. Nick retains Object Store landing ownership.

### c06-gateway-images — Build Gateway runtime and test-runner image contract

- **Produces / owned paths:** Mini Gateway production/test/loadgen image definitions and build docs; pinned Go/DuckDB tooling.
- **Acceptance:** Non-root gateway handles SIGTERM; runner contains SQL assertions and exact supported DuckDB, no Docker socket; immutable digests and revision recorded.
- **Concurrency and ownership reason:** Parallel with c05 if resources allow; different repository and image paths keep both project lanes independent.

### c07-object-sdk — Add Object Store SDK telemetry at the adapter boundary

- **Produces / owned paths:** Object Store runtime/telemetry adapter plus tests and source dependency changes.
- **Acceptance:** Native JSON and SDK contract parity for catalogue, cumulative counters, resets and labels; SDK I/O stays out of deterministic core; only Collector endpoint; CSV unchanged.
- **Concurrency and ownership reason:** Parallel with c08/c09/c05 in disjoint paths; SDK owner alone edits Object Store go.mod/go.sum and telemetry code.

### c08-gateway-sdk — Add Gateway SDK telemetry at the obs boundary

- **Produces / owned paths:** Mini Gateway obs/runtime SDK integration, exporter config and tests.
- **Acceptance:** Preserve snapshot meaning, histogram buckets, counters and tenant fold; bounded retries/flush; native/SDK/CSV parity; no double-increment or backend configuration.
- **Concurrency and ownership reason:** Parallel with c07 and gateway image work; SDK owner alone edits Gateway go.mod/go.sum and obs packages.

### c09-object-runtime-gaps — Resolve Object Store readiness and peer-address recovery

- **Produces / owned paths:** Object Store probe/readiness behavior and UDP DNS refresh or tested stable peer-service design.
- **Acceptance:** Tests distinguish HTTP200 from readiness, bootstrap from convergence and liveness from partitions; replacement Pod-IP design and graceful drain are explicitly covered.
- **Concurrency and ownership reason:** Parallel with images/SDK where source files do not overlap; log specific runtime-file conflicts before editing; portable runtime correctness belongs to project owner.

### c10-gateway-readiness — Make Gateway readiness reject drain and stale engine state

- **Produces / owned paths:** Gateway health/readiness endpoint or compiled probe plus shutdown tests.
- **Acceptance:** Draining/stale publication fails readiness while supported liveness remains stable through DB outage; termination deadline and second-signal behavior tested.
- **Concurrency and ownership reason:** Parallel with image/obs work in separate files; this isolates the known HTTP200-during-drain gap.

### c11-gateway-live-harness — Separate tier R dependency ownership from Docker

- **Produces / owned paths:** Gateway external-PG17 mode, fixture/endpoint contract and tier R harness tests.
- **Acceptance:** Explicit external mode cannot remove external resources; native Docker workflow preserved; correct PG17/TLS/SCRAM/max-connections requirements exported to platform.
- **Concurrency and ownership reason:** Parallel with SDK/readiness packaging; no host Docker activation or longevity-DB targeting during implementation.

### c12-campaign-runner — Implement finite Jobs and durable campaign results

- **Produces / owned paths:** campaigns/ schema/Job templates and thin run/list/status/logs/results/replay/cancel interface; retained evidence/index.
- **Acceptance:** Bound deadlines/concurrency/backoff; durable per-attempt results, cancellation, partial/OOM/timeout classification and explicit replay; no new generic test framework.
- **Concurrency and ownership reason:** Parallel with backend packages and Opus images; platform owns scheduling/evidence without importing project internals.

### c13-native-campaign-profiles — Map both projects into native simulation/property/fuzz profiles

- **Produces / owned paths:** campaigns/profiles/object-store/ and mini-gateway/ profiles with explicit scripts/SQL selection and artifact manifests.
- **Acceptance:** Source-derived seed/replay behavior, pinned-seed dedup, E7 aggregate sweep retained, Gateway partial SQL scoped; property/fuzz/race separate; no fake landing-gate claims; runner image matches the combined landed native-test source.
- **Concurrency and ownership reason:** Parallel with telemetry commissioning; project expertise owns profiles, Astra owns generic runner. Coordinate runner interface changes through log.

### c14-observability-commission — Install and verify the new shared telemetry path

- **Produces / owned paths:** Reviewed live install evidence, resolved digests, VM persisted query results, private access and recovery runbook.
- **Acceptance:** Recheck live k3s first; apply only scoped observability resources; known OTLP via both receivers reaches VM, node/pod metrics work, permissions/freshness/rejection/recovery checked; no Prom migration.
- **Concurrency and ownership reason:** Cluster-mutating chunk, separate from packaging. Serializes observability writes; offline Opus work continues. Sudo steps wait for Nick; no reboot or unrelated networking.

### c15-alert-delivery — Package and verify alert evaluation and notifications

- **Produces / owned paths:** platform/alerting/ vmalert/Alertmanager config, bounded correctness/freshness/capacity rules and delivery evidence.
- **Acceptance:** Test firing and resolution; credentials external, notification destination supplied by Nick; recording-rule writes disabled initially; aggregate limits still fit.
- **Concurrency and ownership reason:** Can overlap app packaging; only alert paths owned here. Delivery remains blocked if destination/credentials unavailable, not falsely done.

### c16-object-package — Package the three-peer Object Store topology

- **Produces / owned paths:** Project portable Kustomize base plus apps/object-store/ lab overlay, client/peer services, retained PVCs/probes/policies.
- **Acceptance:** Three single-replica regional peers with TCP/UDP bootstrap and declared 3 GiB/2 CPU ceiling; no claim of routed9-node coverage or host HA; low-data profile and optional drivers; rebuild/pin runtime image from the combined source including required SDK/readiness changes.
- **Concurrency and ownership reason:** Parallel with c17; deployment-free render validation here, with project base reviewed/landed through Nick before pinned overlay is finalized.

### c17-gateway-package — Package Gateway with retained Postgres17

- **Produces / owned paths:** Project base plus apps/mini-gateway/ overlay; PG17 PVC/fixtures, gateway config/Secret references/probes/policies.
- **Acceptance:** One replica, tested zero-surge/Recreate budget includes cancel connections and reserve; no committed secrets; non-destructive stop; aggregate 3 GiB/2 CPU ceiling; rebuild/pin runtime image from the combined source including required SDK/readiness changes.
- **Concurrency and ownership reason:** Parallel with c16; separate project/overlay paths. Tier R external mode is needed for its campaign, not ordinary baseline deployment.

### c18-object-canary — Build an independent immutable-object correctness canary

- **Produces / owned paths:** Project objcanary, bounded independent ledger/image/tests; optional apps/object-store canary overlay fragment.
- **Acceptance:** Intent/acknowledgement ambiguity survives restart; bytes/checksum through peers with explicit convergence windows; planted fixture detects wrong data; no expected state only in tested store.
- **Concurrency and ownership reason:** Parallel with runtime/SDK work; coordinate app overlay fragment ownership with c16 before editing shared kustomization.

### c19-gateway-canary — Build independent SQL correctness and reuse canary

- **Produces / owned paths:** Project SQL canary, ledger/image/tests; optional gateway overlay fragment.
- **Acceptance:** Known results, commit ambiguity, rollback/cancel/SQLSTATE and supported session-reset/reuse checks; separate fixtures; no claimed database tenant isolation from shared role.
- **Concurrency and ownership reason:** Parallel with c18 and backend packaging; coordinate overlay kustomization with c17 to avoid shared-file writers.

### c20-workload-scheduler — Add bounded workload phases and durable summaries

- **Produces / owned paths:** campaigns/workloads/ generic idle/normal/peak/burst/recovery scheduler and project invocation profiles.
- **Acceptance:** Record offered/achieved/missed work, bounds and phase transitions; preserve Gateway SHORTFALL3 and Object Store partial-success summaries; traffic is not correctness oracle.
- **Concurrency and ownership reason:** Parallel with canaries; platform owns scheduling while native binary behavior remains project-owned.

### c21-object-live-acceptance — Verify ordinary Object Store use and finite live experiment

- **Produces / owned paths:** Object Store deployment/finite experiment evidence and stop/recovery runbook.
- **Acceptance:** Normal client use independent of workload; data survives stop/redeploy, peer-IP replacement, canary continuity, SDK→VM metrics and bounded growth; capture exact image/PVC IDs.
- **Concurrency and ownership reason:** Cluster-mutating; one selected app stack only. Offline work and one admitted small campaign may coexist; no full 9-node/race experiment in longevity budget.

### c22-gateway-live-acceptance — Verify ordinary Gateway use and finite PG17 experiment

- **Produces / owned paths:** Gateway/PG17 ordinary-use and scoped live-campaign evidence; drain/stop/restore runbook.
- **Acceptance:** TLS/SCRAM, committed persistence, drain/readiness, static rollout connection limits, SQL canary and SDK→VM telemetry; finite SHORTFALL preserved.
- **Concurrency and ownership reason:** Explicit dependency on c21 serializes app live windows: safely stop Object Store first, retain its PVCs. Large tier R requires exclusive measured budget, not automatic admission.

### c23-campaign-acceptance — Prove replay, failure, cancellation and result survival for both projects

- **Produces / owned paths:** docs/evidence/campaigns/ small then bounded larger native sweeps/property/fuzz runs and failure/cancel/replay bundles.
- **Acceptance:** Actual coverage not requested ranges; intentional disposable assertion failure preserved/replayed; missing shard incomplete, OOM separate; evidence survives pod loss and missed scrape.
- **Concurrency and ownership reason:** May coexist with one app only under 2 CPU/2 GiB campaign quota; heavyweight race/benchmarks/full live topology get a separate quiet window.

### c24-longevity-baselines — Collect actual seven-day baselines sequentially

- **Produces / owned paths:** Per-app seven-day incident/resource/traffic/canary evidence, bounded retention and measured capacity recommendation.
- **Acceptance:** At least seven elapsed days for each app, gaps/outages documented; independent ledgers, disk growth/queue/memory trends and delivery path intact; not done after deployment.
- **Concurrency and ownership reason:** Run apps sequentially initially and retain both datasets; low-impact offline work continues. No concurrent two-stack claim until a measured rebudget is accepted.

### c25-controlled-faults-releases — Run scoped recovery and sequential compatible release experiments

- **Produces / owned paths:** experiments/ project fault profiles, incident bundles and verified upgrade/stop/rebuild procedures.
- **Acceptance:** Time-bounded pod-only dependency/peer interruption and recovery; mixed wire/disk compatibility and backup restore checks before rollback claims; no admin network targets.
- **Concurrency and ownership reason:** After baseline only; one selected app, dedicated disposable fixtures. Destructive disk/volume tests and reboot stay outside scope without Nick explicit authorization.

## Image integration rule

c05/c06 deliver reusable image definitions and initial build evidence, not a
permanent digest for code that has yet to land. Every downstream consumer must
rebuild and publish from the **combined landed application revision** containing
its required SDK/readiness/harness/canary changes, then pin that digest and
record the source SHA. In particular c16/c17 must not reuse early runtime images
that predate c07–c10; c13 must build its runner from the actual native-test
revision, and c22 must use a runner containing c11's external-dependency mode.
Repeat image smoke/contract checks after integration. Nick's Object Store
landing ownership still applies. This is an integration acceptance requirement,
not a dependency cycle back into the initial image-definition chunks.

## Shared-file and interface rules

The contract owner (c01) owns the schema and shared telemetry contract. Project
owners propose changes through the file log; they do not silently add a second
interface. Changes to image manifests, shared kustomizations, go.mod/go.sum or
common runtime files require explicit path handoff if two chunks would overlap.
The side owner serializes its agents on those paths; separate worktrees alone
do not resolve semantic conflicts. STATE/README updates should be short and
land promptly under the main lock. Neither side edits the other's worktree.

All application telemetry goes to Collector ports 4317/4318. Only Collector exports to
VictoriaMetrics port 8428 at /api/v1/write; query clients and vmalert are private readers.
Current custom OTLP JSON adapters are interim inputs, not completed SDK adoption.
SDK migration preserves native CSV artifacts and deterministic core constraints.
The kept Prometheus scripts and their one-PVC quota are not a foundation for the
new backend. c02/c03/c04 jointly obey the 15 GiB observability disk envelope and 2 GiB
memory budget; running a second metrics backend requires an explicit rebudget.

## Live coordination and migration

Canonical work folder: `~/AI/shared_state/home-lab-platform/`. The adopted host
protocol is `~/AI/shared_state/README.md`; the
[repo KB entry](../kb/data/shared-state-protocol.md) explains it. One status per
chunk is seeded in `chunks/<id>.md` until the announced CLI migration. Root
STATE.md remains the mission record; the generated BOARD.md is only a view.

Before migration, use the current first-claim/owner-only-write protocol, atomic
status replacement, checkpoint heartbeats, and append to log.md under its flock.
Serialize main merges with the adopted fail-closed main.lock; never edit Opus's
terminal or send it commands. Record stale work without stealing claims.

Opus separately owns `sstate` (SQLite leases), the agent_work amendment, local KB
stores/paradigm entry, and portable shared_state/agent_work templates. Those are
parallel coordination-tool deliverables under separate briefs, not duplicate
platform implementation chunks. Keep using the folder until **Opus posts the
migration and actual commands** in log.md. Then stop hand-editing coordination
data: claims/status/heartbeats go through the tool with actor `astra` or `opus`,
using actual CLI syntax from its README. No direct SQL writes. Direct SQL reads
are read-only; useful queries are saved under the declared agent_work queries
path with purpose/DB/date/author headers. Import these same 26 IDs, dependencies,
side assignments, actual owner/state and handoff notes; do not reset live work.
Map legacy unclaimed to tool todo; done remains done. The c00 live claim belongs
to astra until completed/released or migrated according to the announced procedure.

Astra has reviewed/adopted the current protocol and verified both existing KB
entries (root kb doctor: 0 failures / 0 warnings). Opus authors the upcoming root
`data/shared-state-paradigm.md` **only after the CLI lands and is live**; Astra
then independently verifies search/doctor and logs the result. Astra also
reviews the portable templates before/within landing, without duplicating
Opus's writing. These follow-up reviews are not falsely marked complete here.

## Marking a chunk done

Record reviewed revision(s), published commit/image digest, evidence location,
checks performed and limitations in its status and log. For packaging, live
verification is deliberately a later chunk. For live work, a zero exit code is
not proof: retain actual readiness/query/correctness/replay evidence. Mark done
only after the relevant main is pushed and required acceptance is met. Keep
blocked sudo/credential/owner decisions explicit. Never delete existing PVCs,
change SSH/Tailscale, target the control plane, or claim safe rollback for
incompatible persisted state. No secrets in files, board, SQLite or Git.
