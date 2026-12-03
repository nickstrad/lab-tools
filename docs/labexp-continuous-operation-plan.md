# labexp continuous operation plan, v2: a self-driving queue

**Status: proposed, awaiting Nick's approval** (2026-12-03). Nothing in
v1 or v2 is approved yet.

This is a plan only. It created no campaigns. It changed no manifests, no
units, no daemon flags, and nothing in the object-store or mini-gateway
repos.

- **Briefs:**
  - `~/briefs/labexp-continuous-hands-off-brief-2026-12-03.md` (v1)
  - `~/briefs/labexp-queue-model-revision-brief-2026-12-03.md` (v2,
    which changes the design center)
- **Author:** Opus orchestrator.
- **Review:** Opus self-review against both briefs and against the code and
  live evidence cited here. This is a docs-only plan, which the brief
  permits. Fable reviews any code built from it.
- **Superseded:** v1 (`09e4a12`) was built around campaigns that an AI seat
  creates and triages. v2 replaces that design center. v1's audit
  evidence, capture gaps, checkout hygiene, budget and GC sections carry
  over in revised form below.

## The machine in one paragraph

You list a repo's runnable tests and harnesses in a manifest that follows
the [repo convention](#3-the-repo-convention-v1). labexp discovers every
manifest and keeps a **registry** of enabled items. The daemon cycles that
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
| 1 | **Registry, not campaigns** | The registry is the `repos` and `experiments` tables in `~/.local/share/labexp/labexp.db`. You fill them by running `labexp exp apply <manifest>` per file, by hand. Nothing scans for manifests on disk. The `~/.config/labexp/repos/` and in-repo `.labexp.yaml` locations described in `docs/labexp-plan.md` §5 are **not implemented** (grep finds neither). A **campaign-free path already exists**, though. `RefillContinuous` targets "enabled experiments with `spec.continuous.enabled = true`" with no campaign (`internal/engine/refill.go:289-306`). Setting `continuous: {enabled: true}` in a manifest makes the daemon keep one chunk queued for that item forever. | **Confirmed, with a correction:** campaigns become optional. The registry is the manifests, synced into the store. Discovery is a build item (B1). |
| 2 | **Circular or randomized queue** | There is one shared queue (`queue_items`). Refill keeps **at most one** queued or leased item per experiment (`refill.go:89-102`). Each 2 s pass, the scheduler picks among queued items by effective priority, which is base priority plus item and repo **wait-age aging** (`DefaultAgingWeightPerMin = 1.0`, `engine.go:54`; `scheduler.go:116,217-258`). It then packs first-fit-decreasing into the CPU and memory budget. With equal priorities and a budget that holds only some items, the item that has waited longest wins. That is close to round-robin, but it is not a declared cycle. There is **no randomized order and no cycle counter**. Seedless and duration items loop back to back with no interval (`refill.go:175-196`). | **Mostly there.** B3 adds explicit cycles, a shuffle option and per-item pacing. |
| 3 | **Crash or error is a normal path** | A failure never blocks other items: refill has already advanced the cursor (`refill.go:211-223`), there is no retry, and the queue continues. Statuses are `failed`, `incomplete` (timeout), `infra_error` and `canceled`. The circuit breaker trips after 3 consecutive `failed` runs with the **same** fingerprint. It then **disables that one experiment** and pauses its campaign (`refill.go:28-57,316-381`). Other experiments keep running, so the breaker already acts as per-item quarantine. **Gaps:** timeouts and infra errors never trip it. Quarantine reuses `enabled=false`, so it never ends unless someone runs `exp enable`. Re-applying a manifest **re-enables it silently**: `enabled` defaults to true (`manifest.go:477-480`) and the upsert overwrites it (`store/repos_experiments.go:257`). The seed cursor is kept (`MAX`, line 260). There is no quarantine state, no reason and no automatic probation. | **Confirmed. The quarantine semantics need building** (B5). |
| 4 | **Assertions on where configurable** | The spec has **no assertions field**, and runs don't record one. In the repos:<ul><li>object-store and mini-gateway assertions are **always on**, with no off switch. Simulator invariants (`checkInvariants`, `internal/sim/sim.go:372`) and harness checks run unconditionally.</li><li>Only object-store's vendored `kb/` module has a switch: the `noassert` build tag.</li><li>labexp's own `domain.Assert` always panics.</li></ul>`GO-CODING-APPROACH.md:225-233` asks for assertions enabled in all unit, property, fuzz and DST runs. | **New** (B4): declare the mode, enforce "on", record it. |
| 5 | **Everything saved for later analysis** | Every run, pass or fail, writes a `runs` row, `run_resources`, `run.finished` and profile events, and `<artifacts>/<repo>/<exp>/<id>/` containing `manifest.json` (spec, rendered argv, commit, toolchain, seeds), `result.json`, `stdout.log`, `stderr.log` and `artifacts/`. Replay inputs are snapshotted in `runs.replay_inputs`. | **Confirmed.** Completeness gaps are listed in §5. |
| 6 | **Randomized config over time** | Template variables are only `{{.Seed}}`, `{{.SeedBase}}`, `{{.SeedCount}}`, `{{.Duration}}`, `{{.ArtifactDir}}` and `{{.WorkDir}}` (`internal/config/template.go:24-30`). There is **no knob declaration, sampling or recording**. | **New** (B6). |
| 7 | **Repo convention written down** | Only `manifests/template.yaml` and the README paragraph exist. | **New:** §3 is the convention. B9 makes it stampable. |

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

## 3. The repo convention (v1)

**Point any repo here.** If a repo follows these rules, its tests join the
rotation and every run is saved in a form that can be analyzed later.

### 3.1 Where the manifest lives

- **Preferred:** `.labexp.yaml` at the repo root, versioned with the code it
  tests (B1 implements discovery). Until B1 lands, use
  `lab-tools/labexp/manifests/<repo>.yaml`.
- **Shape:** `apiVersion: labexp/v1`, then `repo: {slug, localPath,
  defaultRef}`, then `experiments:`. The registry key is
  `<repo-slug>/<experiment-slug>`. Never rename a slug, because history
  hangs off it.
- **`localPath`:** labexp's dedicated checkout (§6.1), not your working
  checkout.

### 3.2 One registered item

```yaml
  - slug: dst-e1-put-get              # stable id
    kind: dst                         # dst|property|fuzz|race|soak|bench|script|release-it (a label for reports)
    backend: local                    # local | k8s | k8s-scenario
    seedMode: range                   # range | loop | duration | none   (see 3.3)
    defaultChunkSize: 1
    minChunkSize: 1
    maxChunkSize: 50
    targetDurationSec: 240        # adaptive chunk sizing aims at this
    command:
      argv: [go, test, ./test/e2e, "-run=^TestE1MultiRegionPutGetS$", -count=1, -p=1, -parallel=1, -timeout=10m, -json]
      env: {E2E_FULL_SEEDS: "1", DST_SEED_BASE: "{{.SeedBase}}", DST_SEEDS: "{{.SeedCount}}",
            DST_ARTIFACTS: "{{.ArtifactDir}}/eventlogs", GOMAXPROCS: "1"}
      parser: go-test-json            # or custom-json, go-fuzz, csv-assert, exit-code
    resources: {estCpuMillis: 1000, estMemoryMb: 512, maxMemoryMb: 1536, timeoutSec: 900}
    rotation:                         # NEW (B3/B5): the item's queue policy
      enabled: true                   # replaces continuous.enabled; joins the cycle
      weight: 1                       # turns per cycle (default 1)
      minIntervalSec: 0               # pacing; seedless deterministic items use "perCommit: true" instead
    assertions:                       # NEW (B4)
      mode: always                    # always | env | tag | flag | none
      # env:  {on: {MY_ASSERT: "1"}, off: {MY_ASSERT: "0"}}
      # tag:  {on: "", off: "noassert"}          -> labexp adds -tags
      # flag: {on: ["-assert"], off: []}
    knobs:                            # NEW (B6): sampled per run, recorded, replayed exactly
      - {name: regions, values: [3, 5]}
      - {name: faultRate, range: [0.0, 0.2], step: 0.05}
      # used in argv/env as {{.Knob.regions}}
```

### 3.3 The harness side of the contract

1. **Seed discipline.**
   - Every source of randomness comes from the seed labexp passes, through
     `{{.Seed}}` or the `{{.SeedBase}}`/`{{.SeedCount}}` pair.
   - No ambient `time.Now()` or `rand` seeding in test logic.
   - Pinned regression seeds live in `<pkg>/testdata/seeds.txt` and **always
     run** before the swept range. Both repos' `internal/sim/simtest` already
     does this.
2. **Failure lines.** On failure, print one line per failing seed:
   - `REPLAY: <exact command for that one seed>`
   - `PIN: echo '<seed> <Test>' >> <pkg>/testdata/seeds.txt`

   `simtest.Report` already does this. labexp parses both (B2).
3. **Result output.** Use `go test -json` (`parser: go-test-json`). A
   non-Go harness writes `$LABEXP_SUMMARY_PATH` as
   `{passed, failed, skipped, metrics, replay_cmd}` (`custom-json`).
4. **Crash visibility.** Put a `-timeout` in argv that is shorter than
   `timeoutSec`, so Go dumps stacks before labexp kills the process. Never
   swallow panics.
5. **Assertions.** Assertions are on by default, and any off switch is
   declared in `assertions:`. If a repo has an assertions-off performance
   mode, it is a **separate registered item** with `mode: none` and
   `kind: bench`, never a hand-flipped toggle.
6. **Knobs.** Expose tunable parameters as flags or env vars. Declare their
   legal values or ranges in `knobs:`, and keep every declared combination
   valid. A knob value must never change the meaning of the seed.
7. **Artifacts.**
   - Write diagnostic files under `{{.ArtifactDir}}`, such as event logs,
     shrunk cases and ledgers.
   - Fuzz items use `writableWorkspace: true` and
     `exportPaths: [<pkg>/testdata/fuzz]`, so crashers land in the bundle
     and not in the checkout.
   - Keep artifacts small on a pass. Write the big ones only on failure, as
     `DST_ARTIFACTS` does.
8. **Hermetic.** Items must not:
   - need a shell, network, Docker or sudo unless declared (`backend: k8s*`
     for cluster work),
   - write outside the workspace and artifact dir,
   - depend on another item having run.

B9 makes this convention stampable from lab-tools, in the same way as the
`shared_state/` and `agent_work/` templates: `labexp/convention/README.md`,
a `.labexp.yaml` template, a minimal Go `simtest`-style seed helper, and a
`labexp lint <manifest>` check.

---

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
   - commit plus a **dirty flag** and porcelain digest (B7)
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
| Dirty or moved checkout | not detected | `infra/dirty_checkout`. The run is refused (B7). |

### 5.3 The failure bundle (self-contained once the build items land)

- Today, `<artifacts>/<repo>/<item>/<run-id>/` holds: `manifest.json`,
  `result.json`, `stdout.log`, `stderr.log` and `artifacts/` (DST event
  logs on failure, exported fuzz crashers).
- **Added:** a `context.json` with the full run context from §5.1, and a
  `REPRO.md` (B2/B7) containing:
  - the exact `labexp replay --at-commit <run>` command and the raw harness
    `REPLAY:` lines,
  - the failing seeds, knob values and assertions mode,
  - the first 40 failure lines.
- With these, **a failure can be reproduced deterministically from the
  bundle alone**:
  - for seeded harnesses (proved above with seed 10 → same fingerprint),
  - once B7 pins the commit and B6 records the knobs.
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
  - Retry one turn when the item's commit changes (someone may have fixed
    it), or after a cool-off. The default is 6 h, doubling up to 48 h.
  - A pass returns the item to the rotation. The same fingerprint
    re-quarantines it.
