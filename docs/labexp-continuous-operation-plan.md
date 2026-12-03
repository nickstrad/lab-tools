# labexp continuous, hands-off operation plan

Status: **proposed, awaiting Nick's approval** (2026-12-03). This is a plan.
This pass created no campaigns and changed no manifests, units, or the
object-store or mini-gateway repos.
Brief: `~/briefs/labexp-continuous-hands-off-brief-2026-12-03.md`. Author: the Opus
orchestrator. Review: Opus self-review against the brief and against the
evidence below. It is a docs-only plan for Nick, so the brief allows a
self-review. Fable reviews any code that comes out of it.

**In one paragraph:** labexp can already run a seeded experiment around the
clock. It refills chunks, sizes them to the measured runtime, stops on a
repeated failure and records enough to replay most seeded failures. It has
never run unattended for more than the few seconds of its acceptance
campaigns. Nobody is told when something breaks, and the same bug at two
seeds looks like two different bugs. Stage 0 is about two days of
small-to-medium work: a dedicated clean checkout, seed-stable fingerprints,
checkout capture, disk cleanup and a triage inbox that Twin relays. After
that, `object-store/dst-e1-put-get` goes continuous for about 100k seeds a
day. A new failure then reaches Nick as a reproduced, pinned-seed branch
waiting for approval, not as a raw alert.

---

## 1. Readiness audit

### Evidence gathered for this plan (2026-12-03, 19:50–20:00 UTC)

| Check | Command | Result |
| --- | --- | --- |
| Repo current | `git pull --ff-only` in `~/Software/lab-tools` | up to date, `main` = `origin/main` = `2cbafd9` |
| Daemon alive | `systemctl --user is-active labexp-daemon otel-collector-port-forward`; `curl 127.0.0.1:8090/healthz` | both `active` and `enabled`, up since 17:15:25 UTC, `NRestarts=0`, `{"status":"ok"}`. `Linger=yes`, so it survives logout and reboot. |
| Daemon flags | `systemctl --user show labexp-daemon -p ExecStart` | `daemon --systemd-cgroups --budget-cpu 2000m --budget-mem 2Gi --otlp-url …4318 --http-addr 127.0.0.1:8090` |
| Registered work | `labexp exp list --json` | 3 experiments, all `enabled`, priority 50, `continuous: {}`, `seed_target 0`. `dst-e1-put-get` `seed_cursor=3`, the other two at 1. |
| History | `labexp campaign list --json`; `labexp runs list --json` | 2 campaigns (`acceptance-e1` seed_count 1–2, `acceptance-v5` once), both `completed`. 4 runs, all `passed`. |
| Capacity | `labexp queue plan --json` | queue empty, 2000m / 2048 MiB all free |
| Metrics | Grafana-pod query to `lab-prometheus` | all 13 `labexp_*` series exist. `labexp_runs_total{experiment="loadgen-conservation",outcome="passed"}=1`. `time()-timestamp(labexp_daemon_heartbeat)` = 7 s. |
| Alerting | `kubectl get prometheusrules -A`; look for Alertmanager | none. The cluster has no alert rules or Alertmanager, so **nothing pages anyone**. |
| Host | `uptime`, `free -m`, `df -h /`, node allocation | load 0.3, 9.7 GiB RAM available of 12.9, 72 GiB disk free. k3s limits 2200m / 2730 Mi of 12 CPU. |
| labexp itself | `go test -tags=adversarial -race -count=1 ./agent_work/scripts/adversarial/...` | `ok` in 8.0 s (wave 1 and wave 2). `agent_work/scripts/README.md` still says "in progress". |
| Captured context | read `~/.local/share/labexp/artifacts/object-store/dst-e1-put-get/2/*` | `manifest.json` (commit `f83b368`, `go1.26.8`, argv, full spec, seed range), `result.json`, logs, **empty `artifacts/`**. Host load and free memory recorded as 0 in this early run, but filled in later runs. |
| Failure path | throwaway store `~/.local/share/labexp-probe-opus-20261203/` running a toy repo whose seeds ≡ 3 (mod 7) fail | details in §4. Replay was deterministic. Fingerprints differ per seed. A dirty tree went undetected. |
| Coordination board | `~/AI/shared_state/labexp/BOARD.md` | **stale.** c05 and c08 still `in-progress` with leases expired since 17:39. c06, c09 and c10 still `todo`, although Sol's notes record them done. |

### Built and accepted once, versus proven unattended

