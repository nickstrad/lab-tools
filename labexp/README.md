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
labexp exp apply labext/object-store/labexp.yaml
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
new runs. Local execution uses the current checkout. Compare its revision with
the recorded Git commit when reproducing results after a code change. Runs
from a database that predates manifest snapshots use the registered manifest.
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

## Kubernetes scenarios

Scenarios create a private namespace for each run and remove it during
teardown. labexp names a stop file for timed canary and load drivers in
`LABEXP_STOP_FILE`. The wrapper's driver command passes that path to the
driver's own stop input ([INTERFACE.md §4.8](INTERFACE.md)). When the file
appears, the driver flushes results and exits before the shutdown grace
period expires. Timed driver images need `/bin/sh` and
`sleep`. The live lab verified this contract for both drivers.
