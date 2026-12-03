# labexp repo interface, v1

This is the contract any repository follows so labexp can run its tests and
harnesses in the self-driving queue. Under it, every run is saved, with its
errors, in a form you can analyze later. The interface came from what
**object-store** and **mini-gateway** already do (§11 lists the sources). It
is versioned and grows by **capabilities**. labexp adds a capability, and a
repo opts in by declaring it.

- **Status:** interface version **1**, `apiVersion: labexp/v1`, 2026-12-03.
- **Owner:** lab-tools. Changes land here, alongside the tool.
- **Rule:** if this document and labexp's code disagree, the code wins. Fix
  this document.
- **Operating plan:** [../docs/labexp-continuous-operation-plan.md](../docs/labexp-continuous-operation-plan.md)
  covers the queue policy and rollout. This file is the only definition of
  the repo contract.
- **Approval:** nothing here changes the live daemon. Running items in the
  rotation waits for Nick's approval of that plan.
- **Compatibility:** the `interface` block needs a labexp built from
  lab-tools main at or after this change. The binary installed in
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
  - Each has a name, a status, what the repo must provide, and what labexp
    gives back.
  - A repo declares the capabilities it meets under `interface.capabilities`.
  - labexp validates every declaration against the registry in
    `internal/domain/capability.go` and the item's fields.
  - When labexp gains a capability, both this table and that registry gain a
    row in the same commit.
- **Validation runs at apply and again at run and replay.** labexp
  revalidates the stored spec before every execution. So if a rule is ever
  tightened, already-registered items and old replay snapshots that break
  the new rule fail at run time. Tightening a rule therefore follows the
  version-2 path: announce it, re-apply the manifests, and only then enforce
  it.
- **Undeclared means plain.** An experiment without an `interface:` block is
  still valid. It is treated as the minimal level `run`, which is how all
  manifests before 2026-12-03 behave.

## 2. Conformance levels

| Level | Capabilities | What you get |
| --- | --- | --- |
| **L0, runnable** | `run` | It joins the queue. Every run is saved with its exit status, logs, resource profile, commit and toolchain. Failures are fingerprinted. |
| **L1, reproducible** | L0 + `seeded-sweep` (or `property`) + `replay-line` + `artifacts-dir` | Seeds are swept by a cursor that never repeats. Every failure names the exact command that reproduces it, and its diagnostic files are kept in the run bundle. |
| **L2, regression-grade** | L1 + `pinned-seeds` + `determinism-check` + `assertions` (+ `config-knobs` once it is supported) | Found bugs become permanent tests. Determinism is proved on every seed. Each run records whether assertions were on, and which configuration it used. |

object-store E1 and mini-gateway's DST scenarios already meet the repo side
of L2. labexp records it once B4 (assertions) and B6 (knobs) land.

## 3. The manifest contract

There is one YAML (or JSON) file per repository.

- **Where it lives today:** `lab-tools/labexp/manifests/<repo>.yaml`.
- **Where it will live** (reserved, plan build item **B1**): `.labexp.yaml`
  at the repo root, discovered by `labexp registry sync`.
- **Strict parsing:** labexp rejects unknown fields and documents larger
  than 1 MiB. YAML anchors and aliases are accepted. Don't rely on them: a
  later check may reject them.

### 3.1 Repository block

| Field | Required | Meaning |
| --- | --- | --- |
| `apiVersion` | yes | `labexp/v1` |
| `repo.slug` | yes | Stable lowercase id. History hangs off it, so never rename it. |
| `repo.localPath` | yes in practice for `local` (not enforced at apply; a local run without it fails) | Absolute path of the checkout labexp runs in. Use labexp's own detached checkout (`~/Software/<repo>-labexp`, plan B7), not a working checkout. |
| `repo.defaultRef` | no | The branch that checkout tracks. Today it is recorded only; B7 enforces it. |
| `repo.gitUrl` | no | Recorded for provenance. |

### 3.2 Experiment block (one per registered item)

