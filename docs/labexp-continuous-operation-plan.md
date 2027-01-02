# labexp continuous operation plan, v2: a self-driving queue

**Status: APPROVED by Nick, 2026-12-04 15:01 CT.** Nick approved this in
chat and Twin relayed it in `~/briefs/labexp-stage1-build-brief-2026-12-04.md`.
His words: "Approve the decoupled queue model and Stage 1 with the
recommended defaults." All eight §9 decisions are approved at their
defaults. Stage 1 is being built. Stages 2 and 3 still need their own
go-ahead where §9 says so (knob bounds, budget changes).

*(History: this plan was proposed 2026-12-03, and the v1 decisions D1–D6
were never approved.)*

This is a plan only. It created no campaigns. It changed no units, no
daemon flags, nothing in the live registry, and nothing in the object-store
or mini-gateway repos. The decoupling revision moved the manifest files into
`labexp/labext/` without changing what they register.

**Decoupling revision (2026-12-03, Fable, at Nick's direction).** The repos
no longer know about labexp or lab-tools:
- A repo's only job is to be buildable into a **runnable artifact** that
  follows a generic [artifact contract](../labexp/labext/ARTIFACT-CONTRACT.md).
- lab-tools owns the **wrappers** that adapt each artifact to the queue, in
  the [`labexp/labext/`](../labexp/labext/README.md) bridge folder.
- The registry is filled from `labexp/labext/`, not from manifests inside repos.
- Artifacts will be built from the repos by a build step in lab-tools
  (B11–B13). That pipeline is planned here and not built.

This changes §3, §5.1, §6.1, the build list, the stages and decisions 1, 3
and 6, and adds decision 8. The queue policy, capture, fingerprinting and
quarantine design are unchanged.

- **Briefs:**
  - `~/briefs/labexp-continuous-hands-off-brief-2026-12-03.md` (v1)
  - `~/briefs/labexp-queue-model-revision-brief-2026-12-03.md` (v2,
    which changes the design center)
  - `~/briefs/labexp-decouple-fable-brief-2026-12-03.md` (the decoupling
    revision)
- **Author:** Opus orchestrator (v1, v2). Fable (decoupling revision).
- **Review:** Opus self-review of v2 against both briefs and against the
  code and live evidence cited here. Fable self-check of the decoupling
  revision against the landed files and both repos. This is a docs-only
  plan, which the briefs permit. Any code built from it gets an independent
  review.
- **Superseded:** v1 (`09e4a12`) was built around campaigns that an AI seat
  creates and triages. v2 replaces that design center. v1's audit
  evidence, capture gaps, checkout hygiene, budget and GC sections carry
  over in revised form below.

## The machine in one paragraph

A repo is built into a **runnable artifact** that follows the
[artifact contract](../labexp/labext/ARTIFACT-CONTRACT.md). The repo knows nothing
about labexp. For each artifact, lab-tools keeps a **wrapper** in
[`labexp/labext/`](../labexp/labext/README.md) that registers its harnesses with labexp
through the [wrapper interface](../labexp/INTERFACE.md). labexp reads
`labexp/labext/` and keeps a **registry** of enabled items. The daemon cycles that
registry on its own, round-robin by default or shuffled per cycle on
request, and loops forever.

Every run gets:
- the next seeds from that item's cursor,
- a recorded sample of the item's declared config knobs,
- assertions on wherever the item supports them.

Every outcome is saved the same way: a store row, an artifact bundle, and
the resolved config. That holds for a pass, a test failure, a panic, a
SIGSEGV, a timeout or an OOM kill.

Failures are fingerprinted and deduplicated. Then the queue **moves on**.
An item that fails the same way repeatedly goes into **quarantine**. It
stops using budget while everything else keeps cycling, and it gets
another try on the next commit or after a cool-off.

No AI and no human is in the loop. Analysis happens later, offline, from
the saved records. Nick approves the **policy** once: order, budget, knob
bounds and assertions default.

---

## 1. Twin's reading of the model, checked against the code

| # | Model element | What the code does today | Verdict |
| --- | --- | --- | --- |
| 1 | **Registry, not campaigns** | The registry is the `repos` and `experiments` tables in `~/.local/share/labexp/labexp.db`. You fill them by running `labexp exp apply <manifest>` per file, by hand. Nothing scans for manifests on disk. The `~/.config/labexp/repos/` and in-repo `.labexp.yaml` locations described in `docs/labexp-plan.md` §5 are **not implemented** (grep finds neither). A **campaign-free path already exists**, though. `RefillContinuous` targets "enabled experiments with `spec.continuous.enabled = true`" with no campaign (`internal/engine/refill.go:289-306`). Setting `continuous: {enabled: true}` in a manifest makes the daemon keep one chunk queued for that item forever. | **Confirmed, with a correction:** campaigns become optional. The registry is the wrapper manifests in `labexp/labext/`, synced into the store. Discovery is a build item (B1). It reads `labexp/labext/queue.yaml` and never a target repo. |
| 2 | **Circular or randomized queue** | There is one shared queue (`queue_items`). Refill keeps **at most one** queued or leased item per experiment (`refill.go:89-102`). Each 2 s pass, the scheduler picks among queued items by effective priority, which is base priority plus item and repo **wait-age aging** (`DefaultAgingWeightPerMin = 1.0`, `engine.go:54`; `scheduler.go:116,217-258`). It then packs first-fit-decreasing into the CPU and memory budget. With equal priorities and a budget that holds only some items, the item that has waited longest wins. That is close to round-robin, but it is not a declared cycle. There is **no randomized order and no cycle counter**. Seedless and duration items loop back to back with no interval (`refill.go:175-196`). | **Mostly there.** B3 adds explicit cycles, a shuffle option and per-item pacing. |
| 3 | **Crash or error is a normal path** | A failure never blocks other items: refill has already advanced the cursor (`refill.go:211-223`), there is no retry, and the queue continues. Statuses are `failed`, `incomplete` (timeout), `infra_error` and `canceled`. The circuit breaker trips after 3 consecutive `failed` runs with the **same** fingerprint. It then **disables that one experiment** and pauses its campaign (`refill.go:28-57,316-381`). Other experiments keep running, so the breaker already acts as per-item quarantine. **Gaps:** timeouts and infra errors never trip it. Quarantine reuses `enabled=false`, so it never ends unless someone runs `exp enable`. Re-applying a manifest **re-enables it silently**: `enabled` defaults to true (`manifest.go:477-480`) and the upsert overwrites it (`store/repos_experiments.go:257`). The seed cursor is kept (`MAX`, line 260). There is no quarantine state, no reason and no automatic probation. | **Confirmed. The quarantine semantics need building** (B5). |
| 4 | **Assertions on where configurable** | The spec has **no assertions field**, and runs don't record one. In the repos:<ul><li>object-store and mini-gateway assertions are **always on**, with no off switch. Simulator invariants (`checkInvariants`, `internal/sim/sim.go:372`) and harness checks run unconditionally.</li><li>Only object-store's vendored `kb/` module has a switch: the `noassert` build tag.</li><li>labexp's own `domain.Assert` always panics.</li></ul>`GO-CODING-APPROACH.md:225-233` asks for assertions enabled in all unit, property, fuzz and DST runs. | **New** (B4): declare the mode, enforce "on", record it. |
| 5 | **Everything saved for later analysis** | Every run, pass or fail, writes a `runs` row, `run_resources`, `run.finished` and profile events, and `<artifacts>/<repo>/<exp>/<id>/` containing `manifest.json` (spec, rendered argv, commit, toolchain, seeds), `result.json`, `stdout.log`, `stderr.log` and `artifacts/`. Replay inputs are snapshotted in `runs.replay_inputs`. | **Confirmed.** Completeness gaps are listed in §5. |
| 6 | **Randomized config over time** | Template variables are only `{{.Seed}}`, `{{.SeedBase}}`, `{{.SeedCount}}`, `{{.Duration}}`, `{{.ArtifactDir}}` and `{{.WorkDir}}` (`internal/config/template.go:24-30`). There is **no knob declaration, sampling or recording**. | **New** (B6). |
| 7 | **Repo convention written down** | Only `manifests/template.yaml` and the README paragraph existed. Neither repo mentions `labexp`, `LABEXP` or `lab-tools` anywhere in its tree (grep, 2026-12-03): their harnesses already take everything through their own variables and flags. | **Landed, then split in two (§3):** the repo-facing half is [`labexp/labext/ARTIFACT-CONTRACT.md`](../labexp/labext/ARTIFACT-CONTRACT.md), and the labexp-facing half is [`labexp/INTERFACE.md`](../labexp/INTERFACE.md). B9 adds lint tooling. |

---

## 2. Readiness evidence (carried over from v1, still current)

These checks are from 2026-12-03, 19:50–20:30 UTC.

| Check | Result |
| --- | --- |
| lab-tools | `main` = `origin/main`. The plan v1 landed as `09e4a12`. |
| Daemon | `labexp-daemon` and `otel-collector-port-forward` are active and enabled. Running since 17:15 UTC with 0 restarts. `Linger=yes`. `/healthz` returns ok. Flags: `--systemd-cgroups --budget-cpu 2000m --budget-mem 2Gi --otlp-url … --http-addr 127.0.0.1:8090`. |
| Registry | 3 experiments, all enabled: `object-store/dst-e1-put-get` (dst, range, cursor 3), `object-store/erasure-roundtrip` (property, loop), `mini-gateway/loadgen-conservation` (script, none). All have `continuous: {}`, so none self-refills today. |
| History | 2 completed acceptance campaigns and 4 runs, all passed. The queue is empty, with the full 2000m and 2 GiB free. |
| Metrics | All 13 `labexp_*` series are in Prometheus. The daemon heartbeat is 7 s old. **No alert rules and no Alertmanager.** |
| Host | 12 CPU and 12.9 GiB RAM. Load 0.3, 9.7 GiB available, 72 GiB disk free. k3s limits are 2.2 CPU and 2.7 GiB. |
| labexp itself | `go test -tags=adversarial -race ./agent_work/scripts/adversarial/...` passes in 8.0 s. |
| Run E1 throughput | About 0.55 s per seed plus about 0.5 s per run (2 seeds in 1.57 s, 3 seeds in 2.12 s). A 50-seed chunk takes about 30 s. |
| Board | `~/AI/shared_state/labexp/BOARD.md` is stale. c05 and c08 show in-progress on expired leases, and c06, c09 and c10 show todo, although they shipped. This was noted in sstate event 56. |

**Corrections from the decoupling revision (checked 2026-12-03, about 21:15 UTC):**
- mini-gateway's working checkout `main` (`f97d830`) is 12 commits
  **behind** `origin/main` (`8d7e13a`, confirmed with `git ls-remote`). It
  is not ahead, as v1 and v2 said. Nothing needs pushing. The registered
  item runs in that working checkout, so today it tests older code than
  what is pushed.
- The live registry holds the 17:03 registration of the three items. It has
  no `interface:` block and no `go test -timeout` flag. The wrapper
  manifests in `labexp/labext/` are newer and have not been applied.

**Built and accepted once:** seeded local runs, the artifact bundle, replay,
daemon queueing, budget packing, lease-expiry requeue, OTel and dashboards,
and the k8s Job and scenario runners (canaries only).

**Built but never run live:** refill, adaptive chunk sizing, the breaker and
GC.

**Never proven:** unattended running over days.

### Failure-path probes (throwaway store `~/.local/share/labexp-probe-opus-20261203/`, toy repo; not the live DB)

| Probe | Status, exit | Fingerprint | Bundle |
| --- | --- | --- | --- |
| Seeds 8..12, seed 10 violates an invariant | `failed` 1 | `3fdfeb90…` | `replay_cmd` = the harness `REPLAY:` line |
| `replay --seed 10` on run 1 | `failed` | `3fdfeb90…` (**reproduced**) | attempt 2 |
| Seeds 15..19, same bug at seed 17 | `failed` | `d1007e71…` (**differs per seed**) | — |
| `replay` after an uncommitted edit | `failed` | same | **same commit recorded, no dirty warning** |
| nil-map write panic | `failed` 1 | `4441e897…` | full stack in `stdout.log` |
| `kill(self, SIGSEGV)` | `failed` 1 | `1463b607…` | full `SIGSEGV` register dump and stacks in `stdout.log` (20 KB) |
| `os.Exit(3)` mid-test | `failed` 1 | `1463b607…` | `FAIL probe` only |
| hang, `go test -timeout=5s` | `failed` 1 | `1463b607…` | `panic: test timed out` plus stacks |

The panic, SIGSEGV and hang were each captured. The bundle has the stack
in every case. But **SIGSEGV, `os.Exit` and the test timeout share one
fingerprint**: three different crash classes look like one bug. A
labexp-level timeout (no `-timeout` in argv) is `incomplete` with **no
fingerprint**. A SIGKILL that labexp didn't send is labelled `oom_killed`
(`local.go:716`).

---

## 3. Two contracts and the labext bridge

The first version of this section pointed every repo at one labexp
interface. That made repos depend on labexp: a repo was to carry a
`.labexp.yaml`, declare labexp capabilities and read `LABEXP_*` variables.
Nick reversed that dependency. There are now two contracts and a bridge.

| Piece | Where | Who follows it | What it covers |
| --- | --- | --- | --- |
| **Artifact contract** | [`labexp/labext/ARTIFACT-CONTRACT.md`](../labexp/labext/ARTIFACT-CONTRACT.md) | the repo, or a build system acting for it | The bundle and its descriptor, entrypoints, seed and configuration inputs, the assertions switch, outputs, exit codes, stopping. It names no runner. |
| **Wrapper interface** | [`labexp/INTERFACE.md`](../labexp/INTERFACE.md) | lab-tools only | The labexp manifest, how each part of the artifact contract binds to labexp, the capability registry, conformance levels L0–L2, validation. |
| **The bridge** | [`labexp/labext/`](../labexp/labext/README.md) | lab-tools only | One folder per artifact: `artifact.yaml` (the artifact in its own terms) and `labexp.yaml` (the queue registration). `queue.yaml` lists what is in the queue. |

### 3.1 The generic form

**The artifact names its own inputs, and the wrapper binds to those names.**
The contract fixes what each input means, not what it is called.

This was chosen over fixed neutral names and over a run-spec file because of
how the two repos already behave:
- Every input is already an environment variable or flag of the harness's
  own naming: `DST_SEED_BASE`, `DST_SEEDS`, `-seed`, `-rapid.seed`,
  `DST_ARTIFACTS`, `RUN_DIR`, `SWEEP_SEEDS`.
- labexp already renders its values into any argv or env name a manifest
  gives it.
- So neither repo changes, and no shared vocabulary has to be agreed.

What changes for the labexp-named things:

| Was (interface v1 as first landed) | Now |
| --- | --- |
| `.labexp.yaml` in each repo (reserved, B1) | Withdrawn. The registration is `labexp/labext/<artifact>/labexp.yaml`. |
| The repo declares labexp capabilities | The wrapper declares them, from the entrypoint's entry in `artifact.yaml`. |
| The harness writes `$LABEXP_SUMMARY_PATH` | The artifact takes a summary path through a variable it names. The wrapper sets it to `{{.ArtifactDir}}/summary.json`, where labexp reads it. This works with today's labexp. |
| The harness writes under `$LABEXP_ARTIFACT_DIR` | The artifact takes a diagnostics directory through a variable it names (`DST_ARTIFACTS`, `RUN_DIR`), bound to `{{.ArtifactDir}}`. Both repos already do this. |
| Scenario drivers watch `LABEXP_STOP_FILE` | The driver takes a stop-file path through a variable it names. The wrapper's driver command passes labexp's path to it. A `{{.StopFile}}` template variable removes that shim (B8). |
| `labexp/manifests/<repo>.yaml` | `labexp/labext/<artifact>/labexp.yaml`. The format is unchanged. |

labexp still sets its `LABEXP_*` variables in the process environment. No
artifact may depend on them.

### 3.2 Artifacts will be built from the repos

A build step in lab-tools, triggered by new commits on each repo's
`origin/main`, will build the runnable artifacts from object-store and
mini-gateway. The repos only need to be buildable in the contract's shape.
This pass does not build that pipeline. It needs three things, sized in §7:

| Need | Build item | In short |
| --- | --- | --- |
| A builder | **B11** | Watches `origin/main`, builds one bundle per new commit from the recipe in `labexp/labext/<artifact>/artifact.yaml`, and writes the descriptor. |
| Artifact storage, versioned by commit | **B12** | An immutable bundle per `(artifact, commit)`, a pointer to the newest good one, and retention. |
| The queue picks the artifact for a commit | **B13** | Each turn resolves the pointer once, runs inside that bundle and records its identity. Replay uses the recorded commit's bundle. |

Until those land, a wrapper's `repo.localPath` points at a source checkout.
That is the `source` form of an artifact, without the versioning.

### 3.3 Where the bridge lives

The bridge is the `labexp/labext/` folder in lab-tools, inside the tool
(Nick's ruling, 2026-12-03, "for now"; it was first created at the top
level as `labext/` and moved). It was created in this
revision with wrappers for the three registered items. Nick also raised a
lab ext folder inside each repo. `labexp/labext/` in lab-tools was chosen because
it is the only placement where a repo carries nothing of labexp's: a labexp
format change is one commit in one place, and "update the queue" means
editing one folder. [labexp/labext/README.md](../labexp/labext/README.md) has the full
comparison.

If a repo-side folder ever exists, it may only package the artifact in the
contract's shape (a build script and the descriptor). It still must not name
labexp.

### 3.4 Adding a harness

Adding a harness is a new entrypoint in `labexp/labext/<artifact>/artifact.yaml`,
a matching experiment in `labexp/labext/<artifact>/labexp.yaml`, and a line in
`labexp/labext/queue.yaml`. It touches neither labexp's core nor the repo.

Template folder: [`labexp/labext/template/`](../labexp/labext/template/). Seed wrappers:
`labexp/labext/{object-store,mini-gateway}/`.

The only per-item field this plan adds beyond the wrapper interface is the
queue-policy block `rotation: {enabled, weight, minIntervalSec, perCommit}`
(B3). It joins INTERFACE.md when B3 lands. `perCommit` means the artifact's
commit.

## 4. Queue policy (what Nick approves once)

- **Membership:** every registered item with `rotation.enabled: true` that is
  not quarantined.
- **Order: round-robin by cycle (default).**
  - A cycle is one turn for every member, or `weight` turns.
  - The daemon fills the queue from the cycle list in a fixed order
    (repo, item). It respects the budget, the hostguard and `exclusive`.
  - When every member has had its turn, the cycle number increments and
    the loop starts again, forever.
- **Shuffled order (optional):** each cycle's order is a permutation drawn
  from a recorded PRNG seed, `cycle_seed = H(policy_seed, cycle)`.
  "Randomized" is still reproducible: the cycle seed and order are stored
  as an event.
- **What a turn runs:**

  | Seed mode | One turn |
  | --- | --- |
  | `range` / `loop` | the next chunk from the item's seed cursor (adaptive size, as today) |
  | `duration` | one time box (`targetDurationSec`) |
  | `none` | one run, **only when the commit changed since its last pass**, or when `minIntervalSec` has elapsed (B3). A deterministic seedless test on unchanged code teaches nothing. |

- **Concurrency:**
  - Up to `MaxConcurrentRuns` (4) at once, inside the daemon budget
    (2000m CPU / 2 GiB).
  - The hostguard refuses new work at load > 8, available memory < 2.5 GiB,
    or free disk < 20 GB. Running work is never killed.
  - `exclusive` items, such as k3s soaks, wait for the queue to drain and
    run alone, in an allowed window (B8).
- **No AI, no campaigns.** Campaigns remain for one-off human or agent
  asks, such as "run seeds 5000–6000 now". They are never needed for the
  rotation.

---

## 5. A run: capture everything, fingerprint, move on

### 5.1 Every outcome follows the same path

1. The daemon pops the next turn.
2. Before running, it records the **run context**:
   - item, cycle, cycle position
   - seeds
   - sampled knob values with their sampler seed (B6)
   - assertions mode and whether they are on (B4)
   - the artifact's identity: name, commit and bundle digest (B13)
   - toolchain, labexp version (B7) and host load
3. It runs the item, bounded by `timeoutSec`, the cgroup memory cap and the
   go `-timeout`.
4. It classifies the outcome (§5.2), computes a fingerprint (B2), writes the
   bundle atomically, and updates the per-item cursor, profile and
   quarantine counters.
5. It **moves on to the next turn.** Nothing waits for analysis. A failing
   chunk is not retried, because its seeds are already recorded for
   replay.

### 5.2 Failure classes and what is captured

| Class | Today | After the build items |
| --- | --- | --- |
| Assertion or test failure | `failed`, parser fingerprint (varies per seed) | `failed/test`. The fingerprint is seed-normalized. `failed_seeds[]` holds every `REPLAY:`/`PIN:` line. |
| Panic in a test | `failed`, distinct fingerprint, stack in `stdout.log` | `failed/panic`. The fingerprint is the panic message plus the top in-repo frames. |
| Runtime crash (SIGSEGV, `fatal error:`, concurrent map write) | `failed`, **same fingerprint as `os.Exit` and timeout**, stack captured | `failed/crash`. The fingerprint is the signal or fatal message plus the top frames. |
| Test binary exits early (`os.Exit`, no terminal event) | `failed`, same collided fingerprint | `failed/exit`. The fingerprint is the exit code plus the last running test. |
| Go test timeout (`-timeout`) | `failed`, same collided fingerprint | `failed/timeout`. The fingerprint is the test name plus the top stuck frames. |
| labexp timeout (`timeoutSec`) | `incomplete`, **no fingerprint** | `incomplete/timeout`. The fingerprint is the last running test. SIGQUIT is sent before SIGKILL to get a stack dump. |
| OOM kill | `failed`, `oom_killed` (any foreign SIGKILL counts) | `failed/oom`, from the cgroup `memory.events` counter only, with the RSS curve attached. |
| Build failure, missing checkout, parser error | `failed` (build) or `infra_error` | `infra/<reason>`, kept separate from product failures. |
| The artifact isn't what it claims (bundle digest mismatch, or a `source` bundle with local edits) | not detected | `infra/artifact_mismatch`. The run is refused (B7). |

### 5.3 The failure bundle (self-contained once the build items land)

- Today, `<artifacts>/<repo>/<item>/<run-id>/` holds: `manifest.json`,
  `result.json`, `stdout.log`, `stderr.log` and `artifacts/` (DST event
  logs on failure, exported fuzz crashers).
- **Added:** a `context.json` with the full run context from §5.1, and a
  `REPRO.md` (B2/B13) containing:
  - the exact `labexp replay <run>` command (it replays at the recorded
    artifact commit by default, which `--at-commit` spells out; B13 landed
    this, `--current` is the opt-out), the artifact's identity and the raw
    harness `REPLAY:` lines,
  - the failing seeds, knob values and assertions mode,
  - the first 40 failure lines.
- With these, **a failure can be reproduced deterministically from the
  bundle alone**:
  - for seeded harnesses (proved above with seed 10 → same fingerprint),
  - because B13 pins the artifact's commit (replay of an artifact-bound run
    is exact: recorded commit, rebuilt if collected, refused on a digest
    mismatch) and, once B6 lands, records the knobs.