- **Records:** every transition is an event and a metric,
  `labexp_item_quarantined{repo,experiment}`.

---

## 6. Saved records and analysis later (consumers, not part of the loop)

### 6.1 Prerequisites that keep records trustworthy

- **Dedicated checkouts (B7).** labexp runs in place today
  (`workspace.go:21-33`), in the same `~/Software/<repo>` checkouts Nick
  and the agents use.
  - Give each repo a labexp-owned, detached worktree at `origin/main`:
    `git -C ~/Software/<repo> worktree add --detach ~/Software/<repo>-labexp origin/main`.
  - A sync timer moves it to the new `origin/main` between turns.
  - Every record then names a pushed commit.
  - mini-gateway's local `main` is **12 commits ahead of `origin/main`**
    and unpushed. Until it is pushed, its items test the older pushed code.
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

  Plus `STATUS.md` on every pass.
- **Liveness (the one thing that must reach someone):** the standing rule is
  that monitoring must act or name who acts. That applies to **the machine
  being down**, not to individual failures.
  - Twin checks `STATUS.md` age and `labexp_daemon_heartbeat` freshness.
  - If either is stale, Twin tells Nick with
    `systemctl --user status labexp-daemon` output.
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
| **B1** | **Registry discovery.** `labexp registry sync` reads `labexp/manifests/*.yaml` and each registered repo's `.labexp.yaml` (at the labexp checkout's head). Changed items are upserted and removed items disabled, never deleted. It runs from the sync timer. Adds `labexp lint`. | new | M | 1 |
| **B2** | **Fingerprint and seed capture.** Normalize seeds, `PIN:`/`REPLAY:` lines and `-seed=`/`-rapid.seed=`. Classify `panic`/`crash`/`exit`/`timeout` with top frames. Parse **every** failing seed into `failed_seeds`. Write `REPRO.md`. Add a `fingerprint_notes` table and CLI. | G1, G3 | M | 1 |
| **B3** | **Explicit cycle scheduler.** A `rotation:` spec with cycle list, weight, round-robin or recorded-seed shuffle, `perCommit`/`minIntervalSec` for seedless items, a cycle counter and events. Reuses refill and the FFD packer. Campaigns become optional. | G9 | M | 1 |
| **B4** | **Assertions.** An `assertions:` spec (`always\|env\|tag\|flag\|none`). The daemon applies "on". `runs.assertions_on` is recorded. `lint` warns when an item has no declaration. | new | S | 1 |
| **B5** | **Quarantine.** A new state, separate from `enabled`. Infra and timeout streaks also trip it. Automatic probation on a new commit or after a cool-off. Re-apply can't clear it. Metric and events. Fixes the two-step resume. | G6, G7 | M | 1 |
| **B6** | **Config knobs.** A `knobs:` spec (values, ranges and steps), `{{.Knob.x}}` templates, and per-run sampling from `H(item, cycle, seedBase)`. The sampled values go into `runs.config_json`, `manifest.json` and `replay_inputs`, and replay reuses them exactly. `--knob x=v` overrides for manual runs. | new | M | 2 |
| **B7** | **Checkout integrity.** Dedicated `<repo>-labexp` worktrees plus a sync timer. Record `git_dirty` and a porcelain digest; refuse dirty trees (`infra/dirty_checkout`). Add `replay --at-commit` (a temporary detached worktree). Add `labexp version`, recorded per run. | G2, G10 | M | 1 |
| **B8** | **Operations.** A daily GC timer. The digest and status writer (`labexp report`). The cgroup-only OOM signal. SIGQUIT before kill on `timeoutSec`. Exclusive-window policy for k3s items. | G4, G5, G10 | M | 1 (GC, status) / 3 (windows) |
| **B9** | **Stampable convention.** `labexp/convention/` (README = §3, `.labexp.yaml` template, a seed-helper example), indexed from the lab-tools README. | new | S | 2 |
| **B10** | **Close the stale labexp board** (c05/c06/c08/c09/c10) via `sstate`. | G12 | S | 0 (owner: Astra/Sol) |