| Capability | Status |
| --- | --- |
| Seeded local runs (`range`/`loop`), artifact dir, `result.json`, replay | **Accepted once.** E1 seeds 43–46 and pinned seeds passed. The seed-47 fault replayed to the same fingerprint (STATE.md). Re-proved today in the throwaway store. |
| Daemon-run queue, FFD bin packing, budget, lease expiry → requeue | **Accepted once** (2 tiny campaigns, about 4 s of daemon work in total) |
| Continuous refill, adaptive chunk size, seed cursor | **Built and unit/property-tested. Never run live.** No continuous campaign has ever existed. |
| Failure circuit breaker | **Built and unit-tested. Never tripped live.** |
| GC and R2 backup of failures | **Built. Never run on the live store.** The daemon never runs it. |
| OTel → Prometheus → Grafana dashboards | **Live.** 8 overview and 9 detail panels provisioned. |
| k8s Job backend and `k8s-scenario` (Release It!) | **Accepted once with canary workloads.** No real SUT images exist: c05 and c06 are blocked on Docker and sudo. |
| Running unattended for days | **Unproven.** No restart, disk-growth, breaker or notification behaviour has been seen over hours. |

---

## 2. What's needed to start

Sizes: **S** is under half a day, **M** is 1–2 days, **L** is more than 2 days.
Owners: **Opus/Sonnet** (the Opus orchestrator and its subagents), **Astra/Sol**,
**Nick**, **Twin**. Items marked ★ block Stage 1. The rest join later stages.

### 2.1 labexp gaps (all in `lab-tools/labexp`, reviewed per repo rules)

| # | Gap (verified in code) | Fix | Size | Owner |
| --- | --- | --- | --- | --- |
| G1 ★ | **Fingerprints include the seed.** `parser/fingerprint.go:41-87` doesn't normalize numbers. Both repos' `simtest.Report` prints `seed=N`, `PIN:` and `REPLAY:` lines, so one bug gives one fingerprint per seed. In the probe, seeds 10 and 17 hit the same assertion and got `3fdfeb90…` and `d1007e71…`. Effects: the breaker (3 identical in a row) never trips on a seed-dependent bug, GC keeps every copy, and dedup is impossible. | Normalize `seed[=: ]N`, `-seed=N`, `-rapid.seed=N`, `DST_SEED*=N`, and drop `PIN:`/`REPLAY:` lines before hashing. Keep the raw lines in `replay_cmd`. Property test: the same failure at any two seeds gives the same fingerprint. | S | Opus/Sonnet |
| G2 ★ | **Replay doesn't detect a dirty or moved checkout.** `local.go:167,803-822` records only `rev-parse HEAD`. `defaultRef` is stored but never used (`manifest.go:365-374`). The probe replayed against an edited tree and recorded the same commit. | Record `git_dirty` plus a `git status --porcelain` digest in `manifest.json` and the runs table. Daemon runs on a dirty tree become `infra_error` / `dirty_checkout`. `replay` warns on a commit mismatch, and a new `replay --at-commit` runs in a temporary detached worktree of the recorded commit. | S (record and refuse) + M (`--at-commit`) | Opus/Sonnet |
| G3 ★ | **No failing-seed list per run.** The runs row stores the whole chunk range. The failing seed exists only in the harness's `REPLAY:`/`PIN:` lines, and `replay_cmd` keeps just the first. | Parse every `PIN:`/`REPLAY:` and `seed=` subtest failure into `result.json` `failed_seeds[]` and a `run_failed_seeds` table. | S | Opus/Sonnet |
| G4 ★ | **Nothing surfaces failures** (§3): no hooks, no alert rules, no breaker metric. | `labexp report` (or an `agent_work/scripts/labexp-digest.sh` that uses `labexp query`) plus a user timer. Details in §3. | M | Opus/Sonnet; Twin side: Twin |
| G5 ★ | **The daemon never runs GC** (`gc.go`; retention 14d passed / 90d failed / 10 GiB is built but manual). | `labexp-gc.timer` (daily, `labexp gc --max-gb 10`). Add `--backup-failures` once Nick decides (D5). | S | Opus/Sonnet |
| G6 | **The breaker ignores timeouts and infra errors.** `refill.go:44` stops counting at any non-`failed` run. A broken toolchain, a missing checkout or a hang burns seeds forever. | Also trip after K consecutive `infra_error` or `incomplete` runs of any fingerprint, with reason `infra`. Emit `labexp_circuit_breaker_trips_total{experiment}`. | S | Opus/Sonnet |
| G7 | **Resume is two steps.** A trip disables the experiment and pauses the campaign, but `campaign resume` doesn't re-enable it (`engine.go:1643-1652`, `refill.go:239`). | `campaign resume` re-enables the experiment and writes an event. Until then, the runbook says to run both `labexp exp enable` and `labexp campaign resume`. | S | Opus/Sonnet |
| G8 | **`-target-seeds` is absolute.** It is compared with the experiment's global cursor (`refill.go:136`), not counted from campaign start. | Document it now: the commands below pass an absolute target. Later, add `-more-seeds N`. | S | Opus/Sonnet |
| G9 | **Continuous seedless and duration experiments loop back to back** with no cadence (`refill.go:175-196`). A deterministic, seedless test such as `loadgen-conservation` would rerun forever on the same commit. | Stage 3: a `labexp-cadence.timer` that runs `labexp campaign create <exp>` (goal `once`) nightly or when the commit changes. Later, a manifest `cadence:` field (M). | S (timer) | Opus/Sonnet |
| G10 | **Any SIGKILL labexp didn't send is labelled `oom_killed`** (`local.go:716`), and there is no `--version`. The installed binary (17:15) can't be proved to match `main`. | Use the cgroup OOM counter only. Add `labexp version` (commit via `-ldflags`) and record it per run. | S | Opus/Sonnet |
| G11 | Hostguard limits (load > 8, < 2560 MB free, < 20 GB disk) and K=3 are hard-wired. | Fine for Stage 1. Make them flags only if they misfire. | — | — |
| G12 | The labexp sstate board is stale (see §1). | Close c05/c06/c08/c09/c10 through `sstate`, matching the shipped code. | S | Astra/Sol (chunk owners) |

