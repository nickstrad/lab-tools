# Runnable artifact contract, v1

This is the contract a **runnable artifact** follows. It is written for
whoever builds an artifact from a repository: the repo's own build, or a
separate build system.

The contract is about the artifact only. It names no runner, no queue and no
lab tool, and an artifact that follows it must not either. Whatever runs the
artifact adapts to it from the outside, through a wrapper the runner's owner
writes (in this lab: [README.md](README.md)).

- **Status:** contract version **1**, 2026-12-03. Proposed with the plan it
  belongs to; nothing is approved yet.
- **Where it came from:** what object-store and mini-gateway harnesses
  already do (§11). Neither repo needs a change to be wrapped under it.
- **Words:**
  - **artifact:** an immutable bundle built from one commit of one source
    repository.
  - **entrypoint:** one runnable harness inside the artifact.
  - **runner:** whatever executes an entrypoint. This contract doesn't care
    which.
  - **input:** a value the runner hands an entrypoint: a seed, a
    configuration value, a path.

## 1. The rule that keeps both sides apart

**The artifact names its own inputs. The runner binds to those names.**

An entrypoint takes each input through an environment variable or a flag
that the artifact chooses and publishes in its descriptor (§2). The runner
never requires a particular name, and the artifact never reads a name that
belongs to a runner.

Two other designs were considered and not chosen:

- **Fixed neutral names** (`RUN_SEED_BASE` and so on). Every existing harness
  would have to change to read them. Both repos already have their own
  working names (`DST_SEED_BASE`, `DST_SEEDS`, `-seed`, `DST_ARTIFACTS`,
  `RUN_DIR`, `SWEEP_SEEDS`).
- **A run-spec file** the runner writes and the entrypoint parses. `go test`
  harnesses and shell scripts would each need a parser, and today's harnesses
  have none.

Publishing the names costs the repos nothing, because they already behave
this way.

## 2. The bundle

An artifact is a directory, or a container image for entrypoints that run in
a cluster. It contains:

- **`artifact.json`** at the root: the descriptor below.
- **Everything its entrypoints need** that the descriptor doesn't list under
  `needs`: binaries or source, test data, pinned-seed files, fixtures.

Rules:

- **Immutable.** Nothing writes into the bundle after it is built. Run-time
  output goes where the inputs in §6 point.
- **One commit.** The bundle is built from exactly one commit of the source
  repository, with no uncommitted changes. Its identity is `name` plus
  `source.commit`. The `digest` proves the bytes.
- **Forms:**

  | `form` | The bundle holds | The runner's host supplies |
  | --- | --- | --- |
  | `source` | the repository tree at the commit | the toolchain named in `needs` (for example Go) |
  | `binary` | compiled executables and their data | nothing but the OS |
  | `image` | an OCI image, referenced by digest | a container runtime |

### Descriptor

```json
{
  "contract": 1,
  "name": "example",
  "form": "source",
  "source": {"repo": "https://example.invalid/example.git", "ref": "main", "commit": "<40 hex>"},
  "built": {"at": "2026-12-03T21:00:00Z", "by": "<builder id>", "toolchain": "go1.26.8"},
  "digest": "sha256:<hex of the bundle tree>",
  "entrypoints": [
    {
      "name": "dst-scenario",
      "argv": ["go", "test", "./test/e2e", "-run=^TestScenario$", "-count=1", "-json"],
      "workdir": ".",
      "needs": {"toolchain": "go", "network": false, "services": []},
      "seed": {
        "mode": "range",
        "base": {"env": "DST_SEED_BASE"},
        "count": {"env": "DST_SEEDS"},
        "single": {"flag": "-seed"}
      },
      "config": [
        {"name": "regions", "env": "E2E_REGIONS", "values": ["3", "5"], "default": "3"}
      ],
      "assertions": {"mode": "always"},
      "outputs": {
        "results": "go-test-json",
        "diagnostics": {"env": "DST_ARTIFACTS"},
        "summary": null
      },
      "stop": {"mode": "self"},
      "practices": ["replay-line", "pinned-seeds", "determinism-check"]
    }
  ]
}
```

