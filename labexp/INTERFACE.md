# labexp wrapper interface, v1

This is the interface a **wrapper** uses to put a runnable artifact into
labexp's self-driving queue. Under it, every run is saved, with its errors,
in a form you can analyze later.

It is the labexp-facing half of a two-sided design:

| Side | Who writes it | Contract |
| --- | --- | --- |
| **Artifact** | the source repo, or a build system acting for it | [`labexp/labext/ARTIFACT-CONTRACT.md`](labext/ARTIFACT-CONTRACT.md). It names no runner. |
| **Wrapper** | lab-tools, in [`labexp/labext/`](labext/README.md) | this file |

**Repositories don't follow this file, and don't need to know it exists.** A
repo's only job is to be buildable into an artifact of the contract's shape.
A wrapper in `labexp/labext/` is the only thing that knows both sides. labexp grows
by **capabilities**, and a wrapper opts an item in by declaring them.

- **Status:** interface version **1**, `apiVersion: labexp/v1`, 2026-12-03.
  Revised the same day to decouple the repos (§12).
- **Owner:** lab-tools. Changes land here, alongside the tool.
- **Rule:** if this document and labexp's code disagree, the code wins. Fix
  this document.
- **Operating plan:** [../docs/labexp-continuous-operation-plan.md](../docs/labexp-continuous-operation-plan.md)
  covers the queue policy and rollout. This file is the only definition of
  the wrapper interface.
- **Approval:** nothing here changes the live daemon. Running items in the
  rotation waits for Nick's approval of that plan.