- Seedless or time-random tests can't meet that bar. They are flagged
  `reproducible: false` until their harness takes a seed. For example,
  mini-gateway's `…UnderRandomEvents` needs this audit.

### 5.4 Quarantine (reconciling the circuit breaker with "never stall")

- **Trigger:**
  - the last K=3 terminal runs of **one item** share a fingerprint, or
  - the last K=3 are all `infra/*` or `incomplete`.
- **Effect:**
  - The item enters `quarantined` with reason, fingerprint and since-run.
    This is a new state, separate from `enabled`, so re-applying a manifest
    can't silently clear it.
  - It leaves the cycle. **Every other item keeps cycling.** The queue
    never stops as a whole.
- **Probation (automatic, no human):**
  - Retry one turn when a new artifact commit arrives (someone may have
    fixed it), or after a cool-off. The default is 6 h, doubling up to 48 h.
  - A pass returns the item to the rotation. The same fingerprint
    re-quarantines it.
  - **Known limit (Stage 1 gauntlet, 2026-12-04):** for a seeded item the
    probation turn is the next chunk of new seeds. A chunk that happens to
    contain no failing seed passes probation and releases the item, even
    though the failing seeds may still fail. The item then re-trips as a
    fresh streak at count 1. Stage 2 follow-up: a seeded item's probation
    turn should replay the quarantining run's `failed_seeds` at the new
    commit.