### 2.2 Checkout hygiene ★

Today labexp runs **in place** in `~/Software/object-store` and
`~/Software/mini-gateway` (`workspace.go:21-33`). These are Nick's and the
agents' main checkouts, so a branch switch or an uncommitted edit silently
changes what an unattended run tests. Agent chunk work happens in separate
worktrees (`object-store-c05-…`, `-c09-…`, `mini-gateway-c06-…`, `-c10-…`),
so the main checkouts are clean today. Even so, nothing guarantees that.

**Proposal:** one dedicated checkout per repo that labexp owns and nobody
edits. It is a detached worktree at the pushed `origin/main`:

```sh
git -C ~/Software/object-store fetch origin
git -C ~/Software/object-store worktree add --detach ~/Software/object-store-labexp origin/main
# then set repo.localPath: /home/nick/Software/object-store-labexp in labexp/manifests/object-store.yaml,
# land it, and: labexp exp apply manifests/object-store.yaml   (check seed_cursor is preserved)
```

- **Refreshing:** `labexp-sync.timer` runs every 30 min. It runs `git fetch`,
  then `git checkout --detach origin/main` only when the repo has no queued or
  leased item (`labexp queue list --json`). It records the new head as an event
  or note.
- **What gets tested:** pushed code only. Each failure therefore names a
  commit anyone can check out.
- **mini-gateway:** local `main` is **12 commits ahead of `origin/main`**
  (unpushed "project complete — chunk 16"). Its experiments test stale code
  until Nick pushes or lands those commits (D2).
- **Workspaces:** fuzz and any experiment that writes into the tree use
  `writableWorkspace: true` plus `exportPaths`, so crashers land in the run's
  `artifacts/` instead of the tree. The tree copy is 24 MB (object-store) or
  46 MB (mini-gateway).
- **Dirty trees:** with G2, a dirty dedicated checkout fails closed as
  `dirty_checkout`, and G6 trips the breaker. Nobody is supposed to edit it,
  so this means something is wrong.

### 2.3 Experiments and their continuous settings

