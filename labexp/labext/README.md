# labext: the bridge between repo artifacts and labexp's queue

labexp runs tests and harnesses from other repositories in a self-driving
queue. Those repositories know nothing about labexp or lab-tools. This folder
is the bridge between the two sides, and the only place that knows both.

- **Status:** proposed with the
  [continuous operation plan](../../docs/labexp-continuous-operation-plan.md),
  2026-12-03. Nothing here is approved, and nothing here changed the live
  daemon.
- **What works today:** the three wrapper manifests parse with a labexp built
  from this main. An earlier revision of each item is registered in the live
  daemon and passed acceptance.
- **What is built (Stage 1, items B11 source form and B12):** `labext`, the
  builder and artifact store that reads each `artifact.yaml`. See
  [The labext builder](#the-labext-builder).
- **What is built (Stage 1):**
  - B1: `labexp registry sync` reads `queue.yaml` and registers the listed
    wrappers, and `labexp lint` checks the whole folder. See
    [Registry sync and lint](#registry-sync-and-lint).
  - B13 and B7: the queue runs each item inside the artifact bundle for a
    commit, and records the run's identity. See
    [How a wrapper binds to an artifact](#how-a-wrapper-binds-to-an-artifact).
- **What remains:** the timers are not installed until rollout. See
  [Status](#status).

## The two sides

| Side | Owner | What it is | Defined in |
| --- | --- | --- | --- |
| **Artifact** | the source repo, or a build system acting for it | A runnable bundle built from one commit. It names its own inputs: how it takes a seed and configuration, how assertions switch, what it writes, how it exits and stops. | [ARTIFACT-CONTRACT.md](ARTIFACT-CONTRACT.md) |
| **Wrapper** | lab-tools (this folder) | Adapts one artifact to labexp's queue: registration, seed and configuration delivery, capture, replay. | [labexp/INTERFACE.md](../INTERFACE.md) |

The artifact contract names no runner. A repo's only job is to be buildable
into an artifact of that shape. It is the builder's and the wrapper's job to
make that artifact run in the queue, not labexp's job to look inside a repo
and work out what it can do.

**Artifacts are built from these repos.** `labext build` (plan B11, B12)
builds one immutable bundle per commit from each repo's pushed `origin/main`.
The queue runs items inside those bundles (B13): a wrapper's `repo.artifact`
names the artifact. `repo.localPath`, a source checkout, remains for toy and
back-compat items.

## How a wrapper binds to an artifact

In `labexp.yaml`, set exactly one of these under `repo:` (a `backend: local`
item needs one; both is an error):

```yaml
repo:
  slug: object-store
  artifact: object-store          # the `name` in artifact.yaml
  # artifactStore: /abs/path      # optional; default $LABEXT_STORE or ~/.local/share/labext
  # localPath: /abs/checkout      # the alternative, for toy and back-compat items
```

When the daemon dispatches a run of an artifact-bound item, labexp:

1. reads the store's `current` pointer once and recomputes the bundle's tree
   digest (a mismatch is `infra_error`, fingerprint `infra/artifact_mismatch`,
   and nothing runs);
2. runs with the working directory set to the bundle joined with
   `command.workDir`. The bundle is read-only: `writableWorkspace` copies it
   as it does a checkout, and `{{.ArtifactDir}}` is still the run's own
   directory;
3. records `artifact_name`, `artifact_commit` and `artifact_digest` on the
   run (`runs` columns, `manifest.json`, `result.json`), and sets `git_commit`
   to the artifact commit. Quarantine probation and `rotation.perCommit` key
   on that commit.

If the store has no good bundle for the artifact yet, the turn is skipped (no
run is created) and an `artifact.unavailable` event is written on the repo,
at most every 10 minutes. `labexp replay <run>` runs the recorded commit's
bundle, rebuilding it first if `labext gc` collected it, and refuses to run if
the rebuilt digest is not the recorded one; `--current` uses the newest bundle.

## Layout

```text
labexp/labext/
├── README.md                 this file
├── ARTIFACT-CONTRACT.md      the generic artifact contract, v1
├── queue.yaml                which wrappers are in the queue, in cycle order (read by `labexp registry sync`)
├── template/                 copy this folder to add an artifact
│   ├── artifact.yaml
│   └── labexp.yaml
├── object-store/
│   ├── artifact.yaml         the artifact, in its own terms
│   └── labexp.yaml           the wrapper: labexp registration for its entrypoints
└── mini-gateway/
    ├── artifact.yaml
    └── labexp.yaml
```

There is one folder per artifact, and today one artifact per source repo.

## How a wrapper is structured

A wrapper folder has two files, one for each side.

**`artifact.yaml` describes the artifact and never mentions labexp.**
- Where the artifact comes from: source repo, ref, form.
- A build recipe (a stub today).
- One `entrypoints` entry per runnable harness, with:
  - its exact argv;
  - the environment variables and flags it takes its seed and configuration
    through, by the artifact's own names;
  - its assertions mode, its outputs and how it stops.

Its schema is the artifact contract's descriptor without the per-build
fields. The builder will add the commit, toolchain and digest and write the
result into the bundle as `artifact.json`. If a repo or another system later
ships bundles that carry their own descriptor, this file shrinks to the
`source` block.

**`labexp.yaml` is the queue registration.**
- It is a `labexp/v1` manifest with one experiment per wrapped entrypoint.
- It binds labexp's side to the names in `artifact.yaml`. For example,
  labexp's seed cursor (`{{.SeedBase}}`, `{{.SeedCount}}`) goes to
  object-store's `DST_SEED_BASE` and `DST_SEEDS`, and labexp's run directory
  (`{{.ArtifactDir}}`) goes to `DST_ARTIFACTS`.
- It adds what only the queue cares about: resource estimates and limits,
  chunk sizes, priority, and the capabilities labexp may rely on.

One **wrapper** in the brief's sense is one entrypoint in `artifact.yaml`
plus the experiment in `labexp.yaml` that binds it. The three seeded here:

| Wrapper | Artifact entrypoint | labexp item |
| --- | --- | --- |
| object-store DST put/get | `dst-e1-put-get` | `object-store/dst-e1-put-get` |
| object-store erasure property | `erasure-roundtrip` | `object-store/erasure-roundtrip` |
| mini-gateway loadgen conservation | `loadgen-conservation` | `mini-gateway/loadgen-conservation` |

## The labext builder

`labexp/cmd/labext` (package `labexp/internal/labext`) builds and stores
artifacts. It knows nothing about labexp's queue and the repos know nothing
about it: any repo with a Go module and an `artifact.yaml` here can be built.

```sh
labext build [--labext-dir DIR] [--store DIR] [--retry-failed] [--json] (--all | NAME...)
labext list [--json]
labext show NAME[@COMMIT] [--json]
labext rebuild NAME@COMMIT [--json]
labext gc [--keep N] [--keep-commit NAME@COMMIT ...] [--dry-run] [--json]
```

The store defaults to `~/.local/share/labext/` (`LABEXT_STORE`), the
definitions to `~/Software/lab-tools/labexp/labext` (`LABEXT_DIR`). Exit
codes: 0 ok, 1 runtime error, 2 usage, 3 blocked (a commit failed to build,
or another labext holds the store lock).

**Per artifact, `labext build`:**

1. Keeps a builder-owned bare clone at `<store>/clones/<name>.git` and
   fetches `source.ref` from `source.repo` into it. Only the pushed ref
   counts: it never looks at a working checkout.
2. Resolves the ref to a commit. If that commit has a bundle, it only moves
   the `current` pointer when needed. If it has a recorded failed build, it
   skips it unless `--retry-failed`.
3. Otherwise builds it: `git archive` into a scratch tree on the same
   filesystem, then `go build -o /dev/null ./...` and `go vet ./...` with
   `GOFLAGS=-mod=readonly` (`-o /dev/null` keeps a lone main package from
   writing its binary into the bundle), then the V3 check (every
   `testdata/seeds.txt` parses: `<int64> [note]` lines, `#` comments and
   blanks; the build fails naming `file:line`), then `artifact.json` (the
   definition plus `source.commit`, `built.{at,by,toolchain}` and `digest`),
   then the V12 check (it validates against the contract, agrees with
   `artifact.yaml`, and the digest verifies). The tree is made read-only and
   renamed into `<store>/artifacts/<name>/<commit>/`.
4. Appends a record (ok or failed, commit, duration, log path) to
   `<store>/artifacts/<name>/builds.jsonl` and keeps the log in
   `<store>/artifacts/<name>/logs/`. A failed commit gets no bundle and the
   pointer stays where it was.

The recipe for the `source` form is fixed in code. The `build:` block in
`artifact.yaml` is documentation and is not executed. Forms `binary` and
`image` are rejected as Stage 3 work.

**The store** (`<store>/artifacts/<name>/`):

| Path | What |
| --- | --- |
| `<commit>/` | the immutable bundle, read-only, with `artifact.json` |
| `current` | `{commit, digest, built_at}`, the newest good commit, replaced atomically |
| `builds.jsonl` | one line per build attempt |
| `logs/` | build logs |
| `descriptors/<commit>.json` | descriptor copy kept after GC so the bundle can be rebuilt |

`labext gc` keeps, per artifact, the newest `--keep` good commits (default
5), the current one and every `--keep-commit`, and deletes the other
bundles. `labext rebuild NAME@COMMIT` recreates a collected bundle from the
clone and checks it has the original digest (the build is deterministic).

The Go API for the queue (B13) is `store.Open(root)`, `Resolve(name)`,
`Lookup(name, commit)`, `List(name)`, `Rebuild(ctx, name, commit)` and
`labext.VerifyDigest(dir)`. `Resolve` and `Lookup` do not re-hash a bundle.

**Timer:** `labexp/systemd/labext-build.{service,timer}` run
`labext build --all` every 15 minutes. They are not installed. Install by
hand: copy both to `~/.config/systemd/user/`, build the binary to
`~/.local/bin/labext`, then `systemctl --user enable --now labext-build.timer`.

## How the queue consumes it

1. [`queue.yaml`](queue.yaml) lists the wrapper folders and items that belong
   in the queue, in cycle order.
2. `labexp registry sync` applies each listed `labexp.yaml` to labexp's
   registry. Changed items are updated. Items no longer listed are disabled,
   never deleted.
3. The daemon cycles the registry as the plan describes.
4. Each turn resolves the wrapper's artifact for the newest built commit and
   runs inside that immutable bundle (B13, built).

labexp never reads the source repositories for registration. It reads only
this folder.

**The sync replaces hand `labexp exp apply`.** Do not apply wrapper
manifests by hand any more: `exp apply` registers every experiment in a file,
listed or not, and writes `enabled` from the manifest, so it would undo the
sync's rules below.

## Registry sync and lint

```sh
labexp registry sync [--labext-dir DIR] [--dry-run] [--json]
labexp lint [--labext-dir DIR] [--strict] [--json] [MANIFEST...]
```

`DIR` defaults to `$LABEXT_DIR`, else `~/Software/lab-tools/labexp/labext`.

**`registry sync`** parses `queue.yaml` strictly (`apiVersion: labext/v1`,
`kind: Queue`, no unknown fields, no YAML anchors), loads each listed
wrapper's `labexp.yaml` with the same validation as `exp apply`, and writes
everything in one transaction. A bad file, or a listed item that is not in its
manifest, fails the whole sync with exit 1 and writes nothing.

| Case | What the sync does |
| --- | --- |
| Item listed, not registered | Registers it (`add`). |
| Item listed, spec changed | Updates it (`update`). The seed cursor never goes backward. |
| Item listed, nothing changed | Writes nothing (`unchanged`). |
| Item registered, not listed (any repo) | Sets `enabled=false` and `disabled_by=registry-sync` (`disable`). Rows, runs and history stay. |
| Item listed again after the sync disabled it | Re-enabled if its manifest says enabled (the default). |
| Item disabled by an operator | Stays disabled, whatever the manifest and queue say. Its spec still updates. |
| Manifest says `enabled: false` | Registered disabled with `disabled_by=registry-sync`; enabled once the manifest says so. |
| Quarantined or on probation (B5) | Quarantine columns are never read or written. |

`experiments.disabled_by` records who turned an item off: `operator`
(`labexp exp disable`, a manifest `enabled: false` applied by `exp apply`, or
any item that was disabled before the column existed), `registry-sync`, or
empty for an enabled item. `labexp exp enable` clears it and hands the item
back to the sync. `experiments.queue_position` is the item's 1-based position
in `queue.yaml` (null when not listed): the rotation scheduler orders cycles
by it.

`--dry-run` runs the same transaction and rolls it back, so the plan is exact.
A sync that changes something appends one `registry.synced` event with the
counts (added, updated, disabled, unchanged, repos_changed). A no-op sync
appends nothing, so the 15-minute timer leaves no trail while nothing moves.
Install the timer by hand (not installed today): copy
`labexp/systemd/labexp-registry-sync.{service,timer}` to
`~/.config/systemd/user/`, then
`systemctl --user enable --now labexp-registry-sync.timer`.

**`lint`** never opens the store. With no arguments it lints the whole labext
folder; with manifest arguments, just those (V10 then runs against an
`artifact.yaml` in the same folder, and V11 is skipped). Exit 0 when clean,
1 on errors; warnings fail only with `--strict`. It also prints each item's
conformance level, L0, L1 or L2 ([INTERFACE.md section 2](../INTERFACE.md#2-conformance-levels)).

| ID | Severity | Check |
| --- | --- | --- |
| V1 | error | The manifest parses and validates as `exp apply` would. |
| V2 | warning | `range`/`loop` without `seeded-sweep`/`property`; a seeded item without `replay-line`. |
| V4 | warning | `go test` argv without `-timeout`, or with one not below `resources.timeoutSec`. |
| V7 | error | A `LABEXP_*` key in `command.env` (also refused by `exp apply`). |
| V8 | error | A YAML anchor, alias or merge key in a manifest, `queue.yaml` or `artifact.yaml` (also refused by the parsers). |
| V10 | error | Each manifest experiment matches an entrypoint in its `artifact.yaml`: same argv apart from labexp-templated seed and diagnostics flags; seed mode (`range`=range, `loop`=single, `none`=none, `duration`=duration); parser reads the results format (`go-test-json`, `go-fuzz`, `custom-json` for `summary-json`, `exit-code` for `exit-code` or `pass-fail-lines`); assertions mode (and env or flag lists) equal; every env or flag the wrapper binds to `{{.Seed}}`, `{{.SeedBase}}`, `{{.SeedCount}}` or `{{.ArtifactDir}}` is the one the entrypoint declares, and a range or loop item binds all it needs. |
| V11 | error / warning | Every queue item exists in the manifest and in the artifact definition (error); a manifest experiment that is not listed is not registered (warning); a folder with an `artifact.yaml` that is not in the queue (warning). |

## Adding a new harness artifact

Adding a harness never touches labexp's core, and never teaches the repo
anything about labexp.

**A new harness in a repo that already has a folder:**
1. Add an `entrypoints` entry to `<repo>/artifact.yaml`, using the names the
   harness already accepts.
2. Add the matching experiment to `<repo>/labexp.yaml`.
3. Add the item to `queue.yaml`.

**A new repo:**
1. Copy `template/` to `labexp/labext/<artifact>/`.
2. Fill in `artifact.yaml` from the repo as it is. If the harness can't meet
   the [artifact contract](ARTIFACT-CONTRACT.md), for example it has no seed
   input, record the gap as an artifact-input requirement
   ([INTERFACE.md §10](../INTERFACE.md#10-what-the-repos-must-do-artifact-input-requirements)).
   The fix is a change to the harness in its own terms, landed in that repo's
   own flow.
3. Bind each entrypoint in `labexp.yaml`.
4. Add the wrapper to `queue.yaml`.

Keep the `STATUS` comment at the top of each file true.

## Why the bridge lives here and not in each repo

Nick raised two placements: a lab ext folder inside each repo, or a new lab
ext folder. This folder is the second one.

**Current ruling on its path (Nick, 2026-12-03):** the folder lives inside
the tool, at `labexp/labext/` in lab-tools, not as a top-level `labext/`
folder. That is the placement "for now" and may be revisited later.

| | `labexp/labext/` in lab-tools (chosen) | a lab ext folder in each repo |
| --- | --- | --- |
| Who knows labexp | lab-tools only | every repo carries labexp's format |
| A labexp format change | one commit here | a commit in every repo |
| "Update the queue" | edit one folder | edit N repos, then discover them |
| A repo without lab access | still wrappable | must adopt lab conventions first |
| Binding and harness change together | two commits, two repos | one commit |

The last row is the real cost. It is contained because the artifact contract
makes the harness publish its inputs, so a rename shows up as a contract
change, not a silent break.

**If a repo-side folder ever exists,** it may hold only what packages the
artifact in the contract's shape: a build script and the descriptor
(`artifact.json`). It still must not name labexp, carry a labexp manifest or
read `LABEXP_*` variables. The wrapper stays here.

## Status

| Piece | State |
| --- | --- |
| `ARTIFACT-CONTRACT.md` | written, v1, proposed |
| `object-store/labexp.yaml`, `mini-gateway/labexp.yaml` | **working definitions.** They parse with labexp from main (checked in a throwaway store, 2026-12-03). The live daemon holds an earlier revision of the same three items, without the `interface:` block and the `go test -timeout` flag. These files have not been applied to it. |
| `artifact.yaml` entrypoints | **working.** Each argv runs today from a source checkout. |
| `labext` builder and store | **working** (B11 source form, B12). Built and tested against throwaway repos and the two real repos. Not installed as a timer. |
| `artifact.yaml` `build` blocks | **documentation.** The recipe is fixed in code. |
| `repo.artifact` in the wrappers | **working** (B13). `object-store` and `mini-gateway` bind to their artifacts, not to the working checkouts in `~/Software/` (mini-gateway's was 12 commits behind `origin/main` on 2026-12-03). The wrappers are not applied to the live daemon, which still holds `repo.localPath` revisions. |
| `queue.yaml` | **working.** Read by `labexp registry sync` and `labexp lint` (B1). The timer is not installed. |
| `template/` | ready to copy. `template/labexp.yaml` shows `artifact` and `localPath` side by side, both commented: uncomment exactly one (a `local` item with neither is rejected at apply), then it parses with labexp from main. |