An input binding is always one of `{"env": "NAME"}`, `{"flag": "-name"}`
(rendered as `-name=<value>`) or `{"arg": true}` (a bare positional value).

### Digest

`digest` is `sha256:` followed by the hex sha256 of a canonical listing of
the bundle tree. The algorithm is fixed, so any tool can recompute it:

1. Walk the tree without following symlinks. Skip the root `artifact.json`
   and directories (a directory exists through the files under it; empty
   directories do not count).
2. Make one line per entry, newline-terminated:
   - regular file: `file <mode> <sha256 of contents, hex> <path>`
   - symlink: `symlink <target> <path>`

   `<path>` is the slash-separated path relative to the bundle root.
   `<path>` and `<target>` are written with Go's `strconv.Quote`.
   `<mode>` is the permission bits with every write bit cleared, as four
   octal digits (`0444`, `0555`), so a read-only bundle and a fresh
   extraction digest the same.
3. Sort the lines by path (byte order) and hash their concatenation.

Any other file type (device, socket, pipe) makes a bundle invalid. The
reference implementation is `labexp/internal/labext/digest.go`
(`TreeDigest`, `VerifyDigest`).

For `source` form the builder exports the tree with `git archive`, which
carries exactly two file modes. Extraction normalises them to `0644` and
`0755`. The builder checks that its build and vet steps leave the tree
unchanged before it takes the digest.

## 3. Entrypoints

- **Exact argv.** `argv` runs as written, from `workdir` (relative to the
  bundle root). It must not need a shell around it.
- **Self-contained.** An entrypoint doesn't depend on another entrypoint
  having run, on the network, on Docker or on sudo, unless `needs` says so.
- **No hidden inputs.** Anything that changes behaviour is in `seed`,
  `config` or `assertions`. An entrypoint doesn't read ambient state such as
  the wall clock or a global random source in its test logic.