| Experiment | Today | Continuous setting | Throughput (measured) | Stage |
| --- | --- | --- | --- | --- |
| `object-store/dst-e1-put-get` | registered | campaign `-continuous`, no `-chunk` (adaptive; `targetDurationSec 240` clamps to `maxChunkSize 50`) | ≈0.55 s/seed + ≈0.5 s per run. Runs 1 and 2: 2 seeds in 1.57 s, 3 seeds in 2.12 s. A 50-seed chunk takes ≈30 s, so ≈140k seeds/day on 1 core. Every chunk also reruns the 2 pinned seeds in `test/e2e/testdata/seeds.txt`. | 1 |
| `object-store/erasure-roundtrip` (rapid) | registered | campaign `-continuous`, adaptive. `loop` mode starts one `go test` per seed. | not yet measured | 2 |
| object-store native fuzz (`FuzzGF256`, `FuzzNodeOps`, `FuzzSimSchedule`, `FuzzClusterNemesis`; about 50 targets) | none | new `kind: fuzz`, `seedMode: duration`, `-fuzztime={{.Duration}}`, `parser: go-fuzz`, `writableWorkspace: true`, `exportPaths: [<pkg>/testdata/fuzz]`. 1 CPU, priority 30, rotating targets. 10-min chunks come from `targetDurationSec: 600`, because `campaign create` rejects `-soak` together with `-continuous`. | — | 2 |
| mini-gateway DST scenarios (`scripts/sweep.sh`: `TestScenario*` with `DST_SEED_BASE`/`DST_SEEDS`) | none | `kind: dst`, `range`, the same pattern as E1 | — | 3 (after D2) |
| mini-gateway `scripts/race-long.sh` (`RACE_COUNT`), `scripts/soak.sh` (`SOAK_MINUTES=30`), `scripts/fuzz.sh` | none | `kind: race`/`soak`/`fuzz`, `seedMode: none`/`duration`, `parser: exit-code` (or `custom-json` once the scripts write `$LABEXP_SUMMARY_PATH`). Nightly via the G9 cadence timer, not continuous. | — | 3 |
| `mini-gateway/loadgen-conservation` | registered | seedless and deterministic. Nightly or on a new commit only (G9). Never `-continuous`. | 0.4–0.8 s | 3 |
| Benchmarks (`BenchmarkChaos100`, storage and erasure; mini-gateway `obs`) | none | `kind: bench`, nightly, `custom-json` with ns/op as metrics. Needs a small wrapper that writes `summary.json` and a regression threshold. | — | 4 |
| k3s scenario soak (`k8s-scenario`, Release It!) | runner proven with canaries | needs SUT images (c05 and c06: Docker, sudo and a registry are Nick's), a scenario manifest and `exclusive: true` in an overnight window | — | 4 |
| labexp's own adversarial suite | `make test-adversarial`, passes | `kind: script` manifest for lab-tools (`go test -tags=adversarial -race ./agent_work/scripts/adversarial/...`), nightly. This guards the runner that guards everything else. | 8 s | 2 |

### 2.4 Budget against the host's other tenants

- **Host capacity:** 12 CPUs and 12.9 GiB RAM. Already committed: k3s limits
  2.2 CPU / 2.7 GiB, plus the orchestrators' Go builds and tests, which spike.
- **The daemon budget stays 2000m / 2 GiB** through Stage 2 (D3).
  Hostguard independently refuses new dispatch above load 8, below 2.5 GiB
  free or below 20 GB disk. `--systemd-cgroups` is set, so `maxMemoryMb` is
  enforced.
- **Stage 1 use:** E1 at `GOMAXPROCS=1` and `estCpuMillis 1000`, which is
  half the budget. Stage 2 adds rapid and fuzz and fills it. A budget
  increase is always Nick's call (§3).

### 2.5 Disk and artifacts

- **Disk:** 72 GiB free today. Passing runs write about 10 KB (logs only),
  and a failing DST run adds its event log.
- **Retention (G5):** the 10 GiB cap and the 14d/90d policy keep artifacts
  bounded. GC never deletes the newest run for each failure fingerprint, and
  it keeps rows, `result.json` and `manifest.json` forever. G1 matters here
  too: without it, each per-seed fingerprint counts as unique.
- **SQLite:** about 3k rows/day in `runs` + `run_resources` + `events` is
  fine for months. Revisit it at Stage 4.

### 2.6 Commands to start Stage 1 (after ★ items and D1)

```sh
cd ~/Software/lab-tools/labexp
labexp exp apply manifests/object-store.yaml          # localPath -> object-store-labexp (landed change)
labexp exp list --json | python3 -c 'import json,sys;[print(e["slug"],e["seed_cursor"]) for e in json.load(sys.stdin)]'
labexp campaign create -continuous -target-seeds 100000 -slug e1-continuous-s1 object-store/dst-e1-put-get
labexp campaign list --json; labexp queue list --json  # first chunk enqueued within one 2 s poll
```

`-target-seeds 100000` is absolute (G8). The cursor is at 3, so this covers
about 100k new seeds, roughly 17 h at the measured rate. When the target is
reached, the campaign completes on its own.

---

## 3. The hands-off loop

### What runs, and how often

| What | Cadence | Mechanism |
| --- | --- | --- |
| Continuous seeded campaigns (E1, then rapid) | always on | daemon refill: one chunk per experiment at a time |
| Fuzz rotation | always on, at lower priority | continuous duration campaign, 10-min chunks |
| Nightly suites (race-long, soak, loadgen-conservation, the labexp adversarial suite, benches) | 02:00 UTC, or on a new commit | `labexp-cadence.timer` → `labexp campaign create … ` (goal `once`) |
| Checkout sync | 30 min | `labexp-sync.timer` (§2.2) |
| GC | daily, 04:00 UTC (after the 03:30 artifact-backup) | `labexp-gc.timer` |
| Triage scan | 15 min | `labexp-report.timer` (G4) |

### What happens on failure (no human involved)

1. **The run fails.** Refill has already moved the cursor on, so the
   campaign keeps sweeping new seeds. Nothing retries a failing chunk
   automatically.
2. **The triage scan** (every 15 min) groups failed, `infra_error` and
   `incomplete` runs by (experiment, normalized fingerprint) since its last
   pass. It looks each fingerprint up in `known-failures.tsv`.
   - **New fingerprint:** it writes
     `~/AI/labexp-ops/inbox/<date>-<exp>-<fp8>.md` (§4 lists what goes in it).
     It sets `owner: opus-triage, state: new`.
   - **Known and open:** it increments the count in the ledger and writes no
     new file.
   - **Known and fixed in `<sha>`, recurring on a commit that contains
     `<sha>`:** it writes a **regression** inbox file, which is
     high-priority.
3. **Auto-triage (Opus seat, no Nick).** The first replay is a
   pre-approved, read-only action.
   - Replay twice, using `labexp replay --seed N <run>` and the full-chunk
     `labexp replay <run>`, at the recorded commit (G2 `--at-commit`).
   - Classify the failure: product bug, test bug, infra, or flaky (not
     deterministic).
   - For a product or test bug, prepare a **local** branch
     `opus/bug-<fp8>` in a worktree of the target repo with the pinned seed
     or corpus file (§5) and, if it's obvious, a fix. Run the repo's gate on
     it.
   - Fill in the inbox file with the triage result and set
     `state: needs-nick` or `state: closed-infra`.
4. **Breaker trip** (3 identical failures in a row; with G6, also 3 infra
   failures). The experiment is disabled and its campaign paused. The scan
   turns this into a breaker inbox item. Auto-triage runs as above. Resuming
   is Nick's decision, or automatic if triage closed it as infra and the
   cause is fixed (D4).

### What reaches Nick, and how

**Twin is the only channel to Nick.** Twin already polls files for brief
results, and it polls `~/AI/labexp-ops/` the same way. The scan writes
`~/AI/labexp-ops/STATUS.md` (a heartbeat plus a one-screen summary) on every
pass.

| Trigger | Twin tells Nick | Who acts |
| --- | --- | --- |
| Inbox item reaches `needs-nick` | within one Twin poll: "new bug in `<exp>` @ `<sha>`, reproduced N/N, branch `opus/bug-xxxx` ready (pin + fix?) — approve landing?" | Nick approves → the repo owner's flow lands it |
| Regression of a fixed fingerprint | immediately, same format | Nick |
| Breaker tripped and triage can't explain it | immediately | Nick decides: resume, pause or reassign |
| `STATUS.md` older than 45 min, or `labexp_daemon_heartbeat` older than 5 min | immediately: "labexp monitoring is down" | Twin first runs `systemctl --user status labexp-daemon labexp-report.timer` and passes on the output. A restart needs Nick, or the Opus seat if Nick pre-approves it (D4). |
| Everything green | **one line per day** in Twin's normal update: seeds swept, runs, new and known fingerprints, disk | nobody. Proof of life only. |

Each inbox item names its next actor (`owner:`), so every report has someone
responsible for acting on it. An item still in `needs-nick` after 72 h is
re-raised once in the daily line. Twin never repeats a known open
fingerprint.

### What never happens without Nick

- Pushing, merging or landing anything in object-store, mini-gateway or any
  target repo. Triage branches stay local, as c05/c06/c09/c10 do today.
- Raising the daemon budget, changing hostguard limits or the unit's flags.
- Onboarding a new repo, or adding new experiment kinds or backends to the
  rotation, beyond the stages Nick approved.
- Anything that needs sudo (for example Docker for the Stage 4 images),
  including the exact command.
- Resuming a breaker-tripped experiment whose cause is a product bug.
- Deleting failure artifacts beyond the approved GC policy, or uploading
  them off-host (R2) before D5.
- Running live k3s fault scenarios (Release It!) outside an approved window.

---

## 4. Bug context and reproducibility

### What is captured today, by failure class

All of this is per run. Evidence: run 2 in the live store, and runs 1–4 in
the probe store.

| Context | Where | Captured? |
| --- | --- | --- |
| Resolved spec, rendered argv, seed range, kind, backend | `manifest.json` | **yes**. Env templates are stored unrendered, but they can be derived from the recorded seeds. |
| Git commit | `manifest.json`, `runs.git_commit` | **yes**, from HEAD only |
| Dirty tree or uncommitted diff | — | **no** (G2) |
| Toolchain | `manifest.json`, `runs.toolchain` (`go version go1.26.8 linux/amd64`) | **yes**. `GOFLAGS` and `GOTOOLCHAIN` are not recorded. |
| labexp version | — | **no** (G10) |
| stdout, stderr | `stdout.log`, `stderr.log` (bounded, with a truncation flag) | **yes** |
| Status, exit code, signal, seed counts | `result.json`, `runs` | **yes** |
| Failing seed(s) | first `REPLAY:` line only, in `replay_cmd` | **partly** (G3) |
| Failure fingerprint | `runs.failure_fingerprint`, `run.finished` event | **yes, but varies per seed** (G1) |
| Resource profile | `run_resources`: wall, CPU user and sys, peak RSS, disk written, `oom_killed`, host load and free memory at start | **yes**. Load and free memory were 0 in the earliest runs and filled in the probe (0.29, 9783 MB). |
| DST event log of the failing seed | `$DST_ARTIFACTS/<Test>-seed<N>.eventlog.txt` under the run dir (`simtest/determinism.go`) | **yes for DST**, written on failure only. That is why passing runs have an empty `artifacts/`. |
| Fuzz crasher input | the tree's `testdata/fuzz/...`, path recorded in the fingerprint | **only with `exportPaths`**. Otherwise it is left in the checkout, or lost with `writableWorkspace`. |
| Rapid shrunk counterexample | rapid's fail file and log | in stdout. Its file is copied only with `exportPaths`. |

**By class:**
- **Test failure:** `failed`, with a parser fingerprint.
- **Fuzz crash:** `failed`, with a go-fuzz fingerprint that includes the
  corpus path.
- **Timeout:** `incomplete` with **no fingerprint**, and the breaker ignores
  it (G6).
- **OOM:** `failed`, fingerprint `oom_killed`. Any external SIGKILL is also
  labelled `oom_killed` (G10).
- **Harness or infra:** `infra_error` (`exec_start_error`, `runner_error`,
  `template_error`, `parser_error`, `queue_lease_expired`).
- **`go build` failure:** labelled `failed` like a test failure.

### The replay path, as it works today

```sh
labexp runs show --json <run>        # commit, seeds, fingerprint, replay_cmd, artifact_dir
labexp runs logs <run>               # stdout/stderr
labexp replay --seed <N> <run>       # one seed, stop on first failure, attempt+1
labexp replay <run>                  # the whole original chunk (catches cross-seed state)
labexp query --json "SELECT e.slug, r.failure_fingerprint, count(*) n, min(r.id), max(r.id), max(r.finished_at), group_concat(DISTINCT r.git_commit)
  FROM runs r JOIN experiments e ON e.id=r.experiment_id
  WHERE r.status IN ('failed','infra_error','incomplete') GROUP BY 1,2 ORDER BY 6 DESC"
# then outside labexp, the harness's own line:  REPLAY: go test <pkg> -run '^…$' -seed=N -count=1
```

This query ran on the probe store. Stage 0 saves it as
`labexp/agent_work/queries/failures-by-fingerprint.sql`.

### Can a failure notification alone be reproduced deterministically?

The probe was a toy repo whose seeds ≡ 3 (mod 7) fail, run in a throwaway
store. Results:
- `run --seeds 8..12` failed on seed 10 with fingerprint `3fdfeb90…`. Its
  `replay_cmd` was the harness's `REPLAY:` line.
- `replay --seed 10 1` → attempt 2 `failed` with the **same fingerprint**.
- `run --seeds 15..19` failed on seed 17 with a **different fingerprint**
  `d1007e71…`, although it is the same bug.
- After an uncommitted edit, `replay 1` recorded the **same commit** and
  gave no warning.

The acceptance seed-47 replay (STATE.md) showed the same as the first two.

**Answer today: yes, but only when the seed is known, the harness is
seed-deterministic, and the checkout still sits at the recorded commit with
no edits.** It is **no** in these cases:

| Case | Why not | Fix |
| --- | --- | --- |
| Checkout moved or edited since the run | replay uses the current tree with no check | G2: dedicated checkout, dirty refusal, `replay --at-commit` |
| More than one failing seed in a chunk | only the first `REPLAY:` is kept | G3 |
| Fuzz crash | the crasher isn't exported | `writableWorkspace` + `exportPaths` in every fuzz manifest |
| Failure only within the chunk (cross-seed state) | a single-seed replay passes | auto-triage always replays both ways (§3). A chunk-only failure is itself a harness-isolation bug. |
| Seedless or time-random test (`loadgen-conservation` "UnderRandomEvents") | no seed to pin | audit at Stage 3: the harness must take and print a seed, or it stays out of the rotation |
| Timeout or hang | no fingerprint, no stack | G6, plus `-timeout` below `timeoutSec` in argv so Go prints the goroutine dump |

After Stage 0, **each inbox item contains** the fields below. With them,
Nick or any agent can reproduce the failure with no other context:
- experiment, run id, campaign
- commit plus `git_dirty=false`
- toolchain and labexp version
- the failing seeds
- `labexp replay --at-commit --seed N <run>` and the harness's raw
  `REPLAY:`/`PIN:` lines
- paths to the artifact dir and event log or crasher
- the first 40 lines of failure output
- the fingerprint and occurrence count
- the resource profile and host load

---

## 5. From bug to permanent test

Both repos already have the mechanism. `internal/sim/simtest/seeds.go`
**always runs pinned seeds** from each package's `testdata/seeds.txt` before
the swept range. On failure, `simtest.Report` prints
`PIN: echo '<seed> <Test>' >> testdata/seeds.txt`. **Pinning a seed in the
repo therefore puts it in every continuous E1 chunk and every normal
`go test` run for free.** No labexp manifest change is needed.

Today E1's file holds 2 seeds, `166963932986536` and `1`.

### The workflow (auto-triage does steps 1–4, Nick does step 5)

1. **Reproduce:**
   - Replay with `--seed N` and with the full chunk, at the recorded
     commit, twice.
   - If the failure doesn't repeat, label it `flaky`. Then hunt for the
     nondeterminism; the harness's determinism check, `simtest` digests,
     helps here. Flakiness is itself a bug against the determinism contract.
2. **Minimize:**
   - **rapid:** shrinks on its own; take the minimal case and `-rapid.seed`.
   - **go fuzz:** `-fuzzminimizetime` is set in the manifest.
   - **object-store DST:** use the schedule shrinker (`E2E_SHRINK_DEMO`,
     `pinned_schedules_test.go`).
   - **mini-gateway:** same pattern, via `scripts/sweep.sh` seeds.
3. **Keep it as a test, on branch `opus/bug-<fp8>`** in a target-repo
   worktree:

   | Source | Saved where | Runs again in |
   | --- | --- | --- |
   | DST seed | append the `PIN:` line to `<pkg>/testdata/seeds.txt` with a note `# <fp8> <date> <one-line cause>` | every E1 chunk, plus `go test` |
   | Fuzz crasher | commit the exported file to `<pkg>/testdata/fuzz/<Target>/<hash>` | the seed corpus runs on every `go test` |
   | rapid | an explicit example test, `TestProp…/regression_<fp8>`, or rapid's fail file in testdata | `go test` and the rapid experiment |
   | Bug in labexp itself | a `waveN_adversarial_test.go` case in `labexp/agent_work/scripts/adversarial/`. Promote it per `docs/adversarial-testing.md` (deterministic, < 200 ms, guards an invariant). | the nightly adversarial experiment |

   Add the fix if it's clear. Run the repo gate (`make gate` or `ci` in
   mini-gateway, `go test ./...` plus `-race` in object-store). Mark the
   inbox item `needs-nick`.
