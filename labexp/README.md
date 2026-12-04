# labexp

labexp runs repository experiments, stores their results and resource profiles
in SQLite, and exports metrics to the lab's OpenTelemetry Collector. Start with
a foreground run to check the experiment and its evidence before scheduling
larger campaigns.

## Getting started

From this directory:

```sh
CGO_ENABLED=0 go build -o .build/labexp ./cmd/labexp
LABEXP="$PWD/.build/labexp" bash examples/quickstart.sh
```

To use a persistent configuration:

```sh
GOBIN="$HOME/.local/bin" CGO_ENABLED=0 go install ./cmd/labexp
labexp init
labexp lint                     # check labext/ (queue.yaml, wrappers, artifact definitions)
labexp registry sync            # register the items listed in labext/queue.yaml
labexp exp list --json
labexp run --seed 42 object-store/erasure-roundtrip
labexp runs list --json
```

Repositories don't know about labexp. A repo is built into a runnable
artifact that follows the [artifact contract](labext/ARTIFACT-CONTRACT.md),
and a wrapper in [`labexp/labext/`](labext/README.md) registers its harnesses
here. [INTERFACE.md](INTERFACE.md) is the wrapper side: manifest fields, how
seeds, results and stop signals bind to an artifact, assertions, config
knobs and the capability registry.

Adjust the paths in the wrapper manifests before importing them if your
checkouts live elsewhere. The object-store wrapper contains a seeded erasure
property test and an E1 deterministic seed sweep. The mini-gateway wrapper
exercises its load generator's conservation test. For another project, copy
the `labexp/labext/template/` folder.

Use `labexp runs show` for the recorded result, `labexp runs logs` for output,
and `labexp replay` to repeat a recorded invocation. Each run preserves its
resolved manifest and result alongside the logs in its artifact directory.
Replay uses the recorded manifest, backend, duration, and seed selection for
new runs. **For an artifact-bound item (`repo.artifact`) replay is exact:** it
runs the bundle of the recorded artifact commit (`--at-commit`, the default),
rebuilding it with the labext store if it was collected, and refuses to run if
the rebuilt digest differs from the recorded one. `labexp replay --current`
runs the newest bundle instead. For a `repo.localPath` item, local execution
uses the current checkout and logs a warning when its HEAD is not the recorded
Git commit; compare revisions when reproducing results after a code change.
Runs from a database that predates manifest snapshots use the registered
manifest.

Every run records which labexp built it (`runs.labexp_version`, also in
`manifest.json` and `result.json`). `labexp version` prints the same value; it
is set by `make build`/`make install` (`-ldflags`), and a plain `go build`
falls back to the embedded VCS revision (`+dirty` when the tree had edits).
Runs of a `repo.localPath` item also record `git_dirty` and a digest of
`git status --porcelain`; the daemon refuses to run a dirty checkout
(`infra/dirty_checkout`), a foreground `labexp run` only warns.
Use `labexp query` with the examples in `agent_work/queries/` for read-only
reporting.

## Scheduling and metrics

Use `labexp queue plan` to inspect capacity and `labexp daemon` to service
queued work. The optional HTTP API listens on loopback. User service files are
in `systemd/`. The Collector port-forward service provides a loopback
OTLP/HTTP endpoint for the daemon.

For Kubernetes Job prerequisites and cluster provisioning, see
[platform/labexp](../platform/labexp/README.md).
Grafana's **Lab / Experiments Overview** shows queue and scheduler state.
**Lab / Experiment Detail & Soak** filters by repo and experiment. See the
[observability setup](../platform/observability/README.md) for dashboard
provisioning and a Prometheus verification query.

To install the daemon after installing the binary, run these commands from
the module directory. The supplied units use the lab kubeconfig and expect
the Collector service in the observability namespace.

```sh
install -Dm644 systemd/labexp-daemon.service ~/.config/systemd/user/labexp-daemon.service
install -Dm644 systemd/otel-collector-port-forward.service ~/.config/systemd/user/otel-collector-port-forward.service
systemctl --user daemon-reload
systemctl --user enable --now otel-collector-port-forward.service labexp-daemon.service
curl -fsS http://127.0.0.1:8090/healthz
```

