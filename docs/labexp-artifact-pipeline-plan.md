# labexp as a platform: artifact contract, adoption and backup

- **Status:** PLAN ONLY, 2026-12-04; amended 2026-12-06 (publishing stage
  removed, see the decision record below). Nothing here is approved or built.
  No code, wrapper, workflow, timer or backup job changed with this document.
- **Author:** Fable, at Nick's direction relayed by Twin
  (`~/briefs/labexp-artifact-pipeline-plan-brief2-2026-12-04.md`).
- **Builds on:** [the continuous operation plan](labexp-continuous-operation-plan.md)
  and Stage 1 as shipped (`07cc15e`). Stage 1's 72 h soak runs until
  2026-12-07T23:01:35Z. **No item in this plan starts before the soak's
  outcome is recorded.**
- **Framing (Nick, 2026-12-04):** design for about 100 future projects.
  object-store and mini-gateway are tenants #1 and #2, not the shape-givers.
  The test for the adoption surface: could a stranger wrap project #57 in an
  afternoon with only the docs?
- **Item ids:** this plan's build items are P1–P8 and P11–P13 (P9 and P10
  were withdrawn on 2026-12-06 and the ids are not reused or renumbered), so
  they don't collide with B1–B13. Its stages are PA, PB and PD (PC was
  withdrawn); "Stage 2" and "Stage 3" still mean the operating plan's stages.

## Decision record: publishing removed (2026-12-06)

On 2026-12-06 Nick removed the publishing stage. Repos do not build or
publish artifacts via GitHub; **the lab builds all artifacts.** The same day
the `actions/upload-artifact` steps were removed from both repos' CI
(mini-gateway `518eda1`, object-store `ca161d1`); the workflows themselves
and both `pages.yml` files are unchanged.

What that did to this document:

- Stage PC and items P9 and P10 are withdrawn. **11 items in 3 stages remain**
  (PD, PA, PB), down from 13 items in 4.
- §0 item 3, §2.3, §2.4, §3, §4, §5, §7, §8 and §9 are amended; §4 is reduced
  to the lab-side builder and the descriptor-only repo change.
- Decisions 6, 7, 9 and 16 are resolved by removal; 11 and 12 are moot as a
  consequence.
- The withdrawn design (release fetcher, repo kit, publishing workflow) is in
  git history at the commit before this amendment. The reasoning for the
  publish channel is kept in one paragraph in §4.1.
- Pushback points that discussed publishing are kept as the historical
  reasoning, each annotated "Settled 2026-12-06" where the decision settles
  it.
- **GitHub facts** (limits, retention, auth) in the withdrawn §4 were from
  my knowledge of the platform and were never re-checked. Nothing depends on
  them now.

## 0. The shape in one page

1. **A project describes itself once.** It ships a descriptor
   (`artifact.json`) listing its entrypoints and, for each, the inputs it
   accepts under its own names. This is today's contract, loosened so it no
   longer assumes Go, seeds, or the first two tenants' line formats.
2. **labexp derives the binding.** Today a person writes the same argv and
   variable names a second time in `labexp.yaml` and a lint rule checks the
   two agree. In the target, the queue spec is computed from the descriptor.
   The registry entry for a project shrinks to about ten lines: where the
   artifact comes from, plus only what the queue alone cares about (limits,
   pacing).