4. **Fold in nearby edge cases (still agent-only):**
   - Run a bounded neighbourhood sweep: foreground
     `labexp run --seeds N-500..N+500` at the fix commit.
   - Re-sweep with chunk sizes 1 and `maxChunkSize` to find boundary and
     cross-seed effects.
   - For E1, also run the same seed under `-race`. Pinned seeds and one
     unpinned seed run under race (`race_on_test.go`).
   - Any new fingerprint becomes its own inbox item.
   - If the bug class suggests a new attack, add it to the repo's adversarial
     list, as `docs/adversarial-testing.md` §3 describes for labexp.
5. **Nick approves landing.** The repo's own flow lands the branch. The
   ledger entry becomes `fixed-in <sha>`. From then on, if the fingerprint
   reappears on a descendant of `<sha>`, the scan raises a **regression**
   item (§3).

### Dedup, so Nick sees each bug once

- **Identity:** (experiment, normalized fingerprint). This needs G1. Without
  it, the probe showed one bug producing one identity per seed.
- **Ledger:** `~/AI/labexp-ops/known-failures.tsv` holds `fp, experiment,
  first_run, last_run, count, state (new|triaging|needs-nick|fixed-in
  <sha>|wontfix|infra), owner, inbox file`. Only the scan and the triage
  agent write it.