- **Records:** every transition is an event and a metric,
  `labexp_item_quarantined{repo,experiment}`.

---

## 6. Saved records and analysis later (consumers, not part of the loop)

### 6.1 Prerequisites that keep records trustworthy

- **Immutable artifacts per commit (B11, B12, B13).** labexp runs in place
  today (`workspace.go:21-33`), in the same `~/Software/<repo>` checkouts
  Nick and the agents use.
  - The builder (B11) keeps its own clone of each source repo and builds one
    bundle per new `origin/main` commit. It never touches a working
    checkout.
  - The store (B12) keeps each bundle read-only under its commit.
  - Each turn runs inside one bundle and records its commit and digest
    (B13). Every record then names a pushed commit.
  - This replaces the `<repo>-labexp` worktree and sync timer the previous
    revision planned under B7. The first builder can produce `source`-form
    bundles as detached git worktrees, so labexp's existing commit probe
    (`git rev-parse HEAD`) keeps working until B13 lands.
  - mini-gateway shows why this matters: its working checkout is 12 commits
    behind `origin/main`, so the registered item tests stale code today.
- **GC (B8).** Retention is built but manual: passed runs 14 d, failed runs
  90 d, a 10 GiB cap, the newest run per fingerprint always kept, and rows,
  `result.json` and `manifest.json` never deleted. Add a daily
  `labexp gc --max-gb 10` timer, optionally with `--backup-failures` to R2.