3. **The lab builds every artifact.** It builds source-form bundles from git
   (today's builder, with the Go recipe taken out of the code), verifies
   them and lands them in the store. Repos do not build or publish
   artifacts via GitHub (decision record, 2026-12-06).
4. **Adoption is three commands:** `labexp project init` scaffolds,
   `labexp artifact probe` runs every entrypoint once and reports what it
   actually did against what it declared, `labexp project add` registers.
   `labexp why <item>` answers "why isn't it running".
5. **Backup uses the tool that exists, for the data that cannot be
   recreated.** There are no published artifacts to back up, and lab-built
   source bundles are rebuilt from git. What is not backed up today, and
   matters, is run records. A small timer sends the database and failure
   bundles through `artifact-backup`'s `backup` command.

## 1. Coupling audit

Classes: **E** essential to what labexp is; **A** accident of tenants #1 and
#2; **W** a wrapper-side concern that is fine where it is.

### 1.1 Artifact contract (`labexp/labext/ARTIFACT-CONTRACT.md`)

| # | Where | What it assumes | Class | Fix |
| --- | --- | --- | --- | --- |
| C1 | §2, `descriptor.go:77` | `built.toolchain` is required. A binary bundle has none. | A | Optional. |
| C2 | §2 digest | Paths are quoted "with Go's `strconv.Quote`". A packer in another language must reimplement a Go library function. | A | The store computes the tree digest, not the descriptor's author (§2.2). The algorithm stays, specified without naming Go. |
| C3 | §2 `needs` | `toolchain: go` is a single string; no way to say "python 3.12 and node". | A | `needs.tools: [{name, probe}]`. The string form stays valid. |
| C4 | §6 results | Five formats, two of them Go's. Nothing for the format most non-Go test runners emit (JUnit XML). | A | Formats become an adapter registry. Core is `exit-code` and `summary-json`. Add `junit-xml`. |
| C5 | §6 `REPLAY:` | A line protocol from `simtest`. | E, optional | Keep. It is a good neutral convention, and it is opt-in. |
| C6 | §6 `PIN:`, `testdata/seeds.txt` | simtest's pin file path and its `<int64> [note]` format are in the contract. | A | A pin file is declared (`pins: {file, format}`), not assumed by path. |
| C7 | §7 exit status | 0/1/2 with 2 meaning setup. That is mini-gateway's script habit. pytest uses 2–5 for setup-like outcomes, cargo uses 101. | A | Declared `exit: {pass, fail, setup}` map, default 0 pass and anything else fail. |
| C8 | §4 seeds | `range`/`single`/`duration`/`none`. | E | Keep. `none` already exists, so a seedless project is legal. |
| C9 | §5 assertions | `tag` mode is Go build tags. | W | Keep, documented as the Go adapter. `env`, `flag`, `always`, `none` are general. |
| C10 | §6, §8 wording | `GOTRACEBACK`, `-timeout`, "Go dumps stacks on SIGQUIT". | A | Move to a "Go notes" appendix. |
| C11 | §2 forms | `binary` and `image` are specified, but only `source` can be built or stored. | A | Unchanged by this plan: no producer for `binary` or `image` forms exists after the 2026-12-06 removal of publishing (§3, §4.1). |

### 1.2 labexp and labext as built

| # | Where | What it assumes | Class | Fix |
| --- | --- | --- | --- | --- |
| K1 | `labext/store/build.go:411-428` | The source recipe is fixed in code: `go build ./...`, `go vet ./...`, `go env GOVERSION`. **A repo without a Go module cannot be built at all.** The `build:` block in `artifact.yaml` is documentation. | A, hard wall | The check step is declared in the definition and executed; the default is none. |
| K2 | `labext/seeds.go`, `build.go:418` | Every `testdata/seeds.txt` in any bundle must parse as simtest pins or the build fails, whether or not the entrypoint claims pinned seeds. | A, latent bug | Check only declared pin files. |
| K3 | `runner/local/local.go:902` | Every local run shells `go version` and records it as the toolchain. | A | Record the probes the descriptor's `needs.tools` declares. |
| K4 | `parser/classify.go`, `fingerprint.go` | Failure classes `panic`, `crash`, `exit`, `timeout` are recognised from Go runtime text. Seed extraction knows `-rapid.seed` and `DST_SEED`. A non-Go failure is hashed from its last 20 stderr lines, so line numbers and timestamps make each occurrence a new fingerprint and quarantine (three runs, same fingerprint) never trips. | E concept, A implementation | A generic normaliser, the artifact's own `failure_fingerprint` when it gives one, and the Go classifier as one adapter. OS-level classes (`oom`, `timeout-hard`, signal) are already general. |
| K5 | `domain/assertions.go:82` | `tag` mode rewrites `go test -tags`. | W | As C9. |
| K6 | `lint.go:272` V4 | Checks `go test -timeout`. | W | Fine: it fires only on a `go test` argv. |
| K7 | INTERFACE §3.2 `kind` | Closed list: `dst`, `property`, `fuzz`, `soak`, `release-it`, `race`, `bench`, `script`. An integration suite or a linter is `script`. | A, cosmetic | A free-form label. |
| K8 | INTERFACE §9 | `race`, `fuzz` and `property` are Go features (`-race`, native fuzzing, `-rapid.seed`) listed as general capabilities. | A | Namespaced as adapters (`go/fuzz`); the general ones stay bare. Old names remain aliases. |
| K9 | INTERFACE §2 levels | L1 and L2 are defined by seed machinery. A deterministic seedless suite can never be more than L0, although a replay of it at a pinned commit is exact. | A | Levels restated as properties: runnable, reproducible, regression-grade (§2.4). |
| K10 | `labexp.yaml` vs `artifact.yaml` | The wrapper restates argv, seed mode, parser and assertions; lint V10 exists to catch disagreement. | A of history | Derive (§2.3). |
| K11 | `cli/registry.go:19` | The registry's default path is `~/Software/lab-tools/labexp/labext`: one person's checkout of the tool's source. | A | Config, with that path as this lab's setting. |
| K12 | `queue.yaml` | One ordered file is both the member list and the cycle order. | Fine at 3 items | Per-project files; two-level rotation when the count needs it (§2.6). |
| K13 | `needs.network: false` | Declared, never enforced. Runs get a memory cap and a process group, nothing else. | Gap, not coupling | §6 pushback 7. |

### 1.3 Verdict

**The principle is not coupled; the implementation around it is.** "The
artifact names its own inputs" already keeps `DST_*` names out of labexp:
they appear in wrappers and in one seed-extraction regex, nowhere else. The
queue, the store, replay, quarantine, GC and status are tenant-neutral.

What is coupled:

- **One hard wall (K1).** A non-Go project fails at `go build`. Nothing else
  matters until this is gone.
- **Two quiet degradations (K4, K9).** A non-Go project that got past the
  wall would run, but its failures would not deduplicate and it would be
  reported as the lowest conformance level forever.
- **About ten soft assumptions** in the contract's text and enums (C1–C7,
  C10, K7, K8). Each is small and each is additive to fix.

Against the stranger standard, today: a stranger with a Go module that uses
`go test` could wrap it in an afternoon, after working out which parts of
three status-laden documents still apply, writing the same argv in two
files, committing to lab-tools and waiting on two 15-minute timers to learn
whether it worked. A stranger with anything else could not do it at all.

## 2. labexp as its own platform

### 2.1 Vocabulary

| Term | Meaning | Today's name |
| --- | --- | --- |
| **project** | A tenant: one source repository under test. | `repo` |
| **artifact** | An immutable bundle of one project at one commit, with a descriptor. | same |
| **entrypoint** | One runnable thing in an artifact. | same |
| **item** | An entrypoint registered in the queue. | `experiment` |
| **run**, **fingerprint**, **quarantine** | Unchanged. | same |

The new words are for the CLI, the API and the docs. Tables, columns and
JSON fields keep their names; `repo` and `exp` stay as command aliases.
Renaming storage would cost a migration and buy nothing.

### 2.2 The artifact contract, revised

Every change below is a loosening or a new optional field, so the contract
**stays version 1** under its own additive rule (§10 of the contract). Both
tenants' descriptors remain valid byte for byte.

- **Identity** is `name` plus `source.commit`, as now.
- **Integrity** is the tree digest, computed by the store at ingest and
  checked before every run, as B13 does now. `digest` therefore becomes
  optional in a descriptor (C2).
- **Inputs.** Keep the rule: the artifact names its inputs, the runner binds
  to them. See §2.5 for the argument.
- **Outputs.** `outputs.results` names an adapter. `exit-code` and
  `summary-json` are the core every project can meet. `junit-xml` is added,
  with a `resultsFile` binding for where the report is written. The
  summary file gains nothing; its existing `failure_fingerprint` field
  becomes authoritative when present (K4).
- **Exit.** Optional `exit: {pass: [0], fail: [1], setup: [2]}`. Absent
  means today's behaviour.
- **Stop.** Unchanged. An optional `stop.dumpSignal` says which signal makes
  the process print its stacks; absent means none is sent.
- **Needs.** `needs.tools: [{name, probe}]`, where `probe` is an argv whose
  output is recorded with each run (`["python", "--version"]`). Plus
  optional `needs.platform` (`linux/amd64`) for binary bundles.
- **Pins.** Optional `pins: {file, format}` per entrypoint. Only a declared
  file is checked at ingest.
- **Expectations.** Optional `expect: {timeoutSec, memoryMb}`: facts the
  author knows and the queue otherwise has to guess.