- **One inbox file per identity, ever.** Repeats only update `count` and
  `last_run`. Twin reports state *changes*, not occurrences.
- **Near-duplicates** (same test, different assertion) are triaged as
  separate items. The triage agent may mark one `dup-of <fp8>`, which
  silences it.

---

## 6. First-week rollout

**Stage 0 (days 1–2, no continuous runs yet):**
- Opus/Sonnet build the ★ items: G1, G2 (record and refuse, plus
  `--at-commit`), G3, G4, G5, plus G6, G7 and G10. These are small labexp
  changes with tests and a Fable review. They land in lab-tools.
- Opus/Sonnet create the dedicated `object-store-labexp` checkout and the
  sync timer, and save the fingerprint query.
- Twin starts polling `~/AI/labexp-ops/`.
- Astra/Sol close the stale labexp board (G12).
- Stage 0 is done when a planted failure produces exactly one inbox item
  with the §4 fields, and that item is replayed at its commit by a fresh
  agent with no other context. The planted failure runs in the throwaway
  store against a toy repo, never in the target repos.

**Stage 1 (days 2–4): `object-store/dst-e1-put-get` continuous**, alone.
- **Why this one first:** it is seed-deterministic, pinning is built in, it
  writes event logs on failure, it is already proven twice, and it is the
  cheapest (1 core).