### 6.2 How to analyze (read-only, any time, by anyone)

- **CLI:** `labexp runs show|logs`, `labexp replay [--seed N] [--at-commit]`.
- **SQL:** `labexp query` with saved queries. Stage 1 saves the probe-tested
  `failures-by-fingerprint.sql` (group by item and fingerprint: count,
  first and last run, commits). New queries cover:
  - "new fingerprints since T",
  - "failures by knob value",
  - "assertions-on coverage per item".
- **Dashboards:** Grafana *Lab / Experiments Overview* and *Detail & Soak*.
  Panels added for cycles per day, quarantined items and new fingerprints.

### 6.3 Optional downstream consumers

These are separate from the machine, and the machine never waits on them.

- **Digest (machine, no AI):** a daily timer writes
  `~/AI/labexp-ops/DIGEST.md`:
  - cycles completed, seeds swept, runs by outcome,
  - **new** fingerprints, with links to `REPRO.md`,
  - quarantine changes, disk use.

  Plus `STATUS.md` every 5 minutes. Both come from `labexp report
  status|digest` (B8), which reads the store read-only, so they work with
  the daemon down. Details: `labexp/README.md`, "Operations".
- **Liveness (the one thing that must reach someone):** the standing rule is
  that monitoring must act or name who acts. That applies to **the machine
  being down**, not to individual failures.
  - **Contract.** Twin raises machine-down when **either** holds:
    1. `~/AI/labexp-ops/STATUS.md` has an mtime older than 15 minutes, or
       its first line starts with `DOWN` (the report found no daemon
       activity for 10 minutes, or the store is unreadable);
    2. Prometheus `time() - timestamp(labexp_daemon_heartbeat) > 300`.
  - Twin then tells Nick, with the output of
    `systemctl --user status labexp-daemon labexp-report.timer`.
  - `DEGRADED` (an item quarantined, free disk under 30 GB, a stale
    artifact build) is not machine-down. It shows in `STATUS.md` and the
    digest only.
  - Nick restarts the daemon, or delegates the restart.