| Field | Required | Meaning (code: `internal/config/manifest.go`, `internal/domain/spec.go`) |
| --- | --- | --- |
| `slug` | yes | Stable id. The registry key is `<repo>/<slug>`. |
| `kind` | yes | Report label: `dst`, `property`, `fuzz`, `soak`, `release-it`, `race`, `bench` or `script`. Kinds don't change behaviour. Capabilities do. |
| `backend` | yes | `local` (a process on the host), `k8s` (a Job, which needs `command.image`), or `k8s-scenario` (needs a `scenario` block). |
| `seedMode` | yes | `range`: one process gets `{{.SeedBase}}`/`{{.SeedCount}}`. `loop`: one process per seed gets `{{.Seed}}`. `duration`: a time box gets `{{.Duration}}`. `none`: no seeds. |
| `command.argv` | local, k8s | Exact argv. labexp never invokes a shell. Template variables are allowed (§4.1). |
| `command.env` | no | Extra environment. Templates are allowed. `LABEXP_*` names are reserved. |
| `command.parser` | local, k8s | `go-test-json`, `go-fuzz`, `custom-json`, `csv-assert` or `exit-code` (§4.6). |
| `command.workDir` | no | Directory relative to the checkout. |
| `command.writableWorkspace` / `exportPaths` | no | Run in a temporary copy of the tree. Copy the listed paths into the bundle's `artifacts/` (§4.5). |
| `resources.estCpuMillis` / `estMemoryMb` | yes | The scheduler's estimate. labexp's learned profile refines it. |
| `resources.maxMemoryMb` | yes | Hard cap when the daemon runs with `--systemd-cgroups`, which the lab does. |
| `resources.timeoutSec` | yes | Hard wall-clock limit. Make the harness's own `-timeout` shorter (§4.7). |
| `resources.exclusive` | no | Runs alone, after the queue drains. Use it for cluster soaks. |
| `defaultChunkSize` / `minChunkSize` / `maxChunkSize` / `targetDurationSec` | no | Seed-chunk sizing. labexp adapts the chunk toward `targetDurationSec` from measured time per seed. |
| `enabled`, `priority` | no | Registry switch, and queue priority from 0 to 100. |
| `continuous` | no | `{enabled, priority, targetSeeds}`. When `enabled`, the daemon keeps one chunk of this item queued forever, with no campaign. This is replaced by `rotation` in plan B3. |
| `scenario` | k8s-scenario | Namespace, setup, drivers, faults, assertions and teardown (`docs/labexp-plan.md` §5). |
| `interface` | no | The contract declaration: `version`, `capabilities`, `assertions` and `knobs` (§5, §6, §9). **Declared:** parsed, validated and recorded in every run's `manifest.json`. |

### 3.3 What labexp guarantees in return

| Guarantee | Status |
| --- | --- |
| **Queue turns.** Each enabled item gets turns inside the CPU and memory budget and the host guard (load > 8, < 2.5 GiB free or < 20 GB disk blocks new work). Running work is never killed by the guard. Aging prevents starvation. | supported. The explicit round-robin cycle is plan **B3**. |
| **Seed cursor.** For each item, seeds advance monotonically and are never repeated or skipped. Chunk size adapts toward `targetDurationSec`. | supported |
| **Run bundle.** `<artifacts>/<repo>/<slug>/<run-id>/` contains: <ul><li>`manifest.json`: the resolved spec, rendered argv, seeds, commit, toolchain and interface declaration</li><li>`result.json`: status, exit code, signal, seed counts, fingerprint, replay command, metrics and resources</li><li>`stdout.log`, `stderr.log`</li><li>`artifacts/`</li><li>`summary.json` for `custom-json`</li></ul>All of it is written atomically. | supported |
| **Run record.** Rows in the `runs`, `run_resources` and `events` tables, queryable read-only with `labexp query`. The run's inputs are snapshotted for replay. | supported |
| **Replay.** `labexp replay [--seed N] <run>` repeats the recorded inputs. | supported, but it uses the current checkout. `--at-commit` and dirty-tree refusal are **B7**. |
| **Fingerprint and dedup.** Every failure is hashed from normalized output. | supported. Normalizing seeds and separating crash classes is **B2**. |
| **Quarantine.** An item that keeps failing the same way stops getting turns, and the other items keep cycling. | partial. Today the circuit breaker disables the item. A proper quarantine state with automatic probation is **B5**. |
| **Retention.** Passed runs are kept 14 days and failed runs 90 days, under a 10 GiB cap. The newest run for each fingerprint is never deleted. Rows and `result.json` are kept forever. | supported by `labexp gc`. The daily timer is **B8**. |
| **Metrics.** The `labexp_*` OTel series feed Grafana's *Lab / Experiments* dashboards. | supported |

