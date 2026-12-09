# Home Lab Platform — current state

**aiusage cloud addenda published:** branch `feat/ai-usage`, implementation
8d33809381a53fb41fd09fa7a39cfd201dc14c6f, based on published b7b48f9. Scope:
`/root/briefs/ai-usage-brief.md` Addendum and Named additions only. Live reads
succeeded for Browser Use balances and ElevenLabs quota/overage. GitHub billing
returned 404; Perplexity analytics returned 401. Other named platforms and
inventory additions have blockers in
[aiusage survey](aiusage/README.md#cloud-billing-addenda). Unit/race/vet/gofmt/diff
checks, portable CGO-free builds and combined live binary check pass. Next:
Twin owns tweak dispatch/landing. No merge or separate review chain, per brief.
No detached processes; temporary worktree is cleaned after verified publication.
Resume from [tool state](aiusage/STATE.md).

**mstate agent_work update complete:** branch `feat/mstate-agent-work`;
implementation 79b85fd, knowledge/docs 4ad11f0. Full suite 61 PASS; independent
Claude Opus review NITS, no blockers. [mstate state](mstate/STATE.md) has resume
instructions; reports are `/root/runs/dsa-ch456/mstate-agentwork.*`. Twin owns
landing. Worktrees cleaned; Go conversion is a plan only; no live adoption.

**Next labexp plan (PLAN ONLY, not approved, 2026-12-04):** [labexp as a platform: artifact contract, adoption, published artifacts and backup](docs/labexp-artifact-pipeline-plan.md). Nothing in it starts before the Stage 1 soak's outcome is recorded.

## labexp continuous operation plan v2 (self-driving queue, repos decoupled) — APPROVED 2026-12-04, Stage 1 building

**Approval.** Nick approved the plan on 2026-12-04 at 15:01 CT, in chat,
relayed by Twin in `~/briefs/labexp-stage1-build-brief-2026-12-04.md`. His
words: "Approve the decoupled queue model and Stage 1 with the recommended
defaults." That approves all eight §9 defaults:
- the model and Stage 1;
- round-robin, weight 1, shuffle off;
- knobs off in Stage 1;
- assertions on where an item can switch them;
- a budget of 2000m / 2 GiB;
- artifacts from `origin/main` only;
- no per-failure notifications: a digest, and Twin raises machine-down only;
- the bridge at `labexp/labext/`, with lab-tools building the artifacts.

### Stage 1 build tracker

Update this at every change of state. Details and verdicts are in
`~/briefs/labexp-stage1-build-result-2026-12-04.md`.

- **Seats and review** (Nick's seat change 2, 2026-12-04, which supersedes
  the first): Sonnet agents build, and each item lands on origin/main when
  its test gate is green, with no per-item review gate. After every item has
  landed and before rollout, Opus does one final pass over the whole Stage 1
  diff and may change code itself. No Fable, Neon or Astra review for this
  build.
- **Running now:** 72 h unattended soak of the three items, 2026-12-04T23:01:35Z to 2026-12-07T23:01:35Z. No human or AI actions. Outcome is appended to the result file at the end.

| Item | State |
| --- | --- |
| B1 registry sync and lint | landed (e2ffbce) |
| B2 fingerprints and capture | landed (32dbe8d) |
| B3 cycle scheduler | landed (babafa3) |
| B4 assertions enforcement | landed (1b5d06a) |
| B5 quarantine and probation | landed (98de4ca) |
| B7 run identity | landed (e0f8c42, with B13) |
| B8 GC timer and STATUS/DIGEST | landed (ba5f00c) |
| B11 artifact builder (source form) | landed (69c766d) |
| B12 artifact store | landed (69c766d) |
| B13 queue picks the artifact per commit | landed (e0f8c42) |
| Opus final pass (whole Stage 1 diff since 77a8e55) | PASS (fixes landed through 85c5fcc) |
| Rollout: reinstall, restart, wrappers, rotation on | done 2026-12-04 23:01Z (binary 07cc15eabb38, timers on, daemon restarted on the same flags) |
| Gauntlet, fresh-agent repro, 72 h soak | gauntlet PASS; fresh-agent repro PASS; 72 h soak RUNNING until 2026-12-07T23:01Z |

Paragraphs below that say "not approved" or "awaiting approval" predate this approval.


[The plan](docs/labexp-continuous-operation-plan.md) is a plan only. No
campaigns, unit, live-registry or target-repo changes were made, and nothing
in v1, v2 or the decoupling revision is approved.

**Decoupling revision (Fable, at Nick's direction, 2026-12-03).** Repos no
longer know about labexp or lab-tools:
- A repo's only job is to be buildable into a runnable artifact that follows
  the generic [artifact contract](labexp/labext/ARTIFACT-CONTRACT.md). The artifact
  names its own inputs, and the contract names no runner.
- lab-tools owns the wrappers, in the new [`labexp/labext/`](labexp/labext/README.md)
  bridge folder: one folder per artifact, holding `artifact.yaml` (the
  artifact in its own terms) and `labexp.yaml` (the queue registration), plus
  `queue.yaml`.
- [`labexp/INTERFACE.md`](labexp/INTERFACE.md) is now the wrapper side only.
  Its fields, capabilities and validation are unchanged, and no labexp code
  changed.
- The in-repo `.labexp.yaml` idea and repo items OS-1 and MG-5 are withdrawn.
- Artifacts will be built from the repos by a lab-tools build step. It is
  planned as B11 (builder), B12 (store by commit) and B13 (the queue picks
  the artifact for a commit), and is not built.

**What exists in `labexp/labext/`:**
- Wrappers for the three registered items: object-store `dst-e1-put-get` and
  `erasure-roundtrip`, and mini-gateway `loadgen-conservation`.
- The manifests moved there from `labexp/manifests/`. They parse with labexp
  built from main, and have not been applied to the live daemon.
- Stubs: the `build` recipes, the artifact binding (`repo.localPath` is
  still a source checkout), and `queue.yaml`, which nothing reads until B1.

**Model (unchanged by the decoupling):**
- The daemon cycles enabled items round-robin, or shuffled from a recorded
  seed, forever.
- Each run records its seeds, sampled config knobs, assertions mode and the
  artifact's commit.
- Every outcome is saved as a bundle with a fingerprint, and the queue moves
  on.
- A repeatedly failing item is quarantined and automatically retried on a
  new commit or after a cool-off, while the rest keep cycling.
- Analysis, including optional AI triage, reads the saved records later.

Code facts:
- Self-refill without a campaign already exists (`continuous.enabled`).
  Aging-fair packing approximates round-robin.
- Knobs, an assertions switch, registry sync, a quarantine state and artifact
  identity don't exist yet.
- A throwaway-store probe found that SIGSEGV, `os.Exit` and the go test
  timeout share one fingerprint, and that one bug gets a different
  fingerprint at each seed.
- Correction: mini-gateway's working checkout is 12 commits behind
  `origin/main`, not ahead. Nothing needs pushing, but the registered item
  tests stale code until artifacts are built from `origin/main`.

The build list is B1–B13 and the validation list is V1–V12. Stage 1 is about
5–6 agent-days. The plan ends with eight decisions for Nick. Decisions 1, 3
and 6 were reworded by the decoupling, and decision 8 (where the bridge
lives and who builds artifacts) is new.

labexp parses, validates and records an optional per-item `interface:`
block (landed at 7d02551, reviewed by Fable). Apply the wrapper manifests
only with a labexp built from main: the 17:15 binary in `~/.local/bin`
rejects the block.

## Experiment runner, 2026-12-03

Two local object-store E1 sweeps covered requested seeds 43–46. Each also ran
the harness's two pinned seeds. Both passed. The measured P90 wall time was
2.342 seconds. The mini-gateway loadgen conservation test passed, and replaying
a deliberate failure at seed 47 reproduced its fingerprint on attempt 2.

The k3s Job runner wrote to the retained results volume, and a cancellation
test removed its Job. The scenario runner passed both a naturally completing
workload and a five-second workload with cooperative shutdown. Both canaries
passed and Kubernetes removed the temporary namespaces. A third scenario
verified a positive PromQL assertion through the Kubernetes service proxy.

The installed user daemon completed the two-item `acceptance-e1` campaign
and the `acceptance-v5` campaign after upgrading its SQLite database.
Grafana loaded eight overview panels and nine detail panels. A query from the
Grafana pod returned two successful `dst-e1-put-get` runs in Prometheus. See the
[runner quickstart](labexp/README.md) and the
[namespace manifests](platform/labexp/README.md).

## Artifact backups, 2026-12-03

The [artifact-backup CLI](artifact-backup/README.md), loader and rclone are
installed under `~/.local/bin` on nickstradlab. The R2 bucket is
`lab-artifacts`, with backup prefix `artifacts/v1`. Infisical injection,
upload, repeat skip, and byte-for-byte restore passed. The Artifact Backups
dashboard is provisioned, and Prometheus recorded the smoke runs.
GitHub discovery succeeded for both configured repos, with zero published
release assets. Unattended Infisical machine authentication passed a systemd
service run, and the daily timer is enabled for 03:30 UTC with up to 15 minutes
of jitter.
See the [Linux runbook](kb/writeups/artifact-backup-r2.md) for commands.

> **Prometheus is the selected backend as of 2026-12-03.** The active path is
> OpenTelemetry SDK → Collector → Prometheus remote write → Grafana. The
> VictoriaMetrics design and checkpoints below record the superseded 2026-12-02
> plan. Use the [current deployment and verification runbook](platform/observability/README.md)
> for new work. Keep the application SDK → Collector boundary and validate
> app metrics in Prometheus.

> **Portable shared_state and agent_work templates landed 2026-12-02 (Opus).**
> Canonical pointers: https://github.com/nickstrad/lab-tools/tree/main/shared_state
> and https://github.com/nickstrad/lab-tools/tree/main/agent_work (indexed in
> README.md). Generalized from the live ~/AI/shared_state instance (protocol v2 on
> sstate); sstate is the source of truth for mechanics (drift pass done; one marked
> example copy). Briefs: shared-state-generalized and shared-state-sot-note
> (2026-12-01). Astra reviewed 7e85b02/0311507 (bootstrap, path validation, query
> copy, drift grep: pass); its last finding (kb Verify block) is fixed in 9142161;
> Astra final PASS on the merged revision is pending in the sstate log.

> **sstate landed 2026-12-02 (Opus).** `sstate/`: Go CLI that owns shared_state
> coordination data in SQLite (WAL) with TTL chunk leases, append-only events,
> read-only `query`, legacy import and tested `examples/`. Brief:
> ~/briefs/shared-state-cli-brief-2026-12-01.md. Built by a fresh Opus subagent;
> reviewed by the Opus orchestrator (tests, -race, fuzz, import of a copy of the
> live board, write-refusal probes). Migration of ~/AI/shared_state/home-lab-platform
> follows and is announced in its log.

## Current deployment, 2026-12-03

- K3s on nickstradlab runs Grafana 13.2.1, Prometheus via chart 31.0.1 and
  Collector Contrib 0.166.0. Prometheus uses a bound 15 GiB Retain-class PVC.
- Nick confirmed the **Lab OTLP Heartbeat** dashboard on 2026-12-03.
  The Go heartbeat Deployment is scaled to zero after acceptance. Collector,
  Prometheus, and Grafana remain running. Use
  `platform/observability/heartbeat.sh start` to re-enable the 15-second test.
- Host metrics landed 2026-12-03 through the `observability/otel-host-agent`
  DaemonSet (`host_metrics`, hostNetwork, read-only `/hostfs`, no listening
  ports), which sends OTLP to the shared Collector. The Collector stays on the
  pod network with its NetworkPolicy. Grafana dashboard
  **Lab / Lab Host Metrics** (`lab-host-metrics`). Check with
  `platform/observability/verify-host.sh`. Apply single parts with
  `platform/observability/apply.sh`.
- Only Grafana has a private tailnet HTTPS route. Collector and Prometheus use
  ClusterIP services. Check fresh samples with `platform/observability/verify.sh`.
- The previous design below is historical. No VictoriaMetrics instance or
  data migration was involved.

## Historical backend decision, 2026-12-02

**OpenTelemetry SDK → shared Collector → VictoriaMetrics**. Collector is the
only application ingestion/fan-out point, exposing OTLP gRPC/HTTP and exporting
metrics with `prometheus_remote_write` to the planned single-server private
`http://victoria-metrics.observability.svc:8428/api/v1/write` endpoint.
No app-to-backend traffic or direct app scrape bypass. Existing custom OTLP
adapters are interim wire-compatible inputs, not already SDK instrumentation.
Future SDK changes stay outside deterministic cores; CSV evidence is unchanged.
Prometheus scripts remain unchanged as a kept alternative, not deprecated.

[Shared plan](docs/home-lab-platform-plan.md),
[Object Store plan](docs/object-store-platform-plan.md),
[Mini Gateway plan](docs/mini-gateway-platform-plan.md), and
[runbook](runbooks/home-lab-platform.md) cover the new path. The exporter schema
was researched against Collector Contrib v0.166.0; VM v1.157.0 is the reference
candidate. These are not deployed pins; implementation must pin charts/digests.

The observability budget stays 2 CPU/2Gi limits: VM 900m/1024Mi, Collector
700m/768Mi, vmalert 200m/128Mi, Alertmanager 200m/128Mi. Storage stays 15Gi:
VM12 + future Collector spool2 + alert state1. Total planned host allocation
55Gi leaves about27Gi against current free space; preserve20Gi host floor.
VM30d time retention has no equivalent of Prometheus10GB byte retention.
Measure index/partition/merge growth, bound queues and do not mistake local-path
requests or VM's free-disk rejection threshold for an enforced PVC disk quota.

## Workflow and next actions

Current worktree `/home/nick/Software/lab-tools-otel`, branch
`docs/otel-victoriametrics`; main checkout `/home/nick/Software/lab-tools`.
OTel/VM plan review passed and the pivot was pushed as f1dc65d.
No deployment is authorized by this ruling. Future work starts from the live
cluster baseline, with separately reviewed retained storage, Collector and VM
packaging, known OTLP→VM query proof, backpressure/freshness checks and alerting.
Prior script review and plan evidence remain in docs/evidence/ as historical
records; prior Prometheus acceptance describes the kept alternative only.

Nick's later coordination brief was also read in full. After this landing,
Astra will publish discrete concurrent chunks, seed ~/AI/shared_state and
review/adopt the shared protocol/KB with Opus using files only. Opus's skeleton
was observed first; Astra posted an ownership/handoff note in its log while
finishing this plan. STATE remains the mission record.

Plan diff passed fresh independent review through d88db32; report:
[OTel/VM review](docs/evidence/otel-vm-plan-review.md) (f06c08d).
Merged Opus's published shared-state KB work (origin/main 1f5c937) without
conflicts. Root verified the lab KB search and doctor: 0 failures/0 warnings.
All infra/platform files remain byte-for-byte unchanged from 361712f.


## Coordination breakdown checkpoint

Astra is publishing [the concurrent chunk plan](docs/home-lab-platform-chunks.md)
on branch astra/c00-chunk-breakdown, worktree /home/nick/Software/lab-tools-chunks.
26 stable chunks: Astra/Sol shared platform/campaign/evidence work, Opus/Sonnet
project images/SDK/readiness/packaging/canaries; live app checks explicitly
serialize on this one host. This pass implements c00 only, not those future
components. Fresh review and board seeding follow publication.

Opus drafted the file protocol first; Astra reviewed it and countersigned in
~/AI/shared_state/home-lab-platform/log.md. Both existing KB stores were checked;
root kb doctor reports 0 failures / 0 warnings. Opus's KB publication 1f5c937 is retained.
No duplicate protocol/KB authoring by Astra. Opus now owns sstate CLI/SQLite
leases, the agent_work/KB amendment and portable templates; Astra read all FYI
briefs and will use actor astra after the posted migration. Astra reviews the
portable templates before landing and verifies the root paradigm entry after
the tool is live; these follow-ups are pending, not claimed complete.

Chunk breakdown review PASS through 5d3b970, recorded in
[docs/evidence/chunk-breakdown-review.md](docs/evidence/chunk-breakdown-review.md)
(commit 4ef2bdb). Validated 26 unique IDs, all dependencies, acyclic ordering,
ownership/concurrency and downstream combined-source image rebuild gates.
The next checkpoint is publication and non-overwriting board seeding; only
c00 is owned by Astra in this pass.

## Published coordination result

Chunk plan published to origin/main at d415c46; remote equality verified.
All 26 status files exist under ~/AI/shared_state/home-lab-platform/chunks/;
BOARD.md regenerated and checked. c00 is done with its publication commit;
25 implementation chunks were unclaimed at seeding (02:37:11 UTC). Its legacy
claim was released after completion. The log announces complete-board import
readiness to Opus; do not treat later claims as still unclaimed from this snapshot.

Astra's requested Parts 1, 2 and existing-protocol Part 4 verification are done.
The additional future reviews remain pending Opus's ready notices: portable
agent_work/shared_state templates before landing, and root shared-state-paradigm
KB entry after sstate lands and migration is live. Continue the current protocol
until the migration notice; after that all coordination CRUD uses the tool only.
No application or cluster changes were made by these documentation tasks.

## AI usage reporter — build complete for branch handoff, 2026-12-09

Goal/spec: `/root/briefs/ai-usage-brief.md`. Branch `feat/ai-usage`, based on
origin/main f1b32d5; implementation a66dce3bc41aefa67d89e275fde3e65c16ad6b88.
Survey and gaps: [aiusage/README.md](aiusage/README.md). Four routes verified;
Muse command verified but server returned no allowance. Go adapters, table/JSON,
provider parsing tests and executable isolation checks are implemented. Live JSON
smoke passed for the four routes, with Muse unavailable. Unit/race tests, vet,
gofmt, diff check, parser fuzzing and both required cross-platform builds pass.
[Tool state](aiusage/STATE.md) records live failure-isolation evidence and the
successful final recheck. Next: Twin dispatches Astra's tweak pass on this branch.
No merge or separate review chain
per this brief; Twin owns the subsequent Astra tweak pass and landing.
Resume by creating a fresh worktree from `feat/ai-usage`; the temporary build
worktree is cleaned after verified push. No background build agents are running.