- **Test seams stay private.** Switches that exist only for the repo's own
  tests (mini-gateway's `SWEEP_GO`, `FUZZ_GO`) aren't inputs and don't go in
  the descriptor.

## 4. Seed and configuration

### Seed

| `seed.mode` | The runner hands over | Typical binding |
| --- | --- | --- |
| `range` | a first seed and a count; the entrypoint runs each seed in the range | `DST_SEED_BASE` and `DST_SEEDS` |
| `single` | one seed per process | `-seed=N`, `-rapid.seed=N` |
| `duration` | a time box instead of seeds | `-fuzztime=…`, `SOAK_MINUTES` |
| `none` | nothing | — |

- Every source of randomness in the entrypoint derives from the seed.
- **Determinism:** the same seed, the same configuration and the same commit
  give the same result.
- A `range` entrypoint should also accept one seed on its own
  (`seed.single`), so one failing seed can be rerun.

### Configuration

- Each `config` entry is a setting the entrypoint already accepts, with its
  legal `values` (or a numeric `range: {min, max, step}`) and its `default`.
- Every combination of declared values must be valid.
- A configuration value never changes what a seed means.
- The entrypoint validates what it receives and exits 2 on a bad value (§7).

## 5. Assertions

The descriptor says how assertions are switched, so a runner can turn them on
and record that it did.

| `assertions.mode` | Meaning |
| --- | --- |
| `always` | No switch exists. Assertions are always on. |
| `env` | `{"on": {"NAME": "1"}, "off": {"NAME": "0"}}` |
| `flag` | `{"on": ["-assert"], "off": []}` |
| `tag` | A build-time switch. A `binary` or `image` artifact then ships one entrypoint per setting. |
| `none` | This entrypoint runs with assertions off (a performance entrypoint). |

Assertions are on by default. An assertions-off run is a separate entrypoint,
never a toggle on the same one.

## 6. Output

- **stdout and stderr.** Results and failure text go here, unfiltered. Don't
  swallow panics, and don't set `GOTRACEBACK=none`.
- **Results format** (`outputs.results`), one of:

  | Format | Meaning |
  | --- | --- |
  | `go-test-json` | a `go test -json` event stream on stdout |
  | `go-fuzz` | `go test -fuzz` output, including the failing-input path |
  | `summary-json` | the summary file below |
  | `pass-fail-lines` | output lines that start `PASS` or `FAIL` |
  | `exit-code` | only the exit status (§7) |

- **Summary file** (`outputs.summary`, optional). The entrypoint takes a
  path through the input it names and writes JSON there:

  ```json
  {"passed": 0, "failed": 0, "skipped": 0,
   "seeds_passed": 0, "seeds_failed": 0, "seeds_skipped": 0,
   "failure_fingerprint": "", "replay_cmd": "", "metrics": {"name": 1.0}}
  ```

- **Diagnostics directory** (`outputs.diagnostics`). The entrypoint takes a
  directory path through the input it names and writes diagnostic files
  there. Write big files only on failure. **Never write into the bundle.**
  An entrypoint that must write next to its sources, such as Go fuzzing
  writing `testdata/fuzz`, lists those paths under `outputs.treeWrites` so
  the runner can run it in a scratch copy and keep them.
- **Reproduction lines** (`practices: ["replay-line"]`). On every failure,
  print one line per failing seed:

  ```text
  REPLAY: <command that reruns exactly this failure>
  ```

- **Pin lines** (`practices: ["pinned-seeds"]`). Regression seeds live in a
  file in the bundle, run before the swept range on every run. On failure,
  also print the line that would pin the seed:

  ```text
  PIN: echo '<seed> <TestName>' >> testdata/seeds.txt
  ```

  Pinning is a reviewed commit in the source repository. The next artifact
  built from that repository carries the pin.
- **Determinism self-check** (`practices: ["determinism-check"]`). The
  entrypoint runs each seed twice and fails on a digest mismatch.

## 7. Exit status

| Exit | Meaning |
| --- | --- |
| `0` | green |
| `1` | a check failed, including "nothing ran" |
| `2` | usage or setup error: a bad input value, a missing dependency |

A crash exits however the runtime exits. It must leave the runtime's default
crash output (panic message or signal, stacks) and any `REPLAY:`/`PIN:` lines
already printed.

## 8. Stopping

| `stop.mode` | Meaning |
| --- | --- |
| `self` | The entrypoint ends by itself: it finishes its seeds, or its time box (`seed.mode: duration`). |
| `file` | `{"mode": "file", "path": {"env": "NAME"}}`. When the named file appears, flush results and exit 0 inside the grace period the runner gives. |

- **Timeouts.** Give long entrypoints their own timeout that prints stacks
  (for Go: `-timeout`), and document it in `argv`. A runner's hard limit
  kills without a stack.
- **Signals.** On SIGTERM, stop promptly. A runner may send SIGQUIT before
  SIGKILL to collect stacks; don't block it.

## 9. What an artifact must not do

- Read a variable, file or path that belongs to a particular runner.
- Carry a runner's configuration, manifest or registration.
- Print lines in a runner's private format.
- Write into its own bundle.
- Carry secrets. Descriptors are copied into run records.

## 10. Versioning

- `contract: 1` in the descriptor names this version.
- Within version 1, changes are additive: new optional descriptor fields, new
  results formats, new practices.
- Removing or tightening anything needs version 2 and a migration note here.

## 11. Where this came from

- **object-store**, `internal/sim/simtest/{seeds,determinism}.go`: `-seed`,
  `DST_SEED`, `DST_SEED_BASE`, `DST_SEEDS`, pinned `testdata/seeds.txt`,
  double-run digests, `REPLAY:`/`PIN:` lines, `DST_ARTIFACTS` event logs.
  `internal/erasure` `TestPropRoundTrip` takes `-rapid.seed`.
- **mini-gateway**, the adapted `internal/sim/simtest` (the same lines and
  variables), and `scripts/*.sh`: configuration by environment variable with
  validated defaults, `RUN_DIR` for output, exit status 0/1/2.
- **Check, 2026-12-03:** a search of both working trees for `labexp`,
  `LABEXP` and `lab-tools` finds nothing. Both repos already satisfy §9.

## 12. Changelog

- **v1 (2026-12-04):** the tree digest algorithm is now specified in §2.
- **v1 (2026-12-03):** first definition. It replaces the repo-facing half of
  `labexp/INTERFACE.md` v1 as first landed, which asked repos to carry a
  `.labexp.yaml` and to read `LABEXP_*` variables.