- **Compatibility:** the `interface` block needs a labexp built from
  lab-tools main at or after `7d02551`. The binary installed in
  `~/.local/bin` at 2026-12-03 17:15 rejects it ("field interface not
  found"), so reinstall before applying these manifests. The running daemon
  is unaffected until it is restarted.

**Status labels in this document:**
- **supported:** labexp does it today.
- **declared:** labexp parses, validates and records the declaration, but
  doesn't act on it yet. This matches `CapabilityDeclared` in
  `internal/domain/capability.go`.
- **reserved:** specified here, with its build item named, but nothing
  enforces it yet.

---

## 1. Versioning and growth

- **`apiVersion: labexp/v1`** versions the manifest *file format*.
  Incompatible format changes need `labexp/v2`.
- **`interface.version: 1`** versions *this contract*.
  - Within version 1, changes are **additive only**: new capabilities, new
    optional fields, and new guarantees labexp gives back.
  - Removing a capability or tightening a requirement needs version 2, plus
    a migration note in §12.
- **Capabilities** (§9) are the growth mechanism.
  - Each has a name, a status, what the artifact must provide, and what
    labexp gives back.
  - The wrapper declares, under `interface.capabilities`, the capabilities
    its artifact entrypoint meets. The evidence is the entrypoint's entry in
    the wrapper's `artifact.yaml`. The repo declares nothing to labexp.
  - labexp validates every declaration against the registry in
    `internal/domain/capability.go` and the item's fields.
  - When labexp gains a capability, both this table and that registry gain a
    row in the same commit.
- **Validation runs at apply and again at run and replay.** labexp
  revalidates the stored spec before every execution. So if a rule is ever
  tightened, already-registered items and old replay snapshots that break
  the new rule fail at run time. Tightening a rule therefore follows the
  version-2 path: announce it, re-apply the wrapper manifests, and only then
  enforce it.
- **Undeclared means plain.** An experiment without an `interface:` block is
  still valid. It is treated as the minimal level `run`, which is how all
  manifests before 2026-12-03 behave.

## 2. Conformance levels

| Level | Capabilities | What you get |
| --- | --- | --- |
| **L0, runnable** | `run` | It joins the queue. Every run is saved with its exit status, logs, resource profile, commit and toolchain. Failures are fingerprinted. |
| **L1, reproducible** | L0 + `seeded-sweep` (or `property`) + `replay-line` + `artifacts-dir` | Seeds are swept by a cursor that never repeats. Every failure names the exact command that reproduces it, and its diagnostic files are kept in the run bundle. |
| **L2, regression-grade** | L1 + `pinned-seeds` + `determinism-check` + `assertions` (+ `config-knobs` once it is supported) | Found bugs become permanent tests. Determinism is proved on every seed. Each run records whether assertions were on, and which configuration it used. |

Levels describe a wrapped item, not a repo. object-store E1 and
mini-gateway's DST scenarios already meet the artifact side of L2. labexp
records it once B6 (knobs) lands.

## 3. The manifest contract

There is one YAML (or JSON) manifest per artifact. It is the wrapper's queue
registration.

- **Where it lives:** `lab-tools/labexp/labext/<artifact>/labexp.yaml`, next to the
  `artifact.yaml` it binds to ([labexp/labext/README.md](labext/README.md)).
- **How it is registered today:** by hand, with `labexp exp apply <file>`.
- **How it will be registered** (reserved, plan build item **B1**):
  `labexp registry sync` reads `labexp/labext/queue.yaml` and applies the manifests
  it lists.
- **Never in the source repo.** An earlier draft of this file reserved a
  `.labexp.yaml` at each repo's root. That is withdrawn: labexp doesn't read
  target repositories to find out what to run.
- **Strict parsing:** labexp rejects unknown fields and documents larger
  than 1 MiB. YAML anchors, aliases and merge keys are rejected (V8), in
  manifests, `queue.yaml` and `artifact.yaml`.

### 3.1 Repository block

| Field | Required | Meaning |
| --- | --- | --- |
| `apiVersion` | yes | `labexp/v1` |
| `repo.slug` | yes | Stable lowercase id of the artifact (today the same as the source repo's name). History hangs off it, so never rename it. |
| `repo.artifact` | one of `artifact`/`localPath` for `local` (V9, enforced at apply) | The name of a labext artifact (the `name` in its `artifact.yaml`). Each run resolves the artifact store's current pointer once, verifies the bundle digest, and runs inside that read-only bundle (§3.4). |
| `repo.artifactStore` | no | Absolute path of the labext store. Default: `$LABEXT_STORE`, else `~/.local/share/labext`. Only with `repo.artifact`. |
| `repo.localPath` | one of `artifact`/`localPath` for `local` (V9, enforced at apply) | Absolute path of a source checkout. Kept for toy and back-compat items. It has no commit versioning: the run records the checkout's HEAD, `git_dirty` and a status digest, and the daemon refuses a dirty checkout (§3.4). Setting both `artifact` and `localPath` is rejected. |
| `repo.defaultRef` | no | The ref the artifact is built from. Recorded only. |
| `repo.gitUrl` | no | Recorded for provenance. |

The block is still called `repo` because that is the field name in the code.
It describes the artifact the wrapper points at.

### 3.4 Where a run's code comes from (plan B13, B7)

**Artifact-bound item (`repo.artifact`):**
1. When a run is dispatched, labexp resolves the store's `current` pointer
   **once** and recomputes the bundle's digest. A digest that differs from
   the descriptor makes the run `infra_error` with fingerprint
   `infra/artifact_mismatch`. Nothing executes.
2. The working directory is the bundle directory joined with
   `command.workDir`. The bundle is read-only: `writableWorkspace` copies it
   as for any checkout, and `{{.ArtifactDir}}` stays the run's own artifact
   directory.
3. If the store has no good bundle yet, labexp does not burn a run. It skips
   the item's turn and writes an `artifact.unavailable` event on the repo,
   at most once per 10 minutes.
4. The run records `artifact_name`, `artifact_commit` and `artifact_digest`
   in `runs`, in `manifest.json` and in `result.json`, and `runs.git_commit`
   is the artifact commit. Quarantine probation and `rotation.perCommit` key
   on that commit; "the commit it would run now" is the store's current
   pointer.

**Checkout-bound item (`repo.localPath`):** the run records `git_dirty` and
`git_status_digest` (sha256 of `git status --porcelain`). A daemon run of a
dirty checkout is `infra_error` with fingerprint `infra/dirty_checkout`; a
foreground `labexp run` only warns.

**Every run** records `labexp_version` (`runs.labexp_version`, `manifest.json`,
`result.json`); `labexp version` prints it.

**Replay.** For an artifact-bound run, `labexp replay <run>` runs against the
bundle of the recorded commit. That is `--at-commit`, the default (the flag
is accepted and means the same). If the bundle was collected, labexp rebuilds
it (`labext rebuild` semantics) and refuses to run if the rebuilt digest
differs from the one the run recorded. `labexp replay --current <run>` runs
the newest bundle instead. A checkout-bound replay runs whatever is checked
out and warns when HEAD is not the commit the original run recorded.

### 3.2 Experiment block (one per registered item)

| Field | Required | Meaning (code: `internal/config/manifest.go`, `internal/domain/spec.go`) |
| --- | --- | --- |
| `slug` | yes | Stable id. The registry key is `<repo>/<slug>`. |
| `kind` | yes | Report label: `dst`, `property`, `fuzz`, `soak`, `release-it`, `race`, `bench` or `script`. Kinds don't change behaviour. Capabilities do. |
| `backend` | yes | `local` (a process on the host), `k8s` (a Job, which needs `command.image`), or `k8s-scenario` (needs a `scenario` block). |
| `seedMode` | yes | `range`: one process gets `{{.SeedBase}}`/`{{.SeedCount}}`. `loop`: one process per seed gets `{{.Seed}}`. `duration`: a time box gets `{{.Duration}}`. `none`: no seeds. |
| `command.argv` | local, k8s | Exact argv: the entrypoint's argv from `artifact.yaml`, plus any inputs it takes as flags. labexp never invokes a shell. Template variables are allowed (§4.1). |
| `command.env` | no | Extra environment: the bindings to the artifact's own variable names. Templates are allowed. `LABEXP_*` names are reserved. |
| `command.parser` | local, k8s | `go-test-json`, `go-fuzz`, `custom-json`, `csv-assert` or `exit-code` (§4.6). |
| `command.workDir` | no | Directory relative to the checkout. |
| `command.writableWorkspace` / `exportPaths` | no | Run in a temporary copy of the tree. Copy the listed paths into the bundle's `artifacts/` (§4.5). |
| `resources.estCpuMillis` / `estMemoryMb` | yes | The scheduler's estimate. labexp's learned profile refines it. |
| `resources.maxMemoryMb` | yes | Hard cap when the daemon runs with `--systemd-cgroups`, which the lab does. |
| `resources.timeoutSec` | yes | Hard wall-clock limit. Make the harness's own `-timeout` shorter (§4.7). |
| `resources.exclusive` | no | Runs alone, after the queue drains. Use it for cluster soaks. |
| `defaultChunkSize` / `minChunkSize` / `maxChunkSize` / `targetDurationSec` | no | Seed-chunk sizing. labexp adapts the chunk toward `targetDurationSec` from measured time per seed. |
| `enabled`, `priority` | no | Registry switch, and queue priority from 0 to 100. |
| `continuous` | no | `{enabled, priority, targetSeeds}`. When `enabled`, the daemon keeps one chunk of this item queued forever, with no campaign. `rotation` (below) supersedes it for items in the cycle; setting both `enabled` is rejected. |
| `rotation` | no | `{enabled, weight, perCommit, minIntervalSec}`, the queue-policy block (plan §4). With `enabled: true` the item is a member of the daemon's cycle. Each cycle gives every member `weight` turns (integer 1 to 10, default 1) in deterministic (repo, item) order. A turn is the next seed chunk (`range`/`loop`), one time box (`duration`) or one run (`none`). `perCommit` and `minIntervalSec` pace `none` and `duration` items: the turn runs only when the item's commit changed since its last completed run, or when `minIntervalSec` (integer, >= 0) has elapsed since it. With both unset every cycle runs the item. Both are rejected on seeded items. A skipped item counts as done for the cycle. Quarantined items are not members; an item on probation takes its single turn in the cycle. `perCommit` means the artifact's commit once plan B13 lands. Cycle numbers are recorded on queue items and runs (`cycle`, `cycle_position`, and in `result.json` and `manifest.json`). |
| `scenario` | k8s-scenario | Namespace, setup, drivers, faults, assertions and teardown (`docs/labexp-plan.md` §5). |
| `interface` | no | The wrapper's declaration of what the entrypoint meets: `version`, `capabilities`, `assertions` and `knobs` (§5, §6, §9). `assertions` is **supported** (§5); `knobs` are declared (parsed, validated and recorded in `manifest.json`). |

### 3.3 What labexp guarantees in return

| Guarantee | Status |
| --- | --- |
| **Queue turns.** Each enabled item gets turns inside the CPU and memory budget and the host guard (load > 8, < 2.5 GiB free or < 20 GB disk blocks new work). Running work is never killed by the guard. Aging prevents starvation. | supported. Items with `rotation.enabled` get an explicit round-robin cycle (**B3**); the daemon flags `--rotation-order round-robin|shuffle` and `--rotation-seed N` pick the order. |
| **Seed cursor.** For each item, seeds advance monotonically and are never repeated or skipped. Chunk size adapts toward `targetDurationSec`. | supported |
| **Run bundle.** `<artifacts>/<repo>/<slug>/<run-id>/` contains: <ul><li>`manifest.json`: the resolved spec, rendered argv, seeds, commit, toolchain and interface declaration</li><li>`result.json`: status, exit code, signal, seed counts, fingerprint, failure class, replay command, `failed_seeds`, metrics and resources</li><li>`stdout.log`, `stderr.log`</li><li>`artifacts/`</li><li>`summary.json` for `custom-json`</li><li>`REPRO.md` and `context.json` for every `failed`, `incomplete` or `infra_error` run: the replay command for every failing seed, the raw `REPLAY:`/`PIN:` lines, the assertions declaration, files worth opening and the first 40 failure lines</li></ul>All of it is written atomically. | supported |
| **Run record.** Rows in the `runs`, `run_resources` and `events` tables, queryable read-only with `labexp query`. The run's inputs are snapshotted for replay. | supported |
| **Replay.** `labexp replay [--seed N] [--current] <run>` repeats the recorded inputs. | supported. **Exact for artifact-bound items**: it runs the recorded commit's bundle (rebuilt if collected, refused on a digest mismatch). For `repo.localPath` items it uses whatever is checked out now and warns when HEAD differs from the recorded commit. |
| **Fingerprint and dedup.** Every failure is hashed from normalized output. | supported (B2). Seeds are normalized out of the text before hashing and `REPLAY:`/`PIN:` lines are never hashed. Each failure has a **class** (`test`, `panic`, `crash`, `exit`, `timeout`, `timeout-hard`, `oom`, `infra/<reason>`) that is part of the hash, so two classes never share a fingerprint. `labexp fingerprint list` groups them and `labexp fingerprint note` triages them. |
| **Quarantine.** An item that keeps failing the same way stops getting turns, and the other items keep cycling. | supported (**B5**). A quarantine state separate from `enabled` and automatic probation; see the README section "Quarantine and probation". |
| **Retention.** Passed runs are kept 14 days and failed runs 90 days, under a 10 GiB cap. The newest run for each fingerprint is never deleted. Rows and `result.json` are kept forever. | supported by `labexp gc`. The daily timer is **B8**. |
| **Metrics.** The `labexp_*` OTel series feed Grafana's *Lab / Experiments* dashboards. | supported |

## 4. Binding an artifact entrypoint

What a harness must do is defined on the artifact side, in
[`labexp/labext/ARTIFACT-CONTRACT.md`](labext/ARTIFACT-CONTRACT.md) ("AC" below).
This section says how a wrapper binds each part of it to labexp. Each item
names the capability (§9) it backs.

**The binding rule:** labexp's values reach the artifact through the
artifact's own names. The wrapper writes those names in `command.argv` and
`command.env`. An artifact never reads a `LABEXP_*` variable.

### 4.1 Seeds (`seeded-sweep`, `property`; AC §4)

- labexp renders these template variables in argv and env:

  | Variable | Meaning |
  | --- | --- |
  | `{{.Seed}}` | the current seed (`loop` mode) |
  | `{{.SeedBase}}`, `{{.SeedCount}}` | the chunk's first seed and its size (`range` mode) |
  | `{{.Duration}}` | the time box (`duration` mode) |
  | `{{.ArtifactDir}}` | the run's bundle directory (also exported as `LABEXP_ARTIFACT_DIR`) |
  | `{{.WorkDir}}` | the working directory |

- **Mapping the artifact's seed mode:**

  | Artifact `seed.mode` (AC §4) | labexp `seedMode` | Binding |
  | --- | --- | --- |
  | `range` | `range` | `base` and `count` inputs get `{{.SeedBase}}` and `{{.SeedCount}}` |
  | `single` | `loop` | the `single` input gets `{{.Seed}}` |
  | `duration` | `duration` | the time-box input gets `{{.Duration}}` |
  | `none` | `none` | nothing |

- **Worked bindings** (the names are the artifacts' own):
  - object-store and mini-gateway `simtest` harnesses:
    `env: {DST_SEED_BASE: "{{.SeedBase}}", DST_SEEDS: "{{.SeedCount}}"}`.
    Pinned seeds always run first (§4.3). `-seed=N` or `DST_SEED=N` runs
    exactly one seed.
  - rapid property tests: `-rapid.seed={{.Seed}}` in argv.
  - mini-gateway `scripts/sweep.sh`: `SWEEP_SEED_BASE` and `SWEEP_SEEDS`.

### 4.2 Reproduction lines (`replay-line`; AC §6)

- The artifact prints `REPLAY: <command>` for each failing seed. Both repos
  emit it from `simtest.ReplayCommand`, and mini-gateway's `sweep.sh` and
  `race-long.sh` reprint it in their summaries.
- labexp keeps the first as the run's `replay_cmd` and records **every**
  failing seed (from `REPLAY:` and `PIN:` lines and failing `seed=N`
  subtests) in `result.json` `failed_seeds` and the `run_failed_seeds` table.
  `REPRO.md` lists each with its `labexp replay --seed N <run-id>` command.
- An artifact that reports through a summary file puts the command in its
  `replay_cmd` field instead (§4.6).

### 4.3 Pinned seeds (`pinned-seeds`; AC §6)

- The artifact carries its regression seeds (`<pkg>/testdata/seeds.txt` in
  both repos), runs them before the swept range on every run, and prints a
  `PIN:` line on failure. `simtest.Report` does this in both repos.
- **Pinning is a reviewed commit in the source repo, never something labexp
  or a wrapper does.** The next artifact built from that repo carries the
  pin, so every later chunk in the rotation checks the bug.
- **Shrink and pin:** when a failing input is a structure rather than a seed,
  the repo shrinks it to a minimal case and commits it as a literal test.
  - object-store: `test/e2e/shrink_test.go` (`E2E_SHRINK_DEMO=1` reruns the
    shrinks) and `test/e2e/pinned_schedules_test.go`.
  - Fuzz crashers are pinned by committing
    `<pkg>/testdata/fuzz/<Target>/<file>`, which Go then runs as a plain
    test.

### 4.4 Determinism (`determinism-check`; AC §4, §6)

- **Artifact side:** the same seed, configuration and commit give the same
  result. `simtest.CheckDeterministic` and `RequireDeterministic` run every
  seed twice and compare digests, and mini-gateway's scenarios "run twice
  per seed (the replay check)".
- **labexp's side** (reserved): the run record notes that determinism was
  self-checked. A later labexp check re-runs a sampled passing seed and
  compares outcomes (plan **B2**).

### 4.5 Diagnostic files (`artifacts-dir`, `corpus-export`; AC §6)

- **Binding:** point the artifact's diagnostics input at a path under
  `{{.ArtifactDir}}`.
  - object-store: `DST_ARTIFACTS: "{{.ArtifactDir}}/eventlogs"` makes
    `simtest` write the failing seed's full event log as
    `<Test>-seed<N>.eventlog.txt`.
  - mini-gateway: `RUN_DIR: "{{.ArtifactDir}}"`.
- **Tree writes:** an entrypoint that lists `outputs.treeWrites`, such as Go
  fuzzing writing `testdata/fuzz`, is wrapped with `corpus-export`:
  - `writableWorkspace: true` runs it in a temporary copy;
  - `exportPaths: [<pkg>/testdata/fuzz]` copies the corpus and crashers into
    the bundle.

### 4.6 Results (pick the parser that matches the artifact's format; AC §6)

| Artifact `outputs.results` | labexp parser | What labexp reads |
| --- | --- | --- |
| `go-test-json` | `go-test-json` | Pass, fail and skip counted per leaf test, including `seed=N` subtests. `REPLAY:` lines are kept. |
| `go-fuzz` | `go-fuzz` | The failing-input path, from which it builds a replay of that input. |
| `summary-json` | `custom-json` | The summary file. labexp reads `{{.ArtifactDir}}/summary.json`, so bind the artifact's summary input to that path, for example `SUMMARY_PATH: "{{.ArtifactDir}}/summary.json"`. |
| `pass-fail-lines` | `csv-assert` | Output lines that start `PASS` or `FAIL` (mini-gateway `scripts/csv-assert.sh`). |
| `exit-code` | `exit-code` | 0 means pass, anything else means fail. Fingerprinted from the last 20 stderr lines. |

labexp also exports the summary path as `LABEXP_SUMMARY_PATH`. That variable
is for wrapper-side shims only. An artifact doesn't read it.

### 4.7 Exit codes, timeouts, crashes (AC §7, §8)

- **What labexp does with exit status:**
  - Any other non-zero exit is `failed`.
  - With the `exit-code` and `custom-json` parsers, exit `2` (usage or
    setup error, AC §7) is `infra_error` with class `infra/setup`. A
    `go-test-json` run that fails to build (`[build failed]`) is
    `infra_error` / `infra/build`, and `[setup failed]` is `infra/setup`.
- **Timeouts:** keep the entrypoint's own timeout (for Go, `-timeout` in
  argv) shorter than `resources.timeoutSec`. Go then prints every
  goroutine's stack before labexp's hard limit applies. A run killed by
  labexp's limit is `incomplete` / `timeout-hard`: labexp sends SIGQUIT to
  the process group first (Go then dumps every stack), waits 5 s, then
  SIGKILL. Its fingerprint is the last running test.
- **What labexp captures:**
  - The full output of a panic, a SIGSEGV or a go-test timeout is in
    `stdout.log`.
  - Each ends as its own class, with its own fingerprint: `panic` (message
    plus top in-repo frames), `crash` (signal or `fatal error:` plus top
    frames; a SIGKILL labexp did not send is also `crash`), `exit` (the
    test binary ended with a test still running, e.g. `os.Exit`: exit
    code plus last running test), `timeout` (go `-timeout`: test names plus
    stuck frames) and `oom`. `oom` comes from the cgroup `memory.events`
    `oom_kill` counter only, so it needs `--systemd-cgroups`; the scope is
    started with `MemorySwapMax=0` so `maxMemoryMb` is a real limit.
  - With `go test -json` the test binary's own exit status is not
    reported, so `exit` uses go test's exit code.
- **Configuration** reaches the entrypoint through the inputs it declares
  (AC §4). Knobs (§6) depend on that.
- **Test seams** such as mini-gateway's `SWEEP_GO` or `FUZZ_GO` are for the
  repo's own tests only. Never set them in a wrapper.

### 4.8 Long runs: cooperative stop (`stop-file`, `soak`, `scenario`; AC §8)

- **Scenario drivers:** labexp creates a stop file for the timed drivers of
  `k8s-scenario` items and exports its path as `LABEXP_STOP_FILE`
  (`/labexp-control/stop` in the driver container). Driver images need
  `/bin/sh` and `sleep`. Live acceptance verified this.
  - **Binding:** an artifact with `stop.mode: file` names its own stop
    input. The wrapper's driver command passes labexp's path to it, for
    example `sh -c 'STOP_FILE="$LABEXP_STOP_FILE" exec /driver'`. A
    `{{.StopFile}}` template variable that removes the shim is plan **B8**.
- **Local soak entrypoints** (`stop.mode: self`) take their length from an
  input bound to `{{.Duration}}` (`duration` mode), or a fixed value (`none`
  mode). mini-gateway's `soak.sh` uses `SOAK_MINUTES`.
- **Local stop file:** a stop file for local items is reserved (plan **B8**).

### 4.9 Hermetic by default (AC §3)

An item doesn't need a shell, network, Docker, sudo, or another item having
run, unless the artifact's `needs` says so and the wrapper's backend (`k8s`,
`k8s-scenario`) provides it.

- mini-gateway's `bench.sh`, `chaos.sh` (tier R), `tier-r.sh` and `soak.sh`
  part 1 need a real Postgres and Docker. They stay out of the local queue
  until a `k8s-scenario` wrapper exists.
- object-store `E2E_TIER_R=1` and `make test-cluster` are in the same
  position.

---

## 5. Assertions (`assertions`, supported; plan B4)

- **Default:** assertions are **on** in every queue run where the harness can
  switch them, as `GO-CODING-APPROACH.md` "Design-by-contract" requires.
- **Separate performance items:** an assertions-off run is a **separate
  registered item** (typically `kind: bench` with `mode: none`), never a
  toggle someone flips.
- **Declaration:**

```yaml
interface:
  capabilities: [run, assertions, ...]
  assertions:
    mode: always          # always: no switch exists; assertions are always on
                          # env:    on/off environment maps
                          # tag:    Go build tags (`noassert` style)
                          # flag:   extra argv
                          # none:   this item runs with assertions off (perf items)
    # env:  {on: {MY_ASSERT: "1"}, off: {MY_ASSERT: "0"}}
    # tag:  {on: "", off: "noassert"}
    # flag: {on: ["-assert"], off: []}
```

- **Validation:**
  - The capability and the block must appear together.
  - `env`, `tag` and `flag` modes need their matching sub-block, and no other.
  - `always` and `none` take no sub-block.
  - `LABEXP_*` keys are refused.
  - A flag or tag may not appear in both `on` and `off`.
  - `tag` mode needs a `go test`, `go build` or `go vet` argv. Any other
    argv is refused.
  - An argv that already carries an `off` flag, or an `off` tag in `-tags`,
    is refused. (Not checked for `k8s-scenario` items, whose drivers labexp
    does not rewrite.)
- **Applied on every run** (daemon, `labexp run` and `replay`, `local` and
  `k8s` backends). labexp applies the "on" side before rendering templates:

| Mode | What labexp does | Recorded |
| --- | --- | --- |
| `env` | Merges `env.on` into the process env. **`on` overrides `command.env` for the same key.** | on |
| `tag` | Adds `-tags=<on>` right after the go subcommand. An existing `-tags` (`-tags=a`, `-tags a`) is merged, and a tag in `on` that is already there is not repeated. `-tags` after `-args` or `--` belongs to the program and is left alone. An empty `on` changes nothing. | on |
| `flag` | Appends the `on` flags before the first `-args` or `--` separator, or at the end. Nothing is added when the `on` sequence is already in argv. | on |
| `always` | Nothing to apply. | on |
| `none` | Never applied. | off |
| (no block) | Nothing to apply. | unknown |

  The `k8s-scenario` backend runs drivers labexp does not rewrite, so an
  `env`, `tag` or `flag` switch is recorded as unknown there.
- **Recording:** `runs.assertions_mode` (empty when undeclared) and
  `runs.assertions_on` (1, 0, or NULL for unknown). The same two fields are
  in `manifest.json`, `result.json` and `context.json`. The manifest's
  `argv` is the argv that ran, with any `-tags` or flag added. REPRO.md has a
  line such as `Assertions: on (mode env: MY_ASSERT=1)`. `replay` applies the
  switch again, so a replay records the same state. Runs from before B4 have
  an empty mode and NULL.
- **Lint:** `domain.AssertionLintWarnings(spec)` warns when an item has no
  assertions declaration. `labexp lint` (B1) calls it.
- **Switch effectiveness (V6):** proved on a toy Go module with one assertion
  per mode (env `MY_ASSERT=1`, build tag `assert`, test flag `-assert`). A
  known-bad input fails with the switch on, passes with it off, and the run
  records `assertions_on=1`. The off runs are separate `mode: none` items that
  record `assertions_on=0`.
- **Where the declaration comes from:** the entrypoint's `assertions` entry
  in `artifact.yaml` (AC §5). The wrapper copies it; the names in an `env` or
  `flag` switch are the artifact's own.
- **What the two repos do:**
  - object-store and mini-gateway assertions are **always on**, with no off
    switch. Simulator invariants (`internal/sim/sim.go` `checkInvariants`) and
    harness checks run unconditionally, so both declare `mode: always`.
  - The only `noassert` build tag in either tree belongs to object-store's
    vendored `kb/` module.

## 6. Config knobs (`config-knobs`, declared; sampling is plan B6)

- **What a knob is:** a `config` input the artifact declares (AC §4), with
  its allowed values. The wrapper lists the ones the queue may vary. The queue samples one value per run, so coverage
  widens over time.
- **Every sampled value is recorded.** labexp writes it into the run record
  and replays it exactly.
- **Sampling is seeded from recorded inputs** (item, cycle, seed base), never
  from ambient randomness. A run whose configuration wasn't recorded can't be
  reproduced, so it can't exist.

```yaml
interface:
  capabilities: [run, config-knobs, ...]
  knobs:
    - name: seedsPerScenario          # ^[a-z][A-Za-z0-9_]{0,31}$, unique
      values: ["50", "200"]           # 1-64 distinct strings
    - name: faultRate
      range: {min: 0.0, max: 0.2, step: 0.05}   # finite, min < max, step > 0, at most 10000 steps
```

- **Validation today:**
  - The capability and the knob list appear together.
  - Names are unique and well formed.
  - Each knob has exactly one of `values` or `range`, and `values` or `range`
    is well formed.
- **Reserved (B6):**
  - `{{.Knob.<name>}}` in argv and env.
  - Per-run sampling.
  - `runs.config_json`, and storing the sampled values in replay inputs.
  - `--knob name=value` for manual runs.
- **Until B6 lands,** don't reference knobs in argv. Today's template
  validation rejects unknown variables.
- **Rules:**
  - Artifact side (AC §4): every declared combination is valid, and a
    configuration value never changes what a seed means.
  - Wrapper side: knob bounds stay inside the values the artifact declares.
  - Nick approves the bounds when the wrapper lands in `labexp/labext/`.

## 7. Process model and safety

- labexp runs `argv` directly, never through a shell.
- `local` runs happen in `repo.localPath`, or in a temporary copy with
  `writableWorkspace`. They run under a systemd user scope with the memory
  cap, in their own process group. Cancellation kills the whole group.
- labexp sets `LABEXP_SUMMARY_PATH` and `LABEXP_ARTIFACT_DIR` (the same
  path as `{{.ArtifactDir}}`) for `local` and `k8s` runs, and
  `LABEXP_STOP_FILE` for timed scenario drivers. The `LABEXP_` prefix is
  reserved for labexp. Today only `interface.assertions.env` and scenario
  drivers refuse it (V7).
- **These variables are labexp's own plumbing.** They are present in the
  process environment, but no artifact may depend on them
  ([AC §9](labext/ARTIFACT-CONTRACT.md#9-what-an-artifact-must-not-do)).
  A wrapper binds the same paths to the artifact's own names (§4.5, §4.6,
  §4.8).
- Output is captured with bounded buffers, and truncation is recorded.
- Never put secrets in a wrapper manifest, argv or env. The manifest is
  copied into every run's bundle.

## 8. Validation: what is checked, and what is still missing

**`labexp exp apply <manifest>` checks today:**
- strict schema (unknown fields, size);
- slug syntax;
- enums (kind, backend, seed mode, parser);
- argv is non-empty, and its template variables are known and well formed
  (for example a `range` item can't use `{{.Seed}}`). labexp never wraps
  argv in a shell, but an argv that itself starts `sh -c` is accepted;
- env keys, and no `LABEXP_*` key in `command.env` (V7);
- YAML anchors, aliases and merge keys are refused (V8);
- resource bounds, chunk-size ordering, priority range;
- backend-specific requirements (image, scenario);
- scenario faults and assertions.

**The `interface` block** is validated on top of that:
- `version` must be 1;
- every capability must be known, with no duplicates, and `run` must be
  present;
- cross-field checks: `seeded-sweep`/`property` ⇒ `range`/`loop`;
  `fuzz` ⇒ the `go-fuzz` parser; `corpus-export` ⇒ `writableWorkspace` and
  `exportPaths`; `summary-json` ⇒ the `custom-json` parser;
  `scenario`/`stop-file` ⇒ `k8s-scenario`; `soak` ⇒ `duration`/`none`;
- the assertions and knob rules in §5 and §6, including:
  - a range `step` must be at most `max-min` and above float64 resolution at
    `min`;
  - knob values and flags may not have surrounding whitespace;
  - env keys must match `[A-Za-z_][A-Za-z0-9_]*`;
  - an assertions switch whose `on` equals its `off` is refused.

**Missing checks (build items):**

| ID | Check | Size |
| --- | --- | --- |
| V1 | A `labexp lint <manifest>` dry run that prints the conformance level (§2) and warnings, without touching the store. | built, B1 |
| V2 | Warn when `seedMode` is `range`/`loop` but `seeded-sweep`/`property` isn't declared, or an L1 item lacks `replay-line`. | built, B1 |
| V3 | `pinned-seeds`: check `testdata/seeds.txt` syntax in the artifact. The builder runs it (B11). | S |
| V4 | Harness `-timeout` below `resources.timeoutSec` (for `go test` argv). | built, B1 |
| V5 | Knob references (`{{.Knob.x}}`) resolve to declared knobs (with B6). | S |
| V6 | `assertions` switch effectiveness: run once with "on" and confirm the run records it (with B4). **Done once by hand** on a scratch toy repo (§5). A `labexp lint` run check is still open. | M |
| V7 | Refuse `LABEXP_*` keys in `command.env`. | built, B1 |
| V8 | Reject YAML anchors and aliases (§3). | built, B1 |
| V9 | **Done (B13).** A `backend: local` item requires exactly one of `repo.artifact` or `repo.localPath`, enforced at `exp apply`. Whether the artifact resolves is checked per run (unavailable: turn skipped, `artifact.unavailable`). | S |
| V10 | `labexp lint`: every experiment in a wrapper's `labexp.yaml` matches an entrypoint in its `artifact.yaml` (argv, seed mode, results format, assertions mode), and every name it binds is one the entrypoint declares. | built, B1 |
| V11 | `labexp lint`: every item in `labexp/labext/queue.yaml` exists in the manifest and the artifact definition it names, and no manifest item is unlisted. | built, B1 |
| V12 | Descriptor check: a built bundle's `artifact.json` is valid against the artifact contract and agrees with `artifact.yaml` (with B11). | S |

## 9. Capability registry (interface v1)

| Capability | Status | The artifact provides (the wrapper binds it) | labexp gives back | Build item |
| --- | --- | --- | --- | --- |
| `run` | supported | A command plus a parser, with exit status per §4.7. | Queue turns, the run bundle and record, resource profile, fingerprint, retention. | — |
| `seeded-sweep` | supported | `range`/`loop` seed wiring (§4.1). | A seed cursor that never repeats; adaptive chunk size; seeds in the record; `replay --seed`. | — |
| `property` | supported | A property test that takes its seed (`-rapid.seed={{.Seed}}`). | Same as `seeded-sweep`; rapid's fail-file output is kept in the logs. | — |
| `replay-line` | supported | `REPLAY:` lines (§4.2). | `replay_cmd` in the record and `result.json`; every failing seed in `failed_seeds`. | — |
| `pinned-seeds` | supported (artifact side) | `testdata/seeds.txt`, run first, plus `PIN:` lines (§4.3). | Pins rerun in every chunk of the rotation for free. | V3 |
| `determinism-check` | reserved | Run each seed twice and compare digests (§4.4). | Run record flag; labexp re-checks a sampled seed. | B2 |
| `artifacts-dir` | supported | Diagnostic files under `{{.ArtifactDir}}` (§4.5). | Kept in the bundle and covered by retention; the newest run per fingerprint is never deleted. | — |
| `corpus-export` | supported | Work that writes into the tree, such as Go fuzzing. | Runs in a temporary copy; `exportPaths` are copied into the bundle. | — |
| `fuzz` | supported | Go native fuzz targets. Use `duration` mode, one target per item, `-fuzztime={{.Duration}}`. | Crasher path in the fingerprint and a synthesized replay. | Execs/sec metric and target discovery as in mini-gateway `fuzz.sh`: B8 |
| `race` | supported | `-race` in argv (`kind: race`). mini-gateway lists its packages in `tools/lint-rules/race-packages.txt`. | Same as `run`. | — |
| `soak` | supported | A self-stopping long run (§4.8). | Duration-mode scheduling. `exclusive` for cluster soaks. | B8 (local stop file) |
| `summary-json` | supported | The summary file, written to the path its summary input receives (§4.6). | Counts, fingerprint, replay and metrics recorded. | — |
| `scenario` | supported | `image`-form artifacts for SUT, load and canary drivers. The wrapper writes the scenario block. | Private namespace, timed faults, PromQL and canary assertions, teardown. | images for both repos (c05/c06, Nick) |
| `stop-file` | supported (`k8s-scenario` only) | Watch the file its stop input names, and flush (§4.8). | Cooperative shutdown of timed scenario drivers, verified live. | B8 (local items) |
| `bench` | reserved | An assertions-off item with metrics in the summary. | Metric history and regression thresholds. | plan Stage 3 |
| `assertions` | supported | Its assertions mode (AC §5), copied into the §5 declaration. | The "on" switch applied on every run, and `assertions_on` recorded in the run row, `manifest.json`, `result.json`, `context.json` and REPRO.md. | B4 |
| `config-knobs` | declared | Its `config` inputs (AC §4), listed in the §6 declaration. | Today: validated and recorded. B6: sampled, recorded, replayed. | B6 |

## 10. What the repos must do (artifact-input requirements)

**Nothing for labexp.** Neither repo adds a labexp file, reads a labexp
variable or prints a labexp-specific line. The earlier items **OS-1** and
**MG-5** ("add `.labexp.yaml`") are withdrawn. Their replacement is on the
lab-tools side: `labexp/labext/<repo>/`.

What remains are changes that make a harness a better **artifact input**, in
the harness's own terms. Each lands in that repo's own flow and must not
mention labexp. None is needed to run today's three items. Do not apply them
in lab-tools work.

**Both repos:**

| ID | Requirement | Why |
| --- | --- | --- |
| AR-1 | Stay buildable from a clean checkout of pushed `origin/main`: `go build ./...` succeeds with no uncommitted or generated-but-untracked inputs. | Artifacts are built from pushed commits only (plan B11). |
| AR-2 | Keep every harness input an environment variable or flag with a validated default, as today. A renamed or removed input is a visible change, called out in the commit. | The wrapper binds to those names (§4). |

**object-store:**

| ID | Requirement | Why |
| --- | --- | --- |
| ~~OS-1~~ | Withdrawn. | No labexp file belongs in the repo. |
| OS-2 | A fuzz entry point that runs one target without Docker Compose (a `make fuzz-local`, or a documented argv). | `make fuzz` runs inside a dev container. A hermetic entrypoint needs the plain `go test -fuzz` form (AC §3). |
| OS-3 | Print `seed=N` subtests and a `REPLAY:` line from the rapid property tests (or document `-rapid.seed` replay). | The property entrypoint has only rapid's own output, so it can't claim `replay-line`. |
| OS-4 | Make the `E2E_SHRINK_DEMO` shrinks runnable as their own entrypoint. | Keeps pinned schedules honest against the current code. |

**mini-gateway:**

| ID | Requirement | Why |
| --- | --- | --- |
| ~~MG-1~~ | Nothing to push. Checked 2026-12-03 with `git ls-remote`: `origin/main` is `8d7e13a`, and the working checkout's `main` (`f97d830`) is 12 commits **behind** it, not ahead as the plan said. | Artifacts are built from `origin/main`, so the pushed code is what gets tested once B11 lands. Until then the wrapper's `localPath` runs the older working checkout. |
| MG-2 | Let `TestConservationHoldsOnEveryExitPathUnderRandomEvents` take its seed range from `DST_SEED_BASE`/`DST_SEEDS` (today it sweeps fixed seeds 1–200 internally). | The entrypoint's seed mode becomes `range` instead of `none`, so each run covers new seeds. |
| MG-3 | `sweep.sh`, `race-long.sh`, `fuzz.sh`: optionally write the summary file (AC §6) to a path taken from a variable of the script's own naming. They already write TSV and logs to `RUN_DIR`. | Counts and metrics for script entrypoints. The alternative needs no repo change: wrap their `go test` lines directly. |
| MG-4 | Tier-R, `bench.sh` and `soak.sh` part 1 (real Postgres, Docker) available as `image`-form artifacts. | They are not hermetic locally (§4.9). The `k8s-scenario` wrapper is lab-tools work. |
| ~~MG-5~~ | Withdrawn. | Same as OS-1. |

## 11. Where this came from (north-star sources)

- **object-store:**
  - `internal/sim/simtest/{seeds,determinism}.go`: seed selection, pinned
    seeds, double-run digests, `REPLAY:`/`PIN:` report, `DST_ARTIFACTS`
    event logs.
  - `test/e2e/harness_test.go`: `E2E_FULL_SEEDS`, `seedsFor`, race sharding.
  - `test/e2e/{shrink,pinned_schedules}_test.go`: shrink and pin as
    literals.
  - `test/e2e/testdata/seeds.txt`.
  - `internal/erasure` `TestPropRoundTrip` (`-rapid.seed`).
  - About 50 `Fuzz*` targets, and `Makefile` `fuzz`.
- **mini-gateway:**
  - The adapted `internal/sim/simtest` (identical `REPLAY:`/`PIN:` lines).
  - `scripts/{sweep,fuzz,race-long,soak,chaos,gate,tier-r,bench,csv-assert}.sh`:
    env-var configuration, `RUN_DIR`, exit codes 0/1/2, `REPLAY:` in
    summaries, fuzz execs/sec classing.
  - `tools/lint-rules/race-packages.txt`.
- **Artifact side:** the harness practices these sources show are now
  stated in [`labexp/labext/ARTIFACT-CONTRACT.md`](labext/ARTIFACT-CONTRACT.md).
- **labexp:**
  - `internal/config/manifest.go`, `internal/domain/{spec,values,capability}.go`
  - `internal/config/template.go`
  - `internal/parser/*`
  - `internal/runner/local/{local,workspace}.go`
  - `internal/runner/scenario/provider.go` (`LABEXP_STOP_FILE`)

## 12. Changelog

- **v1 (2026-12-03):** first definition, extracted from object-store and
  mini-gateway.
  - Capabilities supported, declared and reserved as in §9.
  - The `interface` block is parsed, validated and recorded.
  - Assertions and knobs are declared only; plan B4 and B6 enforce them.
- **v1, B4 (2026-12-04):** `assertions` is supported. labexp applies the "on"
  switch and records `assertions_on`. New validation: `tag` mode needs a go
  argv, and an argv may not carry an `off` flag or tag. No field changed, so
  the version stays 1.
- **v1, decoupling revision (2026-12-03):** repos no longer follow this
  file. No field, capability or validation rule changed, so the version
  stays 1 and labexp's code is untouched.
  - The repo-facing rules moved to `labexp/labext/ARTIFACT-CONTRACT.md`, which names
    no runner. This file is now the wrapper side.
  - Manifests moved from `labexp/manifests/` to `labexp/labext/<artifact>/labexp.yaml`.
  - The reserved in-repo `.labexp.yaml` location is withdrawn, with repo
    items OS-1 and MG-5. Registration is `labexp/labext/queue.yaml` (B1).
  - `LABEXP_*` variables are labexp's plumbing. Artifacts take the same
    paths through inputs they name themselves (§4.5, §4.6, §4.8).
  - New validation items V10–V12. §10 is reframed as artifact-input
    requirements, and MG-1 is corrected.