## 4. The harness contract

These are the north-star practices. Each item names the capability (§9) it
backs.

### 4.1 Receiving seeds (`seeded-sweep`, `property`)

- Every source of randomness in the test derives from the seed labexp passes.
  There is no ambient `time.Now()` or global `rand` in test logic.
- labexp renders these template variables in argv and env:

  | Variable | Meaning |
  | --- | --- |
  | `{{.Seed}}` | the current seed (`loop` mode) |
  | `{{.SeedBase}}`, `{{.SeedCount}}` | the chunk's first seed and its size (`range` mode) |
  | `{{.Duration}}` | the time box (`duration` mode) |
  | `{{.ArtifactDir}}` | where to write diagnostic files (also exported as `LABEXP_ARTIFACT_DIR`) |
  | `{{.WorkDir}}` | the working directory |

- **North-star wiring:** `internal/sim/simtest` in both repos.
  - `DST_SEED_BASE` and `DST_SEEDS` give a consecutive range. The defaults are
    base 1 and 3 seeds.
  - `-seed=N` or `DST_SEED=N` runs exactly one seed.
  - Pinned seeds always run first (§4.3).
  - In a manifest, `range` mode uses
    `env: {DST_SEED_BASE: "{{.SeedBase}}", DST_SEEDS: "{{.SeedCount}}"}`.
  - Property tests take `-rapid.seed={{.Seed}}` in `loop` mode.
- A harness with its own seed variables maps them the same way. For example,
  mini-gateway's `scripts/sweep.sh` uses `SWEEP_SEED_BASE` and `SWEEP_SEEDS`.

### 4.2 Saying how to reproduce a failure (`replay-line`)

On every failure, print one line per failing seed to stdout or stderr:

```text
REPLAY: go test <import-path> -run '<anchored-test-pattern>' -seed=<N> -count=1
```

- Both repos emit exactly this from `simtest.ReplayCommand`. mini-gateway's
  `sweep.sh` and `race-long.sh` reprint the line in their summaries.
- labexp keeps it as the run's `replay_cmd`. Today it keeps the first
  failing leaf; recording every failing seed is plan **B2**.
- Non-Go harnesses print the same `REPLAY: <command>` shape, or put it in
  `replay_cmd` of the summary file (§4.6).

### 4.3 Turning a failure into a permanent test (`pinned-seeds`)

- **Pinned seeds:** each package keeps regression seeds in
  `<pkg>/testdata/seeds.txt`.
  - Format: one `<int64> <note>` per line; `#` starts a comment.
  - The harness runs these seeds **before** the swept range, on every run.
  - On failure, also print:

    ```text
    PIN: echo '<seed> <TestName>' >> testdata/seeds.txt
    ```

    `simtest.Report` does this in both repos.
  - Pinning is a reviewed repo commit, never something labexp does. Once
    the pin lands, the bug is checked by every later chunk in the rotation
    and by plain `go test`.
- **Shrink and pin:** when a failing input is a structure rather than a seed,
  shrink it to a minimal case and commit it as a literal test. Pinning the
  seed alone wouldn't survive a change to how plans are generated.
  - object-store: `test/e2e/shrink_test.go` (`E2E_SHRINK_DEMO=1` reruns the
    shrinks) and `test/e2e/pinned_schedules_test.go`.
  - Fuzz crashers are pinned by committing
    `<pkg>/testdata/fuzz/<Target>/<file>`, which Go then runs as a plain
    test.

### 4.4 Determinism (`determinism-check`)

- **Requirement:** the same seed, the same configuration and the same commit
  give the same result.
- **North star:**
  - `simtest.CheckDeterministic` and `RequireDeterministic` run every seed
    twice and compare event and state digests. A digest mismatch fails the
    test with its own report.
  - mini-gateway's scenarios "run twice per seed (the replay check)".
- **labexp's side** (reserved): the run record notes that determinism was
  self-checked. A later labexp check re-runs a sampled passing seed and
  compares outcomes (plan **B2**).

### 4.5 Diagnostic files (`artifacts-dir`, `corpus-export`)