- **Labels.** Optional free-form `labels`, replacing the closed `kind` list.

What a non-Go descriptor looks like under it:

```json
{
  "contract": 1,
  "name": "price-feed",
  "form": "binary",
  "entrypoints": [{
    "name": "unit",
    "argv": ["./venv/bin/python", "-m", "pytest", "-q", "tests"],
    "needs": {"platform": "linux/amd64", "network": false},
    "seed": {"mode": "none"},
    "outputs": {"results": "junit-xml",
                "resultsFile": {"flag": "--junitxml"},
                "diagnostics": {"env": "RUN_OUTPUT_DIR"}},
    "exit": {"pass": [0], "fail": [1], "setup": [2, 3, 4, 5]},
    "stop": {"mode": "self"}
  }]
}
```

No seed, no Go, no `REPLAY:` line, and nothing faked.

**Where the contract lives.** It moves to `labexp/contract/`:
`ARTIFACT-CONTRACT.md`, a JSON Schema (`artifact.schema.json`) so any
language or editor can validate a descriptor without labexp, and one worked
example per ecosystem. A stub stays at the old path.

**Versioning, and how old artifacts keep working:**

- A descriptor is stored verbatim and never rewritten.
- labexp states the contract majors it reads. A descriptor with an unknown
  major is refused at ingest with a message that names both numbers.
- When version 2 exists, labexp keeps the version 1 reader and converts in
  memory. A version is dropped only when no stored run references an
  artifact of that version.
- A golden corpus (`labexp/contract/testdata/v1/`), seeded with both
  tenants' real descriptors, must ingest and derive unchanged on every
  build of labexp. That is the compatibility test.
- **A rule added after a run was recorded never blocks that run's replay.**
  Today validation re-runs at replay under the current rules
  (INTERFACE §1), so tightening one breaks old snapshots. Replay validates
  only against rules that existed at the recorded `labexp_version`.

### 2.3 Derived bindings: the registry entry shrinks

The descriptor already says that the seed base goes in `DST_SEED_BASE`. The
wrapper then says `DST_SEED_BASE: "{{.SeedBase}}"`. The second statement is
computable from the first. So are the argv, the seed mode, the parser, the
diagnostics path, the summary path, the assertions switch and the
capability list.

Target registry entry, one file per project:

```yaml
apiVersion: labexp/v2
kind: Project
name: price-feed
artifact:
  source: {kind: git, url: https://…, ref: main}
items:                       # optional; default is every entrypoint with defaults
  unit:
    rotation: {perCommit: true}
    resources: {maxMemoryMb: 768, timeoutSec: 300}
    env: {EXTRA: "1"}        # escape hatch: extra environment
```

- Resource defaults come from `expect`, then from labexp's learned profile.
- Capabilities are what the descriptor declares and the probe confirmed
  (§2.4), not a hand-written list.
- The full `labexp/v1` manifest **stays accepted indefinitely** as the
  expert form. `k8s-scenario` items need it: a scenario block is inherently
  wrapper-side.
- Both forms compile to the one internal spec that exists today
  (`domain/spec.go`), so the engine does not change.

**How tenants #1 and #2 absorb it:** they notice nothing. Their v1 manifests
keep working. `labexp project derive --diff <name>` prints the derived spec
against the registered one; a tenant moves to the short form only when that
diff is empty or every line of it is understood. Slugs do not change, so
seed cursors and history carry over.

### 2.4 The adoption path

**From zero to a queued project:**

```sh
# 1. Scaffold. Writes the registry entry here and, with --kit, the repo-side files there.
labexp project init price-feed --repo https://github.com/example/price-feed \
    --template python-pytest --kit ~/Software/price-feed

# 2. Describe. Edit artifact/descriptor.json in the repo: one entry per entrypoint.

# 3. Check, offline and instant: schema, paths exist in the tree, argv[0] resolves, needs are met here.
labexp artifact check ~/Software/price-feed

# 4. Probe: run each entrypoint once in a scratch sandbox, under the queue's own limits.
labexp artifact probe ~/Software/price-feed

# 5. Register. Validates, shows the derived queue spec, writes the registry entry.
labexp project add price-feed --dry-run
labexp project add price-feed

# 6. Watch.
labexp why price-feed/unit
labexp status --project price-feed
```

Steps 3 and 4 work on a plain directory, before anything is committed,
pushed or registered. That is the main change from today, where
the first real feedback arrives after a commit to lab-tools and a timer.

**What `init` writes.** Templates: `go-test`, `python-pytest`, `rust-cargo`,
`shell`, `generic`. With `--kit`, one repo-side file, which names neither
labexp nor lab-tools:

| File | Purpose |
| --- | --- |
| `artifact/descriptor.json` | The static descriptor: contract, name, form, entrypoints. |

The scaffolded descriptor uses a recommended set of neutral input names
(`RUN_SEED`, `RUN_SEED_COUNT`, `RUN_OUTPUT_DIR`, `RUN_RESULT_FILE`,
`RUN_STOP_FILE`) so a new harness with no names of its own has sensible
ones. They are suggestions written into a file the project owns, not names
labexp requires.

**What `probe` reports.** For each entrypoint it runs the smallest input
(one seed, the shortest time box) on a read-only copy and compares what
happened with what was declared:

```text
price-feed @ working tree (uncommitted)        contract 1
  unit        ran 4.1s  exit 0  → pass
    results     junit-xml  12 passed, 0 failed          ok
    diagnostics RUN_OUTPUT_DIR  0 files (written only on failure)   ok
    bundle      not written to                           ok
    level       reproducible (seedless, deterministic at a pinned commit)
  fuzz-decode ran 30.0s  exit 0  → pass
    seed        single via --seed; same seed twice → same result    ok
    replay      no REPLAY: line on a forced failure      WARN  [AC-044]
      a failing seed will be replayable through `labexp replay --seed`, but the run
      record will not carry the project's own command. Print:  REPLAY: <command>
  derived queue spec: 2 items (use `labexp project add --dry-run` to see it)
```

Levels, restated as properties (K9):

| Level | Meaning | How a project gets it |
| --- | --- | --- |
| **runnable** | It runs and its outcome is recorded. | Any valid entrypoint. |
| **reproducible** | A failure can be re-run exactly. | Seeded with a replayable seed, or seedless and passing the probe's run-twice check. |
| **regression-grade** | Found failures become permanent checks. | Reproducible, plus a declared pin file or committed regression inputs, plus a declared assertions mode. |