`-target-seeds` measuring against the global cursor (v1 G8) no longer
matters, because the rotation has no targets. It remains a campaign-only
quirk to document.

---

## 8. Rollout: what to build, in what order, so the machine runs itself

Each stage ends with the machine running **without AI in the loop**. Nick
approves the policy once, at the start.

### Stage 1: build the core machine (≈4–5 agent-days: B1, B2, B3, B4, B5, B7, GC and status from B8)

Then:
- Switch on the **existing three items** through manifest `rotation`
  blocks, in the dedicated object-store checkout:
  - `dst-e1-put-get`
  - `erasure-roundtrip`
  - `loadgen-conservation`, `perCommit` only, against pushed mini-gateway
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
2. A fresh agent reproduces two of those failures from the bundle alone.
3. The live daemon then runs the three items for **72 h**. Over that time:
   - no human or AI actions,
   - cycles advance continuously,
   - the heartbeat and `STATUS.md` stay fresh,
   - the disk grows by less than 1 GiB,
   - every failure that occurs has a bundle.

### Stage 2: widen what runs (≈2–3 days: B6, B9)

- **Knobs.** Declare knobs where the harnesses already accept them. For
  example: object-store E2E tiers (`E2E_TIER_R` stays off, since it needs
  real processes), mini-gateway `DST_SEEDS`-driven scenarios, and
  `SWEEP_*`/`CHAOS_SEEDS` in `scripts/`. Agree the bounds with Nick (D3).