- **AI triage (optional, async):** an agent reads new-fingerprint records
  when asked or on a schedule Nick sets. It replays from the bundle,
  minimizes the failure and prepares a local branch that adds the `PIN:`
  line to `testdata/seeds.txt` (or commits a fuzz corpus file).
  - Pinned seeds run in **every** chunk afterwards, so a landed pin is a
    permanent regression test in both the repo suite and the rotation.
  - Nothing is ever landed in a target repo without Nick.
- **Dedup ledger:** `known-failures` comes from the store with SQL: identity
  is item plus normalized fingerprint. Consumers mark state (`fixed-in
  <sha>`, `wontfix`) in a small `fingerprint_notes` table through a CLI
  (B2). A fixed fingerprint that reappears on a later commit shows up as
  **regression** in the digest.

---

## 7. Build list

**Sizes:** S is under half a day, M is 1–2 days, L is more than 2 days.

**Default owner:** Opus/Sonnet, with Fable reviewing. Nick may reassign any
item to Astra/Sol, which built labexp.

| ID | Item | v1 ID | Size | Stage |
| --- | --- | --- | --- | --- |
| **B1** | **Registry sync from labext.** `labexp registry sync <dir>` reads `labexp/labext/queue.yaml` and applies the wrapper manifests it lists. Changed items are upserted and unlisted items disabled, never deleted. It never reads a target repo. It runs from a timer. Adds `labexp lint` and the labext checks (INTERFACE.md §8 V10, V11). | new | M | 1 |
| **B2** | **Fingerprint and seed capture.** Normalize seeds, `PIN:`/`REPLAY:` lines and `-seed=`/`-rapid.seed=`. Classify `panic`/`crash`/`exit`/`timeout` with top frames. Parse **every** failing seed into `failed_seeds`. Write `REPRO.md`. Add a `fingerprint_notes` table and CLI. | G1, G3 | M | 1 |
| **B3** | **Explicit cycle scheduler.** A `rotation:` spec with cycle list, weight, round-robin or recorded-seed shuffle, `perCommit`/`minIntervalSec` for seedless items, a cycle counter and events. Reuses refill and the FFD packer. Campaigns become optional. | G9 | M | 1 |
| **B4** | **Assertions enforcement.** The `interface.assertions` declaration (`always\|env\|tag\|flag\|none`) is already parsed, validated and recorded (INTERFACE.md §5). **Status: built** (branch `sonnet/s1-b4-assertions`, in review). Every run (daemon, `labexp run`, `replay`) applies "on" (`domain.ApplyAssertions`), records `runs.assertions_on` and `assertions_mode` (also in `manifest.json`, `result.json`, `context.json` and `REPRO.md`), and `domain.AssertionLintWarnings` is ready for `labexp lint` (B1). Validation refuses `tag` mode on a non-go argv and an argv carrying an `off` flag or tag. V6 proved on a toy repo. | new | S | 1 |
| **B5** | **Quarantine.** A new state, separate from `enabled`. Infra and timeout streaks also trip it. Automatic probation on a new commit or after a cool-off. Re-apply can't clear it. Metric and events. Fixes the two-step resume. | G6, G7 | M | 1 |
| **B6** | **Config-knob sampling.** The `interface.knobs` declaration (values or ranges) is already validated and recorded (INTERFACE.md §6). What remains: `{{.Knob.x}}` templates, and per-run sampling from `H(item, cycle, seedBase)`. The sampled values go into `runs.config_json`, `manifest.json` and `replay_inputs`, and replay reuses them exactly. `--knob x=v` overrides for manual runs. | new | M | 2 |
| **B7** | **Run identity.** Refuse a bundle whose digest doesn't match its descriptor, or a `source` bundle with local edits (`infra/artifact_mismatch`). Add `labexp version`, recorded per run. The worktrees, sync timer and `replay --at-commit` this item used to hold moved to B11–B13. **Status (2026-12-04): built** with B13: digest check per run, `labexp version`, `runs.labexp_version`, and for `repo.localPath` items `git_dirty` plus a porcelain digest (the daemon refuses a dirty checkout as `infra/dirty_checkout`). | G2, G10 | S | 1 |
| **B8** | **Operations.** A daily GC timer. The digest and status writer (`labexp report`). The cgroup-only OOM signal. SIGQUIT before kill on `timeoutSec`. Exclusive-window policy for k3s items. A `{{.StopFile}}` template variable and a stop file for local items, so wrappers bind an artifact's stop input without a shim. | G4, G5, G10 | M | 1 (GC, status) / 3 (windows, stop file) |
| **B9** | **Interface tooling.** Both contracts, the `labexp/labext/template/` folder and the seed wrappers have landed. What remains: `labexp lint` with a conformance-level report (INTERFACE.md §8 V1–V9), and a copyable seed helper example for repos that have no seeded harness yet: an example using `github.com/nickstrad/dst/simtest`, with consumer-specific input and replay wiring as needed (see [Deterministic simulation: reuse dst](../GO-CODING-APPROACH.md#deterministic-simulation-reuse-dst)). The example names no runner. | new | S | 2 |
| **B10** | **Close the stale labexp board** (c05/c06/c08/c09/c10) via `sstate`. | G12 | S | 0 (owner: Astra/Sol) |
| **B11** | **Artifact builder.** A lab-tools tool (`labext build <artifact>`) and a timer. For each artifact in `labexp/labext/`, it polls the source's `origin/main`, fetches into a builder-owned clone, and on a new commit runs the recipe in `artifact.yaml`. Stage 1 builds `source`-form bundles (the tree at the commit, checked with `go build ./...` and `go vet ./...`). It writes `artifact.json` with commit, toolchain and tree digest, and checks pinned-seed files (V3, V12). A commit that fails to build is recorded and never queued. `binary` and `image` forms come in Stage 3 with the scenario items. **Status (2026-12-04): source form built** (`labexp/cmd/labext`, `labexp/internal/labext`; not yet installed or timed). | new (was part of B7) | M | 1 (source) / 3 (binary, image) |
| **B12** | **Artifact store.** `~/.local/share/labext/artifacts/<artifact>/<commit>/`, read-only once written, plus an atomically updated pointer to the newest good commit. Retention: the newest N commits, and any commit named by the newest run of a failure fingerprint. Rebuildable from the commit, so losing a bundle loses no evidence. **Status (2026-12-04): built** with `labext gc`, `list`, `show`, `rebuild`; retention is the newest N, the current commit and named commits (the failure-fingerprint rule joins when B2/B13 land). | new | S | 1 |
| **B13** | **The queue picks the artifact for a commit.** At each turn labexp resolves the wrapper's artifact pointer once, runs inside that bundle and records name, commit and digest in the run. `rotation.perCommit` and quarantine probation key on the artifact's commit. `replay --at-commit` runs against the stored bundle for the recorded commit, rebuilding it if it was collected. The manifest gains an artifact reference in place of a fixed `repo.localPath`. **Status (2026-12-04): built** (`repo.artifact`/`repo.artifactStore`, V9; `internal/engine/artifact.go`; replay at the recorded commit, `--current` opts out). | new (was part of B7) | M | 1 |

Validation items V1–V12 are listed in INTERFACE.md §8. V10–V12 are new with
the decoupling: wrapper against artifact definition, queue file against
wrappers, and built descriptor against the contract.

`-target-seeds` measuring against the global cursor (v1 G8) no longer
matters, because the rotation has no targets. It remains a campaign-only
quirk to document.

---

## 8. Rollout: what to build, in what order, so the machine runs itself

Each stage ends with the machine running **without AI in the loop**. Nick
approves the policy once, at the start.

### Stage 1: build the core machine (≈5–6 agent-days: B1, B2, B3, B4, B5, B7, B11 source form, B12, B13, GC and status from B8)

The estimate grew by about a day. B11–B13 replace the worktree half of the
old B7 and add the store and the descriptor.

Then:
- Switch on the **existing three items** through `rotation` blocks in their
  `labexp/labext/` wrappers, running in bundles built from each repo's
  `origin/main`:
  - `dst-e1-put-get`
  - `erasure-roundtrip`
  - `loadgen-conservation`, `perCommit` only
- Keep the budget at 2000m / 2 GiB.

**Done when:**
1. A planted toy repo, registered in a throwaway store, cycles round-robin
   through a pass item, a panic, a SIGSEGV, an `os.Exit`, a timeout, an
   OOM and a seeded failure at two seeds. That produces:
   - one fingerprint per class,
   - one fingerprint across both seeds,
   - a complete bundle and `REPRO.md` for each,
   - quarantine of the repeating item, with the others still cycling,
   - probation after a commit.

   The toy repo is wrapped through a throwaway `labexp/labext/` folder and built by
   B11, with no labexp file inside it.
2. A fresh agent reproduces two of those failures from the bundle alone.
3. The live daemon then runs the three items for **72 h**. Over that time:
   - no human or AI actions,
   - cycles advance continuously,
   - the heartbeat and `STATUS.md` stay fresh,
   - the disk grows by less than 1 GiB,
   - every failure that occurs has a bundle.

### Stage 2: widen what runs (≈2–3 days: B6, B9)

- **Knobs.** Declare knobs in the wrappers where the harnesses already
  accept them. For
  example: object-store E2E tiers (`E2E_TIER_R` stays off, since it needs
  real processes), mini-gateway `DST_SEEDS`-driven scenarios, and
  `SWEEP_*`/`CHAOS_SEEDS` in `scripts/`. Agree the bounds with Nick (D3).
- **New items** (each is a new entrypoint and wrapper entry in `labexp/labext/`,
  following §3.4, with no repo change):
  - object-store native fuzz targets (`FuzzNodeOps`, `FuzzSimSchedule`, …):
    `duration`, 10 min, `exportPaths`
  - the mini-gateway DST scenario sweep (`TestScenario*`)
  - mini-gateway `race-long.sh` and `soak.sh` (`perCommit`, nightly cadence
    via `minIntervalSec: 86400`)
  - labexp's own adversarial suite
- Finish the interface tooling (B9).

**Done when:** the new items cycle for 72 h unattended, knob values vary
across runs and are recorded, and replay reproduces a knob-specific run
exactly.

### Stage 3: heavier items (as prerequisites clear)

- Benchmarks as separate assertions-off items (`kind: bench`,
  `assertions.mode: none`), with thresholds recorded as metrics.
- The k3s Release-It soak as an `exclusive` item in a night window. This
  needs SUT images, which are `image`-form artifacts (B11). They are blocked
  on Nick's Docker, sudo and registry steps (chunks c05 and c06).
- Mutation testing of labexp's engine and parser.

### Stop conditions (all stages, automatic)

- The hostguard stops new dispatch on its own.
- Quarantine stops a single bad item.
- The **only human stop** is `systemctl --user stop labexp-daemon`, or
  disabling one item in its `labexp/labext/` wrapper. Twin raises it when liveness fails
  (§6.3).

---

## 9. Decisions for Nick

**All eight decisions below were APPROVED at their recommended defaults
by Nick on 2026-12-04 at 15:01 CT.** He gave the approval in chat by
tapping the approval option and typing "Approve the decoupled queue model
and Stage 1 with the recommended defaults". Twin relayed it in
`~/briefs/labexp-stage1-build-brief-2026-12-04.md`. The approved defaults
are:
1. the model and Stage 1;
2. round-robin, weight 1, shuffle off;
3. knobs off in Stage 1;
4. assertions on wherever an item can switch them, with assertions-off runs
   only as separate bench items;
5. the budget stays 2000m / 2 GiB through Stage 2;
6. only artifacts built from pushed `origin/main`, one immutable bundle per
   commit;
7. no per-failure notifications: the store plus a daily `DIGEST.md`, Twin
   raises machine-down only, and AI triage runs only on Nick's request or
   schedule;
8. the bridge lives at `labexp/labext/`, and lab-tools builds the artifacts
   for now.

v1's D1–D6 were never approved. The decoupling revision changed what
decisions 1, 3 and 6 ask, and added decision 8. The text below is kept as
approved.

1. **Approve the model and Stage 1.** Default: **yes.**
   - Repos produce artifacts and know nothing about labexp. The registry is
     the wrappers in `labexp/labext/`, and the rotation is self-driving.
   - Campaigns are optional.
   - The Stage 1 build list is B1–B5, B7, B11 (source form), B12, B13, and
     GC and status from B8: about 5–6 agent-days, up from 4–5.
2. **Queue order.** Default: **round-robin with weight 1 for every item.**
   Shuffle per cycle is available, but off.
3. **Knob randomization bounds.** Default: knobs **off in Stage 1**. In
   Stage 2, knobs are limited to values each harness already supports and
   that its tests consider valid, with no fault rates above what the
   harness's own scenarios use. The bounds are stated in the wrapper change
   in `labexp/labext/`, which is a lab-tools commit, not a PR in the repo.
4. **Assertions default.** Default: **on for every item that can switch.**
   Assertions-off runs exist only as separate `bench` items.
5. **Budget.** Default: **keep 2000m CPU / 2 GiB** through Stage 2. Raising
   it is always your call.
6. **What labexp tests.** Default: **artifacts built from pushed
   `origin/main` only**, one immutable bundle per commit (B11–B13), never a
   working checkout. Nothing is waiting on a push: mini-gateway's
   `origin/main` is already 12 commits ahead of its working checkout.
7. **Who hears what.** Default:
   - **Nothing per failure.** Failures accumulate in the store and the
     daily `DIGEST.md` for analysis later.
   - Twin raises only **machine-down** events (stale heartbeat or status).
   - Optional AI triage runs only when you ask, or on a schedule you set.
8. **Where the bridge lives, and who builds artifacts** (new). Default:
   - The bridge is `labexp/labext/` in lab-tools. Repos carry no labexp file, now
     or later.
   - For now lab-tools also builds the artifacts (B11), from the recipe in
     each `labexp/labext/<artifact>/artifact.yaml`.
   - A repo may later ship its own contract-shaped bundle. That would be a
     repo-side packaging folder that still doesn't name labexp, and it is
     your call per repo.