**How an error reads.** Every validation message has the same four parts: a
stable code, the exact field, what is accepted, and the fix.

```text
artifact/descriptor.json: entrypoints[0].outputs.results: "pytest" is not a results format  [AC-031]
  accepted: exit-code, summary-json, junit-xml, pass-fail-lines, go-test-json, go-fuzz
  fix:      pytest writes JUnit XML. Use {"results": "junit-xml", "resultsFile": {"flag": "--junitxml"}}
  docs:     labexp/contract/ARTIFACT-CONTRACT.md#6-output
```

Today's messages have the field path and the bad value. They lack the
accepted set, the fix and a stable code (lint's V-numbers are item numbers
from a build plan).

**Docs.** Three documents, each with one job, and no build history in any
of them:

| Document | Reader | Content |
| --- | --- | --- |
| `labexp/ADOPTING.md` | Someone wrapping a project | The six steps above, one page, one worked example per template. |
| `labexp/contract/ARTIFACT-CONTRACT.md` | Someone writing a descriptor | Reference. |
| `labexp/INTERFACE.md` | Someone writing a v1 manifest or working on labexp | Reference for the expert form. |

Status lines, B-numbers and "where this came from" sections move to a
changelog. Today they are the first thing a reader meets in all three
files.

### 2.5 "The artifact names its own inputs": keep it, and finish it

**Keep.** The alternatives were fixed names every project must read, or a
run-spec file every project must parse. Both make each of 100 projects
change to suit the runner, and both break the day the runner changes. The
rule costs a project nothing it does not already have.

**Amend in two ways:**

1. **The descriptor travels with the artifact, and is owned by the
   project.** Today the static descriptor lives in lab-tools
   (`labexp/labext/<name>/artifact.yaml`), so a renamed input needs commits
   in two repositories and breaks in between. In the repo, the harness and
   its declared inputs change in one commit. This is what the standing
   ruling already allows a repo-side folder to hold. For a repo that cannot
   be touched, the registry may still carry the descriptor.
2. **The binding is derived, not written** (§2.3). The rule was always
   meant to make the runner adapt; a human copying names by hand was the
   stopgap.

**Do not add** a "standard profile" mechanism. The recommended names in the
scaffold give new projects a convention without a second way of declaring
inputs.

### 2.6 API and what a human looks at

**CLI.** One binary, `labexp <noun> <verb>`, `--json` on everything, exit
codes 0 ok, 1 failed, 2 usage, 3 blocked. `labext` stays as an alias so the
installed timers keep working; its package stays separate from the queue.

| Noun | Verbs | Notes |
| --- | --- | --- |
| `project` | `init`, `add`, `list`, `show`, `derive`, `pause`, `resume`, `remove` | `remove` disables and keeps history. |
| `artifact` | `check`, `probe`, `list`, `show`, `build`, `verify`, `rebuild`, `gc` | Today's `labext` verbs plus `check`, `probe`. |
| `item` | `list`, `show`, `enable`, `disable`, `quarantine`, `release` | Today's `exp`. |
| `run`, `replay`, `runs`, `fingerprint`, `queue`, `query`, `gc`, `lint`, `registry sync` | unchanged | |
| `status` | `[--project P]` | Today's `report status`, also printable to the terminal. |
| `why` | `<project>[/<item>]` | New. |
| `backup` | `export`, `list` | §5. |

`labexp why` answers the question the queue cannot answer today without
SQL. One of: running; waiting its turn (position, estimate); paced (same
commit, or interval not elapsed); quarantined (reason, fingerprint, next
probation); no artifact (last build failure, with the log path);
disabled (by whom); over budget.

**Programmatic.** `--json` output is the primary machine interface, as in
the rest of lab-tools. It gains a `schema_version` field. The HTTP API on
`127.0.0.1:8090` stays read-mostly and gains read endpoints only:
`/api/v1/projects[/{name}]`, `/api/v1/artifacts[/{name}]`,
`/api/v1/items/{project}/{item}/why`, `/api/v1/fingerprints`,
`/api/v1/contract`. `repos` and `experiments` remain as they are.

**Human.** No web UI (§6 pushback 6). The surfaces are the ones that exist:

- `STATUS.md` every 5 minutes. It gains a table with one line per project:
  state (ok, failing, quarantined, no artifact, idle), newest commit
  tested, and commit lag, the time from a commit being pushed to its first
  run.
- `DIGEST.md` daily, grouped by project, new fingerprints first.
- Grafana's *Lab / Experiments* dashboards, with a project variable.
- `REPRO.md` in every failing run.

**Scheduling at scale, designed and not built.** Round-robin over a flat
list means a cycle's length grows with the item count. At 100 projects and
a 2-CPU budget a seeded item could wait most of a day for a turn. The
design is a two-level rotation: round-robin across projects, then across a
project's items, with a fast lane that gives a project's first run on a new
commit priority. It is a change inside B3's scheduler and needs no contract
or registry change. Build it when cycle time passes a threshold Nick names
(suggested: 2 hours).

## 3. Three levels of repo involvement

| Tier | The repo carries | Who builds | Use when |
| --- | --- | --- | --- |
| **0** | Nothing. The descriptor is in the registry. | Lab, from git | The repo cannot be touched. Today's arrangement. |
| **1** | `artifact/descriptor.json` | Lab, from git | Source-form projects. **Recommended default.** |
| ~~2~~ | ~~Descriptor, build script, a workflow; the repo's CI builds and publishes, the lab fetches.~~ | | **Withdrawn 2026-12-06.** Repos do not publish artifacts. |

Tier 1 needs no workflow and no publishing: the lab builder reads the
descriptor from the commit it is exporting. A project moves between the two
tiers by changing one line of its registry entry.

**Source form only suits some ecosystems.** It works when the host can run
the tree as it is: Go with its module cache, or scripts with no
dependencies. A Python project with native wheels, a Rust workspace or a
JVM build needs a dependency fetch and a toolchain at build time. For those
the natural form would be `binary` (a self-contained directory: a venv, a
static executable, a jar with its launcher) built where the toolchain
already is. That was the reason this plan once gave for letting repos
publish their own bundles. **Under the 2026-12-06 decision there is no
such path:** the lab builds everything, so a project like that needs the
lab to carry its toolchain, or a lab-side build recipe for `binary` form.
Neither is designed here. If such a project is named (pushback 2), it is a
new decision.