- **Settings:** `-target-seeds 100000`, adaptive chunks (≤ 50), budget
  unchanged (2000m / 2 GiB).
- **Success after 24 h:**
  - ≥ 100k seeds, and the campaign reaches `completed` on its own.
  - The daemon is `active` with 0 restarts. Twin's staleness checks never
    fired.
  - No unexplained `infra_error`.
  - GC ran. The disk delta is under 1 GiB.
  - Either no failures, or every failure is an inbox item that was triaged
    to `needs-nick` or closed.
  - The digest line arrived daily.
- **Stop conditions (pause and tell Nick):**
  - The breaker trips for a reason triage can't explain.
  - 3 or more infra errors in an hour.
  - Hostguard throttles for more than 1 h.
  - Free disk drops below 30 GiB.
  - Host load stays above 6 for 30 min while other tenants are active.
  - Nick says stop. To stop: `labexp campaign pause e1-continuous-s1`.

**Stage 2 (days 4–6):**
- Add `object-store/erasure-roundtrip` continuous.
- Add one object-store fuzz rotation: start with `FuzzNodeOps` and
  `FuzzSimSchedule`, 10-min chunks, priority 30, with `exportPaths`.
- Add the nightly labexp adversarial-suite experiment.
- Re-run E1 to `-target-seeds` = cursor + 100k per day, or leave it open
  (`-target-seeds 0`) once D3 allows.