- **New items** (each is a manifest only, following §3):
  - object-store native fuzz targets (`FuzzNodeOps`, `FuzzSimSchedule`, …):
    `duration`, 10 min, `exportPaths`
  - the mini-gateway DST scenario sweep (`TestScenario*`)
  - mini-gateway `race-long.sh` and `soak.sh` (`perCommit`, nightly cadence
    via `minIntervalSec: 86400`)
  - labexp's own adversarial suite
- Publish the convention as stampable (B9).

**Done when:** the new items cycle for 72 h unattended, knob values vary
across runs and are recorded, and replay reproduces a knob-specific run
exactly.

### Stage 3: heavier items (as prerequisites clear)

- Benchmarks as separate assertions-off items (`kind: bench`,
  `assertions.mode: none`), with thresholds recorded as metrics.
- The k3s Release-It soak as an `exclusive` item in a night window. This
  needs SUT images, which are blocked on Nick's Docker, sudo and registry
  steps (chunks c05 and c06).
- Mutation testing of labexp's engine and parser.

### Stop conditions (all stages, automatic)

- The hostguard stops new dispatch on its own.
- Quarantine stops a single bad item.
- The **only human stop** is `systemctl --user stop labexp-daemon`, or
  disabling one item in its manifest. Twin raises it when liveness fails
  (§6.3).