## 4. Lab-built artifacts (publishing withdrawn 2026-12-06)

### 4.1 Publish channel: moot

This section once evaluated where a repo should publish its own bundles
and designed the pipeline around the answer. Nick removed the publishing
stage on 2026-12-06, so the evaluation, the release pipeline (build script,
workflow, fetcher with its verification list, attestation) and the
repo-side kit are removed, along with items P9 and P10. The reasoning, in
one paragraph: GitHub Releases was the pick over GHCR and Actions artifacts
because they are retained indefinitely, are pulled anonymously with `curl`,
need no new tool, and are the one thing `artifact-backup` already reads;
Actions artifacts were rejected for their 90-day retention and token-only
download; the costs accepted were a tag and prerelease per commit, mutable
assets until immutable releases are turned on, and no artifact when CI or
GitHub is down. None of that applies now. The full text is in git history.

### 4.2 B11 and the store

**B11 stays, as the only source.** It is the Tier 0 and Tier 1 path. It can
rebuild any source bundle from its commit forever, with no dependence on
anything a repo publishes.

It changes in one way: the Go recipe leaves the code (K1). A definition may
declare `check` commands (both tenants declare `go build -o /dev/null
./...` and `go vet ./...`, so their behaviour is unchanged) and the default
is none.

**The store (B12) keeps its layout, unchanged.**

At 100 projects: with five commits kept per project at today's 24–46 MiB,
source bundles are 12–23 GiB, against 66 GiB free. That fits, but it is the
first disk number to watch. `labext gc --keep` becomes per-project
configurable and the store reports its size in `labexp status`.

### 4.3 Per-repo changes

Each lands in the repo's own flow, by whoever owns that flow. None names
labexp or lab-tools. None is needed to keep today's three items running.
The `upload-artifact` steps already removed from both repos' CI (decision
record) are not part of this list.

**mini-gateway (Tier 1):**

| # | Change |
| --- | --- |
| MG-A1 | Add `artifact/descriptor.json`: today's `labexp/labext/mini-gateway/artifact.yaml` entrypoints as JSON, with `check` commands and no `build:` block. |
| — | MG-2, MG-3 and MG-4 from INTERFACE §10 are unchanged and still optional. With MG-2 done, the change to the entrypoint's seed mode is now made in MG-A1's file, in the same commit. |

**object-store (Tier 1):**

| # | Change |
| --- | --- |
| OS-A1 | Add `artifact/descriptor.json`, as MG-A1. Nothing else. |
| — | OS-2, OS-3 and OS-4 from INTERFACE §10 are unchanged and still optional. |

**lab-tools, when each repo change has landed:** the builder is told to read
the descriptor from the tree for that project, and
`labexp/labext/<name>/artifact.yaml` is deleted. `lint` then checks the
registry against the descriptor in the current bundle.

## 5. Backup

### 5.1 What exists today (checked on the box, 2026-12-04)

- **The tool:** `lab-tools/artifact-backup`, a Go CLI installed in
  `~/.local/bin`. Two commands:
  - `sync` lists the published Releases of the configured repositories and
    copies each uploaded asset to the rclone destination, under
    `github/<owner>/<repo>/<release-id>/<asset-id>/<name>`. It verifies size
    and GitHub's sha256, uploads with rclone's immutable option, and skips
    an object that is already there with the same size.
  - `backup FILE` copies one finalized regular file under
    `local/<sha256>/<filename>`.
- **The job:** `artifact-backup.timer`, a systemd user timer, daily at 03:30
  UTC with up to 15 minutes of jitter, running `sync` through `lab-secrets`
  and the `artifact-backup-env` loader. It ran on 2026-12-03 and
  2026-12-04 and both runs succeeded.
- **Configuration:** repositories `nickstrad/object-store` and
  `nickstrad/mini-gateway`; destination `labbackup:lab-artifacts/artifacts/v1`
  on Cloudflare R2; metrics to the collector and the *Lab / Artifact
  Backups* dashboard.
- **What it has backed up:** nothing. Both runs discovered 0 assets, because
  neither repo has a release. Since 2026-12-06 neither will publish one, so
  `sync` has nothing to poll and will stay at 0. A smoke file was uploaded
  and restored by hand on 2026-12-03.
- **What it does not have:** a restore or list command (restore is a manual
  `rclone copy` through the loader), any deletion or retention, and any
  index from a name or commit to a key.
- **No other backup exists.** There is no crontab, and no other timer
  touches R2.
- **Merely mentioned until now:** `labexp gc --backup-failures`. The flag
  exists in code (`labexp/internal/cli/artifacts.go`): before pruning a
  failed run it tars the run directory and runs `artifact-backup backup`.
  The installed GC timer does not pass it, and it invokes the tool
  directly, without the loader that supplies the destination and
  credentials, so it would fail if it were passed.

So today no labexp data leaves the box: not the database, not failure
bundles, not artifact bundles.

### 5.2 What to back up

| Data | Reproducible? | Back up? |
| --- | --- | --- |
| **`labexp.db`**: every run, fingerprint, note, quarantine, seed cursor, learned profile | No | **Yes, daily.** It is 250 KiB today. |
| **Failure bundles**: `REPRO.md`, logs, diagnostics | Only if the failure is deterministic. OOMs, timeouts and infra failures are not. | **Yes, when they are written**, not 90 days later when GC is about to prune them. |
| Passing runs' bulky files | Yes, by re-running | No. |
| Published artifacts | n/a | **None exist** (decision record, 2026-12-06). |
| Lab-built source bundles (Tier 0, 1) | Yes, bit for bit, from git | **No.** GitHub is their backup. |
| Registry and wrappers | In git | No. |

### 5.3 Design

**Artifacts: nothing to back up.** The lab builds every artifact from git,
and source bundles are reproducible from their commits. The existing daily
`sync` timer has no releases to poll. Whether to retire it is not decided
here; it is harmless and does no work. The `backup FILE` command of the same
tool is what the run-record timer below uses.

**Run records: one new timer, through the same tool.**

- `labexp backup export --out <spool>` writes a consistent online snapshot
  of the database (`labexp-db-<date>.sqlite.zst`) and one archive for each
  failed, incomplete or infra-error run that has no backup record yet
  (`labexp-run-<id>.tar.zst`). Archives are built deterministically (sorted
  entries, fixed times) so a retry produces the same bytes and the same
  key.