- Same success criteria, plus fuzz crashers land in `artifacts/`.

**Stage 3 (week 2):**
- mini-gateway (after D2): the DST scenario sweep goes continuous.
- `race-long`, `soak` and `loadgen-conservation` run nightly through the
  cadence timer (G9).
- Audit the seedless test for seed control first.

**Stage 4 (later):**
- Benchmarks with regression thresholds.
- k3s Release It! soak in an approved overnight window. This needs c05 and
  c06 images, which need Docker, sudo and a registry from Nick.
- Mutation testing on labexp's engine and parser (`docs/adversarial-testing.md` §5).

### Decisions for Nick

Each comes with a recommended default.

1. **D1: Approve Stage 0 and Stage 1 as written.** Default: yes. Stage 0
   labexp code is built by Opus/Sonnet and reviewed by Fable.
2. **D2: What labexp tests.** Default: **only pushed `origin/main`, in a
   dedicated detached checkout per repo.** mini-gateway's 12 unpushed local
   commits join the rotation once you push or land them.
3. **D3: Budget.** Default: keep **2000m / 2 GiB** through Stage 2.
   Reconsider (for example 4000m / 4 GiB) only after a clean Stage 2 week.
   Seed campaigns run with bounded targets until then.
4. **D4: What the Opus seat may do without asking.** Default:
   - Replay, triage, write inbox items and prepare **local** fix or pin
     branches: yes.
   - Restart a dead daemon, or resume a breaker that triage closed as
     infra: yes, with a note.
   - Land in target repos, or resume after a product-bug trip: never.
5. **D5: Off-host failure backups.** Default: enable
   `labexp gc --backup-failures` to the existing R2 `lab-artifacts` bucket.
   Artifacts are test logs and event logs, with no secrets.
6. **D6: Notification channel.** Default: **Twin only.** Immediate messages
   for `needs-nick`, regressions, unexplained breaker trips and monitoring
   outages, plus one green line per day. No Grafana alerting or Alertmanager
   for now; that is a separate platform chunk if you want phone pushes
   without Twin.