---

## 9. Decisions for Nick

None of v1's D1–D6 were approved. These replace them, each with a
recommended default.

1. **Approve the model and Stage 1.** Default: **yes.**
   - The registry is the manifests, and the rotation is self-driving.
   - Campaigns are optional.
   - The Stage 1 build list is B1–B5, B7, and GC and status from B8.
2. **Queue order.** Default: **round-robin with weight 1 for every item.**
   Shuffle per cycle is available, but off.
3. **Knob randomization bounds.** Default: knobs **off in Stage 1**. In
   Stage 2, knobs are limited to values each harness already supports and
   that its tests consider valid, with no fault rates above what the
   harness's own scenarios use. Each repo's manifest PR states the bounds.
4. **Assertions default.** Default: **on for every item that can switch.**
   Assertions-off runs exist only as separate `bench` items.
5. **Budget.** Default: **keep 2000m CPU / 2 GiB** through Stage 2. Raising
   it is always your call.
6. **What labexp tests.** Default: **pushed `origin/main` only**, in
   dedicated `<repo>-labexp` checkouts. This means mini-gateway's 12 local
   commits wait until you push them.
7. **Who hears what.** Default:
   - **Nothing per failure.** Failures accumulate in the store and the
     daily `DIGEST.md` for analysis later.
   - Twin raises only **machine-down** events (stale heartbeat or status).
   - Optional AI triage runs only when you ask, or on a schedule you set.