- `labexp-backup.service` runs the export, then
  `lab-secrets run -- artifact-backup-env artifact-backup backup <file>` for
  each file. The tool prints the key as a JSON line; labexp stores it in a
  new `run_backups(run_id, key, at)` table.
- **Schedule:** daily at 03:00 UTC, ahead of the artifact sync at 03:30 and
  GC at 04:00.
- **GC does not rely on that ordering.** With backups enabled, `labexp gc`
  refuses to prune a failed run that has no backup record and says so. The
  existing `--backup-failures` flag is replaced by this.

**Retention:**

| Place | Rule |
| --- | --- |
| Local run files | Unchanged: passed 14 days, failed 90 days, 10 GiB cap, newest run per fingerprint kept. |
| Local bundles | Unchanged: newest 5 per artifact, plus any a kept failure needs. |
| R2, `local/` (database snapshots, failure bundles) | No expiry. Small. Database snapshots thin to weekly after 30 days, once the tool can delete. |
| R2, `github/` | Nothing is written there after 2026-12-06. Expiry (AB-3) is moot. |

**Restore:**

| Situation | Procedure |
| --- | --- |
| The box is lost | Reinstall lab-tools. Restore the newest `labexp-db-*` snapshot. The registry comes from git. Artifacts are rebuilt from git. Failure bundles are fetched on demand by the keys in `run_backups`. |
| Replay of an old failure whose bundle GC collected | Rebuilt from git, as today. |
| One failure bundle is wanted | `labexp backup list --run <id>` gives the key; `artifact-backup restore <key> <dir>`. |

### 5.4 What the existing tool is missing, exactly

It can serve; no parallel system is needed. One small extension remains:

| # | Gap | Smallest extension |
| --- | --- | --- |
| AB-2 | No restore command. | `artifact-backup restore KEY DEST`: an rclone copy plus a size check, and a sha256 check for `local/` keys, whose key contains the hash. |

AB-1 (stop `sync` making one API call per release, and set
`BACKUP_GITHUB_TOKEN`) and AB-3 (deletion) were withdrawn on 2026-12-06:
both existed for per-commit releases that will not be published.

Everything else is on labexp's side: the export, the key records, and the
GC gate.

## 6. Pushback

**1. Design for 100; build for the next three.** The framing is right about
interfaces and wrong if it is read as a build order. A contract, a
descriptor format, a versioning rule and a vocabulary are expensive to
change once projects depend on them and nearly free to get right now, so
those are designed for 100 here. Machinery is the opposite: a two-level
scheduler, a registry repository, a shared packaging action, R2 expiry,
sandboxing and a web UI each cost days, and each would be built against
load that does not exist and would have to be guessed. Every one of them is
deferred in §7 behind a measurable trigger. The honest test of generality
is not project #100. It is **project #3 being something other than Go.**

> **Settled 2026-12-06 (in part):** the shared packaging action named above
> is moot, since no repo publishes. The rest stands.

**2. There is no non-Go tenant, so the generalisation is designed against
imagination.** JUnit XML, the exit map and the generic fingerprint
normaliser are my best reading of pytest and cargo, not something a real
project forced. The plan's gate is a toy. Recommendation: before PB is
called done, name one real upcoming project that is not a Go module and
make it tenant #3. If none is coming in the next month, build PA's wall
removal (K1, K2, K3) and stop the generalisation there until one is.

**3. Repos building their own artifacts is pure cost for the two tenants
that exist.** Both are source-form Go. A source bundle is `git archive` of a
commit; the lab already produces it, deterministically, forever, with no
repo change, no CI minutes, no tag noise and no dependence on a release
surviving. Publishing it from CI adds failure modes and gives nothing the
lab lacks. The publishing path is worth building for the projects whose
toolchains the lab should not carry, and because it feeds the backup job.
So: build the path, pilot it on one tenant to prove it, **and do not make
it the default or retire the lab builder.** Recommended default for a
source-form project is Tier 1.

> **Settled 2026-12-06:** Nick removed the publishing path. The lab builder
> is the only source; Tier 1 is the default for both tenants.

**4. GitHub sharp edges.** Actions artifacts are unusable for this (90
days, token-only). Releases work but are not immutable by default, put a
tag per commit in the repo, and need pruning. The backup poller as written
will hit the anonymous API limit once releases are per commit (AB-1). A
workflow using the default token cannot trigger other workflows, which is
harmless here but surprises people. None of these blocks the plan; each has
its containment in §4.1 and §5.4.

> **Settled 2026-12-06:** moot. No repo publishes, so Releases, tag noise,
> mutability and the poller's API-limit problem (AB-1) no longer arise.

**5. "Back up the artifacts" aims at the wrong thing first.** Source
artifacts are the most reproducible data on the box. The data that cannot
be recreated is the run database and the failure bundles, and none of it is
backed up today. The plan backs up artifacts because it is free once they
are Release assets, but PD's first item is run records, and it is
independent of everything else here. **I recommend running PD first.**

> **Settled 2026-12-06:** the artifact leg is gone with publishing; what
> remains is exactly this point. PD is the backup plan.

**6. "Great UI" should not mean a web UI.** One operator, Grafana already
provisioned, a status file on the phone through Tailscale, and a CLI. What
is missing is not a screen but answers: `why`, a per-project status line,
and errors that say how to fix themselves. A web UI would be the most
expensive item in the plan and would duplicate Grafana.

**7. "Strangers can adopt" is about the docs, not about trust.** labexp
runs each project's code as Nick's user with a memory cap and no other
confinement; `needs.network: false` is declared and never enforced (K13).
That is acceptable while every project is Nick's own. It stops being
acceptable the day a project pulls in third-party code at run time, or
someone else's repo is registered. I have not planned a sandbox. If the 100
projects are all one owner's, record that as the trust model. If not,
sandboxing moves from deferred to a prerequisite.

**8. This plan's own weak points.**

- *Two registration forms.* The short form sits beside the v1 manifest.
  That is a second way to do one thing. It is contained by both compiling
  to one spec, but the v1 form will not go away while scenario items exist.
- *The plan is large.* Eleven items, on top of a Stage 1 whose soak has
  not finished. If the soak fails, its fixes come first and this waits.
  Each stage below is a stopping point that leaves a working system.
- *The stranger test is run by an agent.* A fresh agent with only the docs
  is a fair proxy for missing instructions and a poor one for confusing
  ones, because agents read everything. Nick trying it once himself is the
  real test.