For foreground metrics, pass `--otlp-url http://127.0.0.1:4318/v1/metrics`
to `labexp run`. Set `LABEXP_CSV_DIR` to keep local CSV segments as well.
To inspect resource profiles and failure counts, run the saved SQLite query.

```sh
labexp query --json -- "$(cat agent_work/queries/sqlite-profiles-and-failures.sql)"
```

## Rotation (explicit cycles)

An experiment with `rotation: {enabled: true}` is a member of the daemon's cycle
(field reference: `INTERFACE.md` §3.2). A cycle gives every member `weight` turns in
(repo, experiment) order; when every member has had its turns (or was skipped, or is
quarantined) the cycle number increments and the loop continues forever. A turn is the next
seed chunk, one time box, or one run. `perCommit` / `minIntervalSec` skip a seedless item
whose commit is unchanged. A slow member delays only the cycle boundary. A member that fails
simply completes its turn; B5 quarantine removes it from the cycle.

```sh
labexp daemon --rotation-order round-robin            # default
labexp daemon --rotation-order shuffle --rotation-seed 42   # permutation per cycle from H(seed, cycle)
labexp query --json -- "SELECT ts, event_type, payload_json FROM events WHERE event_type LIKE 'rotation.%'"
```

`queue_items` and `runs` carry `cycle` and `cycle_position`; the state is in `rotation_state`
and survives a restart. `labexp_rotation_cycle` is the OTel gauge. Items with
`continuous.enabled` keep the old per-item refill; setting both is rejected.

## Quarantine and probation

An item that keeps failing leaves the rotation without being disabled. The
quarantine state is separate from `enabled`, which keeps meaning "the operator
switched it on". `exp apply`, `exp enable` and `exp disable` never change it.

- **Trip.** Look at the last 3 terminal runs of one item since its last
  transition. The item is quarantined when they are all `failed` with the same
  non-empty fingerprint (reason `fingerprint`), all `infra_error` (reason
  `infra`) or all `incomplete` (reason `timeout`). `canceled` runs neither
  count nor break a streak, and a `passed` run resets it.
- **Effect.** Refill creates no new queue items for the item. Its queued but
  not started items are canceled, running work finishes and an active campaign
  on it is paused. Every other item keeps being refilled.
- **Automatic probation.** The item gets one turn when its code commit differs
  from the commit of the run that tripped it, or when the cool-off has elapsed
  (6 h after the first quarantine, doubling per consecutive re-quarantine, up
  to 48 h). A pass returns it to `none` and resets the count. The same failure
  re-quarantines it (count + 1). A different failure starts a fresh streak.
- **Operator commands.** `labexp exp quarantine list [--json]` shows items that
  are quarantined or on probation. `labexp exp release <repo/slug>` clears the
  state and records the actor in an `item.released` event. `labexp exp
  quarantine <repo/slug> --reason TEXT` quarantines by hand. A manual
  quarantine has no automatic probation; only `exp release` ends it. Release
  and manual quarantine exit with code 3 on a state conflict.
- **Ending a quarantine.** Only `exp release` or a probation pass ends one.
  After a trip, `campaign resume` works without `exp enable` (the item stays
  enabled), but the item gets no turns until it is released or on probation.
  A campaign paused by a trip stays paused after release, so run `campaign
  resume` after the item is back.
- **Records.** Events `item.quarantined`, `item.probation_started`,
  `item.released` and `item.requarantined` (reason, fingerprint, run ids).
  The OTel gauge `labexp_item_quarantined{repo,experiment}` is 1 while an item
  is quarantined or on probation. `labexp_queue_depth{state="paused_failures"}`
  counts items in the quarantined state.

## Kubernetes scenarios

Scenarios create a private namespace for each run and remove it during
teardown. labexp names a stop file for timed canary and load drivers in
`LABEXP_STOP_FILE`. The wrapper's driver command passes that path to the
driver's own stop input ([INTERFACE.md §4.8](INTERFACE.md)). When the file
appears, the driver flushes results and exits before the shutdown grace
period expires. Timed driver images need `/bin/sh` and
`sleep`. The live lab verified this contract for both drivers.