- **Where to write:** under `{{.ArtifactDir}}`. Write big files only on
  failure.
  - object-store: `DST_ARTIFACTS={{.ArtifactDir}}/eventlogs` makes
    `simtest` write the failing seed's full event log as
    `<Test>-seed<N>.eventlog.txt`.
  - mini-gateway: the harnesses' `RUN_DIR` should point at
    `{{.ArtifactDir}}`.
- **Never write into the checkout.** A harness that must, such as Go fuzzing
  writing `testdata/fuzz`, declares `corpus-export`:
  - `writableWorkspace: true` runs it in a temporary copy;
  - `exportPaths: [<pkg>/testdata/fuzz]` copies the corpus and crashers into
    the bundle.

### 4.6 Reporting results (pick one parser)

| Parser | Contract | North star |
| --- | --- | --- |
| `go-test-json` | `go test -json`. Pass, fail and skip are counted per leaf test, including `seed=N` subtests. `REPLAY:` lines are kept. | every Go test item |
| `go-fuzz` | `go test -fuzz` output. Reads the failing-input path and builds a replay of that input. | object-store `make fuzz`, mini-gateway `scripts/fuzz.sh` |
| `custom-json` (`summary-json`) | Write `$LABEXP_SUMMARY_PATH` as JSON: `{passed, failed, skipped, seeds_passed, seeds_failed, seeds_skipped, failure_fingerprint, replay_cmd, metrics: {name: number}}`. | the route for shell harnesses (for example mini-gateway's TSV-reporting scripts) |
| `csv-assert` | Output lines start `PASS` or `FAIL` (DuckDB SQL assertions over CSV). | mini-gateway `scripts/csv-assert.sh`, `test/analysis/**.sql` |
| `exit-code` | 0 means pass, anything else means fail. Fingerprinted from the last 20 stderr lines. | minimal L0 |

### 4.7 Exit codes, timeouts, crashes

- **Exit status** (mini-gateway's script convention, recommended for every
  harness):
  - `0` green;
  - `1` a check failed, including "nothing ran";
  - `2` usage or setup error.
- **What labexp does with them today:**
  - Any non-zero exit is `failed`.
  - Mapping `2` to `infra` is **reserved (B2)**. Until then, a setup error
    looks like a test failure.
- **Timeouts:** pass the harness a timeout shorter than
  `resources.timeoutSec`, such as `go test -timeout`. Go then prints every
  goroutine's stack before labexp's hard limit applies. A run killed by
  labexp's limit is `incomplete` and has no stack.
- **What a crash must leave behind:**
  - the default Go runtime output on stdout or stderr: the panic message or
    signal, and goroutine stacks;
  - any `REPLAY:`/`PIN:` lines printed before the crash.

  Don't swallow panics, and don't set `GOTRACEBACK=none`.
- **What labexp captures today:**
  - The full output of a panic, a SIGSEGV or a go-test timeout is in
    `stdout.log`. This was verified in the plan's probes.
  - **However,** SIGSEGV, `os.Exit` and a go-test timeout currently share
    one fingerprint. Classifying crashes is plan **B2**.
- **Setting choices from outside:** take settings from environment variables
  or flags with safe defaults, validate them, and exit 2 on a bad value. This
  is how every mini-gateway script works (`SWEEP_SEEDS`, `FUZZ_SECONDS`,
  `RACE_COUNT`, `SOAK_MINUTES`, …). Knobs (§6) depend on it.
- **Test seams** such as `SWEEP_GO` or `FUZZ_GO` are for the repo's own tests
  only. Never set them in a manifest.

### 4.8 Long runs: cooperative stop (`stop-file`, `soak`, `scenario`)

- **Scenario drivers:** labexp sets `LABEXP_STOP_FILE` for the timed drivers
  of `k8s-scenario` items. When that file appears, flush results and exit 0
  before the grace period ends. Driver images need `/bin/sh` and `sleep`.
  Live acceptance verified this.
- **Local soak harnesses** take their length from an env var bound to
  `{{.Duration}}` (`duration` mode), or a fixed value (`none` mode). They
  stop by themselves. mini-gateway's `soak.sh` uses `SOAK_MINUTES`.
- **Local stop file:** a `LABEXP_STOP_FILE` for local items is reserved (plan
  **B8**).

### 4.9 Hermetic by default

An item doesn't need a shell, network, Docker, sudo, or another item having
run, unless it declares so through its backend (`k8s`, `k8s-scenario`).

- mini-gateway's `bench.sh`, `chaos.sh` (tier R), `tier-r.sh` and `soak.sh`
  part 1 need a real Postgres and Docker. They stay out of the local queue
  until a `k8s-scenario` form exists.
- object-store `E2E_TIER_R=1` and `make test-cluster` are in the same
  position.

---

## 5. Assertions (`assertions`, declared; enforcement is plan B4)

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

- **Validation today:**
  - The capability and the block must appear together.
  - `env`, `tag` and `flag` modes need their matching sub-block, and no other.
  - `always` and `none` take no sub-block.
  - `LABEXP_*` keys are refused.
- **Recording today:** the declaration is copied into each run's
  `manifest.json`.
- **Reserved (B4):** labexp applies the "on" switch itself and records
  `assertions_on` in the run row.
- **What the north-star repos do:**
  - object-store and mini-gateway assertions are **always on**, with no off
    switch. Simulator invariants (`internal/sim/sim.go` `checkInvariants`) and
    harness checks run unconditionally, so both declare `mode: always`.
  - The only `noassert` build tag in either tree belongs to object-store's
    vendored `kb/` module.

## 6. Config knobs (`config-knobs`, declared; sampling is plan B6)

- **What a knob is:** a setting the harness already accepts (§4.7), declared
  with its allowed values. The queue samples one value per run, so coverage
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
- **Rule for the repo:**
  - Every declared combination must be valid.
  - A knob never changes what a seed means.
  - Knob bounds stay inside what the harness's own tests consider legal.
  - Nick approves the bounds when the manifest lands.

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
- Output is captured with bounded buffers, and truncation is recorded.
- Never put secrets in a manifest, argv or env. The manifest is copied into
  every run's bundle.

## 8. Validation: what is checked, and what is still missing

**`labexp exp apply <manifest>` checks today:**
- strict schema (unknown fields, size);
- slug syntax;
- enums (kind, backend, seed mode, parser);
- argv is non-empty, and its template variables are known and well formed
  (for example a `range` item can't use `{{.Seed}}`). labexp never wraps
  argv in a shell, but an argv that itself starts `sh -c` is accepted;
- env keys;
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
| V1 | A `labexp lint <manifest>` dry run that prints the conformance level (§2) and warnings, without touching the store. | S |
| V2 | Warn when `seedMode` is `range`/`loop` but `seeded-sweep`/`property` isn't declared, or an L1 item lacks `replay-line`. | S |
| V3 | `pinned-seeds`: check `testdata/seeds.txt` syntax in the checkout. | S |
| V4 | Harness `-timeout` below `resources.timeoutSec` (for `go test` argv). | S |
| V5 | Knob references (`{{.Knob.x}}`) resolve to declared knobs (with B6). | S |
| V6 | `assertions` switch effectiveness: run once with "on" and confirm the run records it (with B4). | M |
| V7 | Refuse `LABEXP_*` keys in `command.env`. Today only scenario drivers' `LABEXP_STOP_FILE` is refused. | S |
| V8 | Reject YAML anchors and aliases (§3). | S |
| V9 | Require `repo.localPath` when any item uses `backend: local`. | S |

## 9. Capability registry (interface v1)

| Capability | Status | The repo provides | labexp gives back | Build item |
| --- | --- | --- | --- | --- |
| `run` | supported | A command plus a parser, with exit status per §4.7. | Queue turns, the run bundle and record, resource profile, fingerprint, retention. | — |
| `seeded-sweep` | supported | `range`/`loop` seed wiring (§4.1). | A seed cursor that never repeats; adaptive chunk size; seeds in the record; `replay --seed`. | — |
| `property` | supported | A property test that takes its seed (`-rapid.seed={{.Seed}}`). | Same as `seeded-sweep`; rapid's fail-file output is kept in the logs. | — |
| `replay-line` | supported | `REPLAY:` lines (§4.2). | `replay_cmd` in the record and `result.json`. | B2 (every failing seed) |
| `pinned-seeds` | supported (repo side) | `testdata/seeds.txt`, run first, plus `PIN:` lines (§4.3). | Pins rerun in every chunk of the rotation for free. | V3 |
| `determinism-check` | reserved | Run each seed twice and compare digests (§4.4). | Run record flag; labexp re-checks a sampled seed. | B2 |
| `artifacts-dir` | supported | Diagnostic files under `{{.ArtifactDir}}` (§4.5). | Kept in the bundle and covered by retention; the newest run per fingerprint is never deleted. | — |
| `corpus-export` | supported | Work that writes into the tree, such as Go fuzzing. | Runs in a temporary copy; `exportPaths` are copied into the bundle. | — |
| `fuzz` | supported | Go native fuzz targets. Use `duration` mode, one target per item, `-fuzztime={{.Duration}}`. | Crasher path in the fingerprint and a synthesized replay. | Execs/sec metric and target discovery as in mini-gateway `fuzz.sh`: B8 |
| `race` | supported | `-race` in argv (`kind: race`). mini-gateway lists its packages in `tools/lint-rules/race-packages.txt`. | Same as `run`. | — |
| `soak` | supported | A self-stopping long run (§4.8). | Duration-mode scheduling. `exclusive` for cluster soaks. | B8 (local stop file) |
| `summary-json` | supported | `$LABEXP_SUMMARY_PATH` JSON (§4.6). | Counts, fingerprint, replay and metrics recorded. | — |
| `scenario` | supported | Container images for SUT, load and canary drivers; a scenario block. | Private namespace, timed faults, PromQL and canary assertions, teardown. | images for both repos (c05/c06, Nick) |
| `stop-file` | supported (`k8s-scenario` only) | Watch `LABEXP_STOP_FILE` and flush (§4.8). | Cooperative shutdown of timed scenario drivers, verified live. | B8 (local items) |
| `bench` | reserved | An assertions-off item with metrics in the summary. | Metric history and regression thresholds. | plan Stage 3 |
| `assertions` | declared | The §5 declaration. | Today: recorded in every run's `manifest.json`. B4: applied and recorded per run. | B4 |
| `config-knobs` | declared | The §6 declaration over existing env vars or flags. | Today: validated and recorded. B6: sampled, recorded, replayed. | B6 |

## 10. Repo tweaks for later (do not apply in lab-tools work)

These are listed so each repo can adopt the interface in its own flow. labexp
doesn't need any of them to run today's items.

**object-store:**

| ID | Tweak | Why |
| --- | --- | --- |
| OS-1 | Add `.labexp.yaml` at the root (copy of `labexp/manifests/object-store.yaml`) once B1 lands. | The manifest is versioned with the code. |
| OS-2 | A `make fuzz-local` (or a documented argv) that runs one target without Docker Compose. | `make fuzz` runs inside a dev container, which the queue can't use. The manifests call `go test -fuzz` directly. |
| OS-3 | Emit `seed=N` subtests and `REPLAY:` from the rapid property tests (or document `-rapid.seed` replay). | `property` items have only rapid's own output. |
| OS-4 | Expose `E2E_SHRINK_DEMO` shrinks as a labexp-runnable item (`kind: script`, nightly). | Keeps pinned schedules honest against the current code. |

**mini-gateway:**

| ID | Tweak | Why |
| --- | --- | --- |
| MG-1 | Push or land the 12 local `main` commits ahead of `origin/main`. | labexp tests pushed code only (plan B7). |
| MG-2 | Let `TestConservationHoldsOnEveryExitPathUnderRandomEvents` take its seed range from `DST_SEED_BASE`/`DST_SEEDS` (today it sweeps fixed seeds 1–200 internally). | It becomes `seeded-sweep`, not a deterministic rerun. |
| MG-3 | `sweep.sh`, `race-long.sh`, `fuzz.sh`: optionally write `$LABEXP_SUMMARY_PATH` (they already write TSV/logs to `RUN_DIR`), or run their `go test` lines directly as manifest items. | `summary-json` counts and metrics for script items. |
| MG-4 | Tier-R / `bench.sh` / `soak.sh` part 1 (real Postgres, Docker) as `k8s-scenario` items. | They are not hermetic locally (§4.9). |
| MG-5 | Add `.labexp.yaml` once B1 lands. | Same as OS-1. |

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