- *The probe executes project code on the lab box before registration.*
  That is the same trust as a queue run, but it happens earlier and by
  hand.
- ~~*Binary provenance is weak until attestation is turned on.*~~ Moot
  2026-12-06: there are no published binary bundles.
- *Tier 1 moves a file into each tenant repo.* That is a deliberate,
  one-time repo change that earlier rulings worked to avoid. I think the
  ruling ("a repo-side folder may package the artifact but must not name
  labexp") covers it, but it is Nick's ruling to read.

## 7. Migration

Nothing is big-bang. Each stage ends with the three live items still
cycling, and the gate at the end of each is a rehearsal against a scratch
store and database before anything live is touched, as in Stage 1.

| Stage | What changes | What the running queue sees |
| --- | --- | --- |
| **PD. Protect the records** (P11–P13) | Run-record backup timer, GC gate, `artifact-backup restore`, a restore drill. | Nothing. GC gains a refusal that cannot fire once the first backup has run. |
| **PA. Remove the Go wall** (P1–P4) | Builder recipe declared, descriptor loosened, exit map, `junit-xml`, generic fingerprints, declared pins. A toy non-Go project runs in a scratch queue. | Nothing. Both tenants' definitions gain explicit `check` commands that equal today's fixed recipe. Their bundle digests must not change, and that is an acceptance check. |
| **PB. Adoption** (P5–P8) | `project init`, `artifact check`, `artifact probe`, derived bindings, `why`, error codes, the three documents, the schema. | Nothing. v1 manifests are untouched. |
| ~~**PC. Published artifacts** (P9, P10)~~ | Withdrawn 2026-12-06. | n/a |

PD has no dependency on the others and can run first or alongside PA.

**What Stage 1's pieces become:**

| Piece | Fate |
| --- | --- |
| B11 builder | **Adapted.** The only source. The Go recipe moves from code to the tenants' definitions. |
| B12 store | **Kept, unchanged.** |
| B13 per-commit selection | **Kept, unchanged.** |
| B1 registry sync, lint, `queue.yaml` | **Kept.** Sync also reads per-project entries. V10 applies only to v1 manifests. |
| B2 fingerprints | **Adapted.** The Go classifier becomes one adapter behind a generic normaliser. Fingerprints of existing Go failures must not change. |
| B3 rotation | **Kept.** Two-level rotation deferred. |
| B4 assertions | **Kept.** `tag` documented as the Go adapter. |
| B5 quarantine, B7 identity | **Kept, unchanged.** |
| B8 GC, STATUS, DIGEST | **Kept.** STATUS gains a per-project table; GC gains the backup gate. |
| `labext` binary | **Kept** as an alias of `labexp artifact`. |
| ARTIFACT-CONTRACT v1 | **Kept at version 1,** revised additively, moved to `labexp/contract/`. |
| INTERFACE v1 | **Kept** as the expert form. Levels restated; old capability names remain aliases. |
| `labexp/labext/<name>/artifact.yaml` | **Retired per tenant** when its descriptor lands in its repo. |
| `labexp gc --backup-failures` | **Retired,** replaced by `labexp backup export` and the GC gate. |

**Deferred, each with its trigger:**

| Item | Build it when |
| --- | --- |
| Two-level rotation with a new-commit fast lane | A full cycle takes longer than 2 hours. |
| `image` form | The first `k8s-scenario` item needs a SUT image (operating plan Stage 3). GHCR as a source is no longer assumed; how the lab produces an image is open. |
| Registry out of the lab-tools source tree | More than about 10 projects, or a second person registers one. |
| ~~Shared packaging action~~ | Withdrawn 2026-12-06: no repo publishes. |
| ~~R2 expiry (AB-3)~~ | Withdrawn 2026-12-06: nothing is written under `github/`. |
| Local sandbox, enforced `needs.network` | Before any project that is not solely Nick's code. |
| More results adapters (TAP, language-specific crash classifiers) | A real tenant needs one. |

## 8. Execution

**Flow, as Nick specified:** an Opus orchestrator session drives. Sol
agents build the items, each in its own worktree, and each lands on
`origin/main` when its gate is green. Opus does one final review pass over
the whole diff at the end, with authority to change code.

**Gate for every item:** `go vet`, `go test ./...`, `-race ./...`, gofmt,
the adversarial suite, and the linux and darwin builds, as in Stage 1.

**Standing constraints for every item:**

- Nothing starts before the soak's outcome is recorded.
- No item changes the live daemon, timers, registry or store. Rollout is a
  separate step after the final pass.
- Both tenants' bundle digests and existing failure fingerprints are
  invariants. An item that changes either has a bug.
- Repo-side changes (§4.3) are not lab-tools work and are not built by
  these agents.

Sizes: S is under half an agent-day, M about one, L about two.

### PD: protect the records

| Item | Scope | Acceptance | Needs | Size |
| --- | --- | --- | --- | --- |
| **P11** | `labexp backup export` (online database snapshot, deterministic failure archives), the `run_backups` table, `labexp backup list`. | Exporting twice yields byte-identical archives. A snapshot taken while a scratch daemon is writing opens cleanly and passes an integrity check. | — | M |
| **P12** | `artifact-backup`: AB-2 (`restore`). AB-1 was withdrawn 2026-12-06. | `restore` returns identical bytes and refuses a corrupted object. The tool's existing fuzz and race tests pass. | — | S |
| **P13** | `labexp-backup.{service,timer}`; the GC gate; removal of `--backup-failures`; the restore runbook. | In a scratch store, GC refuses to prune an unbacked failure and prunes it after a backup. **Restore drill:** from an empty directory and the R2 test prefix alone, a fresh agent restores the database and one failure bundle and replays that failure to the same fingerprint. | P11, P12 | M |

### PA: remove the Go wall

| Item | Scope | Acceptance | Needs | Size |
| --- | --- | --- | --- | --- |
| **P1** | Builder: declared `check` commands, default none (K1). Declared pin files only (K2). Run toolchain from `needs.tools` probes (K3). Both tenants' definitions gain explicit `check` lines. | A repo with no `go.mod` builds. A repo with an unrelated `testdata/seeds.txt` builds. Both tenants rebuild to their current digests (`sha256:30c59abb…`, `sha256:e6dc9d18…`). | — | M |
| **P2** | Contract revision: optional `built.toolchain` and `digest`, `needs.tools`, `exit` map, `pins`, `expect`, `labels`, `stop.dumpSignal`. Move to `labexp/contract/` with a JSON Schema and the golden corpus. Replay validates against the rules of the recorded version. | Both tenants' stored descriptors validate unchanged. The schema and the Go validator agree on every corpus file and on a set of deliberately invalid ones. A replay of a pre-change run in a copied store succeeds. | — | L |
| **P3** | Results adapters as a registry; add `junit-xml`; apply the `exit` map in the runner. | Fixture reports from pytest, cargo-nextest and Jest give correct counts and failing test names. An entrypoint declaring `setup: [5]` that exits 5 is `infra/setup`. | P2 | M |
| **P4** | Fingerprints: generic normaliser (addresses, numbers, timestamps, durations, temp paths), artifact-supplied fingerprint honoured, Go classifier behind an adapter interface. | Every fingerprint in the existing Go test corpus is unchanged. A Python traceback and a Rust panic, each produced three times with varying line noise, each give one fingerprint. A toy non-Go item quarantines after three such failures. | — | M |
| **Gate PA** | A toy project with no Go in it (shell and Python standard library; one seeded entrypoint, one seedless, one that fails) is built, queued in a scratch daemon, fails, deduplicates, quarantines, and replays. | | P1–P4 | S |

### PB: adoption

| Item | Scope | Acceptance | Needs | Size |
| --- | --- | --- | --- | --- |
| **P5** | Derived bindings: the `labexp/v2` `Project` entry, `project add/list/show/derive/pause/resume/remove`, registry sync reading both forms, configurable registry path (K11). | `project derive --diff` on both tenants shows a spec identical to the registered one, or a diff the item's notes explain line by line. Sync with a mix of v1 and v2 entries is idempotent. | P2 | L |
| **P6** | `labexp artifact check` and `labexp artifact probe`, on a directory, an archive or a stored bundle; `labext` verbs under `labexp artifact`, with the alias. | The probe's report on each tenant matches its hand-declared capabilities. The probe catches each of: writes into the bundle, a summary not written where declared, a seed that is not deterministic, an undeclared exit code. It registers nothing and leaves no files outside its scratch directory. | P2, P3 | L |
| **P7** | `labexp project init` with five templates and `--kit`; error codes and the four-part message on every contract and registry error; `labexp why`; `labexp status` with the per-project table; the HTTP read endpoints. | Every template's output passes `check` unedited and `probe` once its sample harness is in place. No generated repo-side file contains `labexp` or `lab-tools`. `why` returns the right reason for each of the seven states, set up in a scratch store. | P5, P6 | L |
| **P8** | Docs: `ADOPTING.md`, the contract reference, INTERFACE as the expert reference, history moved to a changelog. | **The stranger test.** A fresh agent given only `ADOPTING.md` and a small non-Go repository it has not seen wraps it and gets a passing queued run in a scratch daemon, within a fixed budget (suggested: 60 minutes), without reading labexp's source. Every place it got stuck is fixed, and the test is repeated with another fresh agent. | P7 | M |

### PC: withdrawn

P9 (release fetcher) and P10 (repo kit and pilot) were removed on
2026-12-06; see the decision record. The ids are not reused.

**Final pass (Opus).** The whole diff since this plan's approval, with the
Stage 1 checks repeated: the invariants above, a rehearsal with the real
items in a scratch store, the stranger test's transcript, and the restore
drill's transcript.

**Rollout, after the pass,** each a separate step with its own check:
reinstall the binaries; enable the backup timer; then, once the repo-side
changes of §4.3 have landed in their own flows, switch both tenants to
Tier 1.

**Rough total:** about 15 agent-days of building: PD is 2.5, PA is 5 and PB
is 7 to 8 with the stranger test's repeats. The earlier "about 13" did not
match its own stage figures (3 + 5 + 7–8 + 3 for PC); PC's 3 are removed
here and P12 shrank. With parallel agents, roughly a week of wall-clock.

## 9. Decisions for Nick

| # | Decision | Recommended default |
| --- | --- | --- |
| 1 | **Scope.** Approve all three stages, or a subset? | **PD and PA now.** PB after a real non-Go tenant is named (pushback 2). |
| 2 | **Order.** | **PD first.** It protects data that has no copy today and depends on nothing. |
| 3 | **Who is tenant #3?** | **Name a real project that is not a Go module.** If there is none within a month, the toy stands in and PB proceeds on that basis, knowingly. |
| 4 | **Default tier for a new source-form project.** | **Tier 1:** the repo carries its descriptor, the lab builds. |
| 5 | **Do the tenants take the one repo-side change?** A descriptor file in each repo, which names nothing lab-specific. | **Yes, once each, after PB.** Both to Tier 1. |
| 6 | ~~**Publish channel.**~~ | **Resolved by removal, 2026-12-06:** repos do not publish; the lab builds all artifacts. |
| 7 | ~~**Release hygiene.**~~ | **Resolved by removal, 2026-12-06:** there are no releases. |
| 8 | **Is the lab builder kept?** | **Yes, permanently,** as the only source (2026-12-06). |
| 9 | ~~**Shared packaging action or copied template?**~~ | **Resolved by removal, 2026-12-06:** no repo publishes. |
| 10 | **What gets backed up.** | **Run database daily and failure bundles as written; lab-built source bundles never.** (Published artifacts: none exist, 2026-12-06.) |
| 11 | ~~**A GitHub token for the backup job**~~ | **Moot, 2026-12-06:** it was needed only for per-commit releases. |
| 12 | ~~**R2 retention.**~~ | **Moot for `github/`, 2026-12-06:** nothing is written there. `local/` has no expiry; see §5.3. |
| 13 | **Where the registry lives.** | **Stay in `lab-tools/labexp/labext/` for now,** with the path made configurable. |
| 14 | **Web UI.** | **None.** CLI, STATUS and DIGEST files, Grafana. |
| 15 | **Trust model.** Are all projects Nick's own code? | **Yes, recorded as an assumption.** A sandbox becomes a prerequisite the day that changes. |
| 16 | ~~**Attestation for binary artifacts.**~~ | **Resolved by removal, 2026-12-06:** no published binary artifacts. |
| 17 | **Vocabulary.** `project` and `item` in the CLI and docs; storage names unchanged. | **Yes.** |
| 18 | **Stranger-test budget,** and does Nick run it once himself? | **60 minutes for the agent; yes, once.** |
