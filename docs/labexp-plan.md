# `labexp` — Continuous Experiment Runner Plan for `nickstradlab`

> **Status:** Approved (2026-12-03) — ready for multi-agent implementation.
> **Target module:** `github.com/nickstrad/lab-tools/labexp` (Go 1.26, `CGO_ENABLED=0`, following [GO-CODING-APPROACH.md](../GO-CODING-APPROACH.md)).

---

## 1. Executive Summary & Design Goals

`labexp` is a Go CLI + continuous background scheduler/daemon for `nickstradlab` (6 physical cores / 12 logical CPUs, 12 GiB RAM, ~73 GiB free disk, single-node k3s) that turns idle and scheduled box capacity into an **always-on verification and stability lab** across your repositories (`object-store`, `mini-gateway`, `mansio`, and any future systems).

### What it solves
1. **Unified runner for all experiment classes** — DST seed sweeps, property tests (Rapid/model tests), native Go fuzzing, race suites, benchmarks, arbitrary scripts, and *Release It!*-style long-running soak/chaos scenarios.
2. **Continuous seeded loops & queues** — Sweep seeds up to a target `N` (or indefinitely when headroom exists) with durable cursor tracking in SQLite, automatic chunk sizing, deduplicated coverage accounting, and one-command deterministic `replay`.
3. **Resource-aware batching** — Records actual runtime, CPU time, peak RSS, disk growth, and OOM events in SQLite per `(repo, experiment)` to build rolling cost profiles (`P90` runtime, `P95` RSS, `ms/seed`) that automatically size seed chunks and bin-pack concurrent runs inside safe host budgets.
4. **Native observability into your live stack** — Instruments runs and scheduler state through the **OpenTelemetry Go SDK → existing in-cluster OTel Collector (`otel-collector`) → Prometheus (`lab-prometheus`) → Grafana** with two always-on provisioned dashboards.
5. **Pluggable execution (`local` + `k3s`)** — Fast host execution (with `systemd-run --user --scope` cgroup caps) for pure-Go DST/property/fuzz inner loops, and **k3s Jobs / Scenario topologies** for containerized isolation, ephemeral dependencies (e.g., Postgres 17 for `mini-gateway`), and multi-pod *Release It!* soak/fault tests.
6. **Zero-code extensibility** — Adding a new repository (`mansio`, `strata`, etc.) or new harness is a declarative manifest file; `labexp` never imports project internals or replaces native test frameworks.

---

## 2. How This Fits Into Existing `lab-tools` Infrastructure

`labexp` builds directly on what is already deployed and proven on `nickstradlab` ([STATE.md](../STATE.md), [platform/observability/README.md](../platform/observability/README.md)):

| Existing Component | Live State on `nickstradlab` | How `labexp` Integrates |
| --- | --- | --- |
| **OTel Collector** | `observability/otel-collector` (`ClusterIP`, OTLP gRPC `4317`, HTTP `4318`) | K3s Job runners send directly to `http://otel-collector.observability.svc:4318`. Host `labexp daemon` sends via a loopback-only `kubectl port-forward` user unit (`127.0.0.1:4318`, preserving the zero-host-port Collector policy). |
| **Prometheus** | `observability/lab-prometheus` (15 GiB Retain PVC, 30d/10 GB TSDB) | Receives `labexp_*` cumulative counters, histograms, and gauges via Collector `prometheus_remote_write`. |
| **Grafana** | `grafana/grafana` (Tailscale HTTPS, datasource UID `lab-prometheus`) | Two new dashboards added under `platform/observability/grafana/` and provisioned via existing `platform/observability/apply.sh grafana`. |
| **Host Metrics** | `observability/otel-host-agent` (`job="lab-host"`) | Overlays directly on `labexp` Grafana dashboards so you can correlate experiment bursts against real host CPU/RAM/disk. |
| **SQLite Pattern** | `sstate` (`modernc.org/sqlite`, WAL, append-only `events`, read-only `query`) | `labexp` reuses the exact same pure-Go SQLite architecture and `query` UX. |
| **R2 Backups** | `artifact-backup` (`~/.local/bin/artifact-backup`) | Optional hook in `labexp gc` / failure handler to archive unique failure bundles to R2 before local retention pruning. |
| **Platform Plan** | [home-lab-platform-plan.md](home-lab-platform-plan.md), [home-lab-platform-chunks.md](home-lab-platform-chunks.md) | `labexp` supersedes the shell-script `c12-campaign-runner` and `c20-workload-scheduler` chunks as the single canonical runner, preserving the `campaigns/v1` evidence contract and conservative host budgets. |

---

## 3. Architecture Overview

```mermaid
flowchart LR
  subgraph Control["labexp (Go CLI + Daemon)"]
    CLI["CLI / Optional Local HTTP API\n(127.0.0.1:8090)"]
    SVC["Core Service & Scheduler\n(Batcher, Bin-Packer, Guardrails)"]
    DB[("SQLite WAL\n~/.local/share/labexp/labexp.db\n(repos, exps, queue, runs,\nresources, profiles, events)")]
    OTEL["OTel Go SDK\n(Cumulative Metrics Exporter)"]
  end

  subgraph Runners["Pluggable Runner Backends"]
    LOCAL["Local Runner\n(argv + systemd-run cgroups\n+ rusage/procfs sampler)"]
    K8S["K3s Job Runner\n(batch/v1 Job + Retain PVC\n+ Pod/Resource Watcher)"]
    SOAK["Release-It! Scenario Runner\n(SUT + Canary + Loadgen\n+ Timed Fault Injector)"]
  end

  subgraph Obs["Existing k3s Observability Stack"]
    COL["otel-collector\n(4318 HTTP / 4317 gRPC)"]
    PROM["lab-prometheus\n(TSDB)"]
    GRAF["Grafana\n(Experiments + Soak Dashboards)"]
  end

  CLI --> SVC
  SVC <--> DB
  SVC --> LOCAL
  SVC --> K8S
  SVC --> SOAK
  SVC --> OTEL
  K8S -. "SUT / harness OTLP" .-> COL
  SOAK -. "SUT / canary OTLP" .-> COL
  OTEL -- "OTLP/HTTP (127.0.0.1:4318 PF)" --> COL
  COL -- "prometheus_remote_write" --> PROM
  PROM --> GRAF
```

### Package Layout (Strict [GO-CODING-APPROACH.md](../GO-CODING-APPROACH.md) Compliance)

```text
labexp/
├── go.mod                          # module github.com/nickstrad/lab-tools/labexp (Go 1.26, CGO_ENABLED=0)
├── README.md
├── cmd/labexp/main.go              # edge wiring: env, signals, flags, exit codes
├── internal/
│   ├── domain/                     # pure immutable value types, validation, state machines, budget math
│   ├── config/                     # manifest parser (YAML via yaml.v3 + canonical JSON)
│   ├── engine/                     # service layer: repo/exp registry, campaign expansion, scheduler, batcher, gc
│   ├── store/                      # SQLite implementation (modernc.org/sqlite), migrations, read-only query
│   ├── runner/                     # Runner interface + output parsers (go-test-json, replay extractor, summary)
│   │   ├── local/                  # host exec + optional systemd-run cgroups + rusage/procfs resource sampler
│   │   ├── k8s/                    # lightweight k3s Job runner + PVC evidence collector + pod/OOM inspector
│   │   └── scenario/               # Release-It! multi-phase orchestrator (setup, load/canary, faults, verify, teardown)
│   ├── telemetry/                  # OTel Go SDK MeterProvider, cumulative metrics, flush + daemon heartbeat
│   ├── hostguard/                  # Linux /proc/loadavg, /proc/meminfo, statfs headroom checks
│   ├── cli/                        # flag.FlagSet subcommands, table & --json renderers
│   └── httpapi/                    # optional loopback-only read/control JSON HTTP API
├── manifests/                      # starter repo/experiment manifests (object-store, mini-gateway, mansio)
├── systemd/                        # labexp-daemon.service + otel-collector-port-forward.service
└── examples/                       # tested quickstart & saved read-only SQL queries (like sstate)
```

**External dependency budget (minimal, justified, layer-isolated):**
- `modernc.org/sqlite` — pure-Go SQLite (`internal/store`), identical to `sstate`.
- `go.opentelemetry.io/otel` + `sdk/metric` + `exporters/otlp/otlpmetric/otlpmetrichttp` — official OTel SDK (`internal/telemetry`), identical to `platform/observability/heartbeat`.
- `gopkg.in/yaml.v3` — human-friendly experiment manifests (`internal/config`); canonical internal representation stays JSON.
- **K8s client choice (approved):** Lightweight `internal/runner/k8s` adapter using validated JSON manifests + `k3s kubectl` (or minimal `net/http` K8s REST client) — no `k8s.io/client-go` dependency.

---

## 4. Local vs. Kubernetes (k3s) Execution Strategy

Both local and k3s backends sit behind one `Runner` interface, each used where it is strongest:

| Dimension | `local` Runner (Host Process / `systemd-run --scope`) | `k8s` Runner (k3s `batch/v1` Job) | `k8s-scenario` Runner (*Release It!* Soak/Chaos) |
| --- | --- | --- | --- |
| **Best for** | Rapid DST seed sweeps, Rapid property tests, Go fuzzing, race checks, standalone scripts on local repos | Containerized immutable-digest sweeps, tests needing ephemeral services (Postgres 17 for `mini-gateway` Tier R, S3/MinIO for `mansio`), strong isolation | Long-running (hours/days) stability & chaos tests: multi-node `object-store`, `mini-gateway` + PG17, `mansio` + object store |
| **Iteration speed** | Instant (`git fetch` + local worktree/build cache) | Slower (immutable runner image build/import) | Deliberate (pinned runtime + canary + loadgen images) |
| **Isolation & limits** | `systemd-run --user --scope` cgroup v2 (`MemoryMax`, `CPUQuota`) + `GOMAXPROCS` | Native k8s `requests`/`limits`, `ResourceQuota`, `LimitRange`, `NetworkPolicy`, `backoffLimit: 0` | Dedicated experiment namespace, `ResourceQuota`, non-preempting priority class |
| **Resource measurement** | `syscall.Rusage` + `/proc/<pid>/status` (`VmHWM`) + cgroup v2 `memory.peak`/`cpu.stat` | Pod status/OOMKilled reason + container metrics via Prometheus/kubelet + wrapper `rusage` | Continuous Prometheus queries (memory slope, goroutines, latency p99, error budget) + canary ledger |
| **OTLP telemetry** | `labexp daemon` emits run metrics via `127.0.0.1:4318` port-forward | Runner emits directly to `http://otel-collector.observability.svc:4318` | Both SUT pods AND `labexp` emit to `otel-collector.observability.svc:4318` |

---

## 5. Declarative Experiment Spec & Extensibility Contract

To add a new repo or experiment, drop a manifest in `~/.config/labexp/repos/<repo>.yaml` (or `.labexp.yaml` inside the repo) and run `labexp exp apply <file>`.

> **Superseded 2026-12-03.** Neither location was built, and the in-repo `.labexp.yaml` is withdrawn. Repos carry no labexp file. Registrations are the wrappers in [`labexp/labext/`](../labexp/labext/README.md), and the starter manifests moved there from `labexp/manifests/`.

### Example Manifest (covering DST, Property, Fuzz, Soak, and *Release It!*)

```yaml
apiVersion: labexp/v1
repo:
  slug: object-store
  gitUrl: https://github.com/nickstrad/object-store
  localPath: /home/nick/Software/object-store
  defaultRef: main

experiments:
  # 1. Seed-range DST sweep (preserves multi-seed aggregate invariants like E7)
  - slug: dst-e1-put-get
    kind: dst
    backend: local # or "k8s"
    seedMode: range # passes SeedBase + SeedCount to native harness
    defaultChunkSize: 10
    minChunkSize: 1
    maxChunkSize: 200
    targetDurationSec: 240 # auto-batcher tunes chunk size toward ~4m runs
    command:
      argv:
        [
          "go",
          "test",
          "./test/e2e",
          "-run",
          "^TestE1MultiRegionPutGetS$",
          "-count=1",
          "-p",
          "1",
          "-parallel",
          "1",
          "-timeout",
          "15m",
          "-json",
        ]
      env:
        E2E_FULL_SEEDS: "1"
        DST_SEED_BASE: "{{.SeedBase}}"
        DST_SEEDS: "{{.SeedCount}}"
        DST_ARTIFACTS: "{{.ArtifactDir}}/eventlogs"
        GOMAXPROCS: "1"
      parser: go-test-json # extracts pass/fail/skip seed subtests + REPLAY lines
    resources:
      estCpuMillis: 1000
      estMemoryMb: 512
      maxMemoryMb: 1536
      timeoutSec: 900
      exclusive: false
    continuous:
      enabled: true
      priority: 50
      targetSeeds: 50000 # loop until 50k seeds covered (0 = forever)

  # 2. Single-seed looped CLI harness (e.g., objsim, mgsim, or future single-seed tools)
  - slug: objsim-toy-chaos
    kind: dst
    backend: local
    seedMode: loop # labexp loops seed = SeedBase .. SeedBase+SeedCount-1
    defaultChunkSize: 25
    command:
      argv: ["objsim", "-scenario", "toy-chaos-100", "-seed", "{{.Seed}}"]
      parser: exit-code
    resources:
      estCpuMillis: 500
      estMemoryMb: 128
      maxMemoryMb: 512
      timeoutSec: 300

  # 3. Property test (Rapid)
  - slug: prop-erasure-roundtrip
    kind: property
    backend: local
    seedMode: loop
    defaultChunkSize: 5
    command:
      argv:
        [
          "go",
          "test",
          "./internal/erasure",
          "-run",
          "^TestPropRoundTrip$",
          "-rapid.checks=1000",
          "-rapid.seed={{.Seed}}",
          "-count=1",
          "-p",
          "1",
          "-json",
        ]
      env:
        GOMAXPROCS: "1"
      parser: go-test-json
    resources:
      estCpuMillis: 1000
      estMemoryMb: 384
      maxMemoryMb: 1024
      timeoutSec: 600

  # 4. Native Go Fuzzing (time-boxed, exports crashers + bounded corpus)
  - slug: fuzz-erasure-gf256
    kind: fuzz
    backend: local
    seedMode: duration
    command:
      argv:
        [
          "go",
          "test",
          "./internal/erasure",
          "-run",
          "^$",
          "-fuzz",
          "^FuzzGF256$",
          "-fuzztime={{.Duration}}",
          "-fuzzminimizetime=5s",
          "-parallel=1",
          "-p",
          "1",
        ]
      env:
        GOMAXPROCS: "1"
      writableWorkspace: true
      exportPaths: ["internal/erasure/testdata/fuzz"]
      parser: go-fuzz
    resources:
      estCpuMillis: 1000
      estMemoryMb: 768
      maxMemoryMb: 1536
      timeoutSec: 600

  # 5. Release-It! Long-Run Soak + Fault Injection Scenario (k3s)
  - slug: release-it-soak-pod-kill
    kind: release-it
    backend: k8s-scenario
    seedMode: duration
    targetDurationSec: 21600
    resources:
      estCpuMillis: 2000
      estMemoryMb: 3072
      maxMemoryMb: 3072
      timeoutSec: 28800
      exclusive: true
    scenario:
      namespace: exp-object-store-soak
      setup:
        kustomizeRef: /home/nick/Software/lab-tools/apps/object-store/soak
        waitReadyTimeoutSec: 180
      drivers:
        - name: loadgen
          image: ghcr.io/nickstrad/object-store-load@sha256:...
          argv: ["objload", "--duration=6h", "--rate=20", "--seed={{.Seed}}"]
        - name: canary
          image: ghcr.io/nickstrad/object-store-canary@sha256:...
          argv: ["objcanary", "--interval=10s", "--ledger=/results/canary.db"]
      faults:
        - at: "30m"
          action: k8s-pod-delete
          selector: "app=objnode,region=b"
        - at: "2h"
          action: k8s-netpol-isolate
          selector: "app=objnode,region=c"
          duration: "5m"
        - at: "4h"
          action: k8s-pod-delete
          selector: "app=objnode,region=a"
      assertions:
        - name: canary-zero-corruption
          type: driver-exit-zero
          driver: canary
        - name: no-unbounded-memory-growth
          type: promql
          query: 'deriv(container_memory_working_set_bytes{namespace="exp-object-store-soak"}[2h]) < 1048576'
        - name: recovery-latency-slo
          type: promql
          query: 'max_over_time(labexp_canary_errors_total{experiment="release-it-soak-pod-kill"}[6h]) == 0'
      teardown: on-success
```

### Extensibility Guarantees
- **No shell concatenation:** Commands are strict `argv` arrays with validated template variables (`{{.Seed}}`, `{{.SeedBase}}`, `{{.SeedCount}}`, `{{.Duration}}`, `{{.ArtifactDir}}`, `{{.WorkDir}}`).
- **Pluggable output parsers:** `exit-code`, `go-test-json`, `go-fuzz`, `csv-assert`, and `custom-json` (any language/harness can emit a JSON summary file at `$LABEXP_SUMMARY_PATH` with `{passed, failed, skipped, metrics, replay_cmd}`).
- **Adding `mansio` or future repos:** Register the repo (`labexp repo add mansio ...`) and apply its manifest (`labexp exp apply mansio.yaml`) with zero Go code changes.

---

## 6. SQLite Schema & Resource-Aware Batching

Database path: `~/.local/share/labexp/labexp.db` (override via `LABEXP_DB` or `--db`).
Pragmas: `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000`, `synchronous=NORMAL`.
Timestamps: fixed-width UTC RFC3339Nano strings (`2026-12-03T04:30:00.000000000Z`).

```sql
CREATE TABLE schema_migrations (
  version    INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL
);

CREATE TABLE repos (
  id            INTEGER PRIMARY KEY,
  slug          TEXT NOT NULL UNIQUE,
  git_url       TEXT NOT NULL DEFAULT '',
  local_path    TEXT NOT NULL DEFAULT '',
  default_ref   TEXT NOT NULL DEFAULT 'main',
  metadata_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(metadata_json)),
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);

CREATE TABLE experiments (
  id              INTEGER PRIMARY KEY,
  repo_id         INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  slug            TEXT NOT NULL,
  kind            TEXT NOT NULL CHECK (kind IN ('dst','property','fuzz','soak','release-it','race','bench','script')),
  backend         TEXT NOT NULL CHECK (backend IN ('local','k8s','k8s-scenario')),
  seed_mode       TEXT NOT NULL CHECK (seed_mode IN ('none','loop','range','duration')),
  spec_json       TEXT NOT NULL CHECK (json_valid(spec_json)),
  enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
  priority        INTEGER NOT NULL DEFAULT 50,
  exclusive       INTEGER NOT NULL DEFAULT 0 CHECK (exclusive IN (0,1)),
  seed_cursor     INTEGER NOT NULL DEFAULT 1,
  seed_target     INTEGER NOT NULL DEFAULT 0,
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  UNIQUE(repo_id, slug)
);

CREATE TABLE campaigns (
  id             INTEGER PRIMARY KEY,
  slug           TEXT NOT NULL UNIQUE,
  experiment_id  INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
  goal_type      TEXT NOT NULL CHECK (goal_type IN ('once','seed_range','seed_count','duration','continuous')),
  seed_start     INTEGER,
  seed_end       INTEGER,
  duration_sec   INTEGER,
  status         TEXT NOT NULL CHECK (status IN ('active','paused','completed','failed','canceled')),
  params_json    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params_json)),
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL,
  completed_at   TEXT
);

CREATE TABLE queue_items (
  id               INTEGER PRIMARY KEY,
  campaign_id      INTEGER REFERENCES campaigns(id) ON DELETE SET NULL,
  experiment_id    INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
  priority         INTEGER NOT NULL DEFAULT 50,
  seed_base        INTEGER,
  seed_count       INTEGER,
  duration_sec     INTEGER,
  params_json      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(params_json)),
  est_cpu_millis   INTEGER NOT NULL,
  est_mem_mb       INTEGER NOT NULL,
  est_duration_sec INTEGER NOT NULL,
  status           TEXT NOT NULL CHECK (status IN ('queued','leased','running','done','canceled')),
  lease_holder     TEXT,
  lease_expires_at TEXT,
  not_before       TEXT,
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);

CREATE TABLE runs (
  id                  INTEGER PRIMARY KEY,
  queue_item_id       INTEGER REFERENCES queue_items(id) ON DELETE SET NULL,
  campaign_id         INTEGER REFERENCES campaigns(id) ON DELETE SET NULL,
  experiment_id       INTEGER NOT NULL REFERENCES experiments(id) ON DELETE CASCADE,
  attempt             INTEGER NOT NULL DEFAULT 1,
  backend             TEXT NOT NULL,
  git_commit          TEXT NOT NULL DEFAULT '',
  image_digest        TEXT NOT NULL DEFAULT '',
  toolchain           TEXT NOT NULL DEFAULT '',
  argv_json           TEXT NOT NULL CHECK (json_valid(argv_json)),
  seed_base           INTEGER,
  seed_count          INTEGER,
  seeds_passed        INTEGER NOT NULL DEFAULT 0,
  seeds_failed        INTEGER NOT NULL DEFAULT 0,
  seeds_skipped       INTEGER NOT NULL DEFAULT 0,
  status              TEXT NOT NULL CHECK (status IN ('running','passed','failed','incomplete','canceled','infra_error')),
  exit_code           INTEGER,
  signal              TEXT,
  failure_fingerprint TEXT NOT NULL DEFAULT '',
  replay_cmd          TEXT NOT NULL DEFAULT '',
  artifact_dir        TEXT NOT NULL,
  started_at          TEXT NOT NULL,
  finished_at         TEXT,
  duration_ms         INTEGER
);

CREATE TABLE run_resources (
  run_id                 INTEGER PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
  wall_ms                INTEGER NOT NULL,
  cpu_user_ms            INTEGER NOT NULL DEFAULT 0,
  cpu_sys_ms             INTEGER NOT NULL DEFAULT 0,
  peak_rss_bytes         INTEGER NOT NULL DEFAULT 0,
  disk_written_bytes     INTEGER NOT NULL DEFAULT 0,
  oom_killed             INTEGER NOT NULL DEFAULT 0 CHECK (oom_killed IN (0,1)),
  host_load_1m_start     REAL NOT NULL DEFAULT 0,
  host_mem_avail_mb      INTEGER NOT NULL DEFAULT 0,
  k8s_pod_name           TEXT NOT NULL DEFAULT '',
  k8s_termination_reason TEXT NOT NULL DEFAULT '',
  recorded_at            TEXT NOT NULL
);

CREATE TABLE resource_profiles (
  experiment_id          INTEGER PRIMARY KEY REFERENCES experiments(id) ON DELETE CASCADE,
  sample_count           INTEGER NOT NULL DEFAULT 0,
  p50_duration_ms        INTEGER NOT NULL DEFAULT 0,
  p90_duration_ms        INTEGER NOT NULL DEFAULT 0,
  ms_per_seed_p90        REAL NOT NULL DEFAULT 0,
  p95_peak_rss_bytes     INTEGER NOT NULL DEFAULT 0,
  p95_cpu_millis         INTEGER NOT NULL DEFAULT 0,
  oom_count              INTEGER NOT NULL DEFAULT 0,
  recommended_chunk_size INTEGER NOT NULL DEFAULT 1,
  updated_at             TEXT NOT NULL
);

-- Append-only event log (guarded by BEFORE UPDATE / BEFORE DELETE triggers)
CREATE TABLE events (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  ts           TEXT NOT NULL,
  actor        TEXT NOT NULL,
  entity_type  TEXT NOT NULL,
  entity_id    INTEGER,
  event_type   TEXT NOT NULL,
  payload_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload_json))
);
```

### Resource-Aware Batching & Dispatch Algorithm
1. **Cold start**: Uses manifest `estCpuMillis`, `estMemoryMb`, and `defaultChunkSize`.
2. **Profile learning**: After each valid run, recomputes rolling stats over the last `W=30` runs (`p95_peak_rss_bytes` × 1.25 safety margin, bumped on `oom_killed=1`; `p95_cpu_millis`; `ms_per_seed_p90`; `recommended_chunk_size = clamp(round(target_duration_ms / ms_per_seed_p90), minChunkSize, maxChunkSize)`).
3. **Host pressure guard**: Before dispatching, checks `/proc/meminfo` (available RAM ≥ 2560 MiB), `statfs` (free disk ≥ 20 GiB), and `/proc/loadavg` (1m load ≤ 8.0).
4. **Priority + fairness + FFD bin-packing**: Drains background runs (without preemption) before launching an `exclusive` run; otherwise packs non-exclusive items into remaining `(CPU, RAM)` budget with aging across repos so no single campaign starves others.
5. **Continuous refill + circuit breaker**: Auto-enqueues the next chunk `[seed_cursor, seed_cursor + recommended_chunk_size)` while `seed_cursor < seed_target` (or `seed_target == 0`), auto-pausing if 3 consecutive runs fail with the same `failure_fingerprint`.

---

## 7. OpenTelemetry → Collector → Prometheus → Grafana Pipeline

### Transport
- **K3s Jobs & Scenarios**: `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.observability.svc:4318`.
- **Host `labexp` CLI & Daemon**: Connects to `http://127.0.0.1:4318` via a loopback-only systemd user unit `otel-collector-port-forward.service` (mirroring `platform/grafana/grafana-port-forward.service`).
- **SDK**: Official Go OTel SDK (`otlpmetrichttp`, `http/protobuf`), cumulative temporality, explicit `ForceFlush` per run + 30s periodic daemon export.

### Bounded Metric Catalogue (Zero High-Cardinality Labels)

Never attach `run_id`, `seed`, `commit_sha`, `pod_uid`, or error strings as metric labels.

| Metric Name (OTel → Prometheus) | Type | Labels | Purpose |
| --- | --- | --- | --- |
| `labexp_runs_total` | Counter | `repo`, `experiment`, `kind`, `backend`, `outcome` | Throughput & pass/fail/infra-error rates |
| `labexp_seeds_executed_total` | Counter | `repo`, `experiment`, `outcome` | Parsed seed coverage velocity |
| `labexp_run_duration_seconds` | Histogram | `repo`, `experiment`, `kind`, `outcome` | Latency percentiles & regression tracking |
| `labexp_run_peak_memory_bytes` | Gauge | `repo`, `experiment`, `kind` | Latest peak RSS per experiment |
| `labexp_run_cpu_seconds_total` | Counter | `repo`, `experiment`, `kind` | Cumulative CPU burn by repo & experiment |
| `labexp_experiment_last_status` | Gauge | `repo`, `experiment`, `kind` | `1`=passed, `0`=failed, `-1`=incomplete/infra_error |
| `labexp_experiment_last_run_timestamp_seconds` | Gauge | `repo`, `experiment`, `kind` | Freshness / staleness detection |
| `labexp_experiment_seed_cursor` | Gauge | `repo`, `experiment` | Contiguous seed frontier reached |
| `labexp_queue_depth` | Gauge | `state` (`queued`, `running`, `paused_failures`) | Backlog & concurrency visibility |
| `labexp_budget_utilization_ratio` | Gauge | `resource` (`cpu`, `memory`) | Scheduler packing efficiency |
| `labexp_daemon_heartbeat` | Gauge | `instance` | Always `1` every 30s — scheduler liveness |

### Provisioned Grafana Dashboards
Added under `platform/observability/grafana/` and mounted via `platform/observability/apply.sh grafana`:
1. **`Lab / Experiments Overview` (`lab-experiments-overview`)**: Daemon health, active runs, queue depth, 24h pass rate %, total seeds swept, latest status table per `(repo, experiment, kind)`, budget utilization vs `job="lab-host"` CPU/RAM/disk.
2. **`Lab / Experiment Detail & Soak` (`lab-experiment-detail`)**: Templated by `$repo` and `$experiment` — duration P50/P95 trend, peak RSS trend, seed velocity, failure history, and correlated host + app OTel metrics for soak runs.

---

## 8. CLI & HTTP API Contract

Follows [GO-CODING-APPROACH.md](../GO-CODING-APPROACH.md): `flag.FlagSet` (`ContinueOnError`), flags before positionals, `--json` on every command, stdout strictly machine-readable when `--json`, diagnostics on stderr with `labexp:` prefix. Exit codes: `0` success/help, `1` runtime/validation failure, `2` CLI syntax error, `3` lock/budget/guardrail refusal.

```sh
labexp init [--db PATH] [--artifacts DIR]
labexp repo add <slug> --path /home/nick/Software/object-store [--git-url URL] [--ref main]
labexp repo list [--json]
labexp repo sync [slug]

labexp exp apply <manifest.yaml>
labexp exp list [--repo SLUG] [--kind KIND] [--json]
labexp exp show <repo>/<exp> [--json]
labexp exp enable|disable <repo>/<exp>

labexp run <repo>/<exp> [--seed 42] [--seeds 1..100] [--duration 5m] [--backend local|k8s] [--follow]

labexp campaign create <repo>/<exp> --seeds 10000 [--chunk 50] [--priority 60]
labexp campaign create <repo>/<exp> --continuous [--target-seeds 100000]
labexp campaign create <repo>/<exp> --soak 8h
labexp campaign list|status|pause|resume|cancel [slug]

labexp queue list [--json]
labexp queue plan [--budget-cpu 2000m --budget-mem 2Gi]
labexp queue cancel <item-id>

labexp runs list [--repo SLUG] [--status failed] [--limit 20] [--json]
labexp runs show <run-id> [--json]
labexp runs logs <run-id> [--tail 200]
labexp replay <run-id> [--seed N] [--follow]
labexp query "SELECT ..."

labexp daemon --budget-cpu 2000m --budget-mem 2Gi --otlp-url http://127.0.0.1:4318/v1/metrics [--http-addr 127.0.0.1:8090]
labexp gc [--dry-run] [--max-gb 10] [--backup-failures]
```

**Optional Loopback HTTP API (`127.0.0.1:8090`):**
`GET /healthz`, `GET /api/v1/status`, `GET /api/v1/repos`, `GET /api/v1/experiments`, `GET /api/v1/profiles`, `GET /api/v1/runs`, `GET /api/v1/runs/{id}`, `POST /api/v1/campaigns`, `POST /api/v1/runs/{id}/replay`, `POST /api/v1/queue/{id}/cancel`.

---

## 9. Evidence, Artifacts & Retention

Each run writes atomically into `<artifact-root>/<repo>/<experiment>/<run-id>/`:
- `manifest.json` — resolved spec, exact `argv`, git commit / image digest, toolchain, seed range
- `stdout.log` / `stderr.log` — bounded streaming capture
- `result.json` — atomic temp-file-and-rename summary (`status`, `exit_code`, `seeds_passed/failed/skipped`, `failure_fingerprint`, `replay_cmd`, `resources`)
- `artifacts/` — native outputs (`DST_ARTIFACTS`, Rapid shrunk inputs, fuzz crashers, CSV/DuckDB reports, canary ledgers)

Retention (10 GiB cap): prune bulky success logs after 14d (keep SQLite + `result.json`); retain failures 90d; never silently delete unique failure fingerprints; optionally invoke `artifact-backup backup` to R2 before pruning.

---

## 10. Multi-Agent Implementation Chunks

Every chunk runs `go test ./...`, `go test -race ./...`, `go vet ./...`, `git diff --check`, and `CGO_ENABLED=0` cross-builds (`linux/amd64` + `darwin/arm64`).

```mermaid
flowchart TD
  C1["C1: Domain, Schema & SQLite Store"] --> C2["C2: Manifest Config & Output Parsers"]
  C1 --> C3["C3: OTel Telemetry & Host Guard"]
  C2 --> C4["C4: Local Runner (Process + Cgroups + Rusage)"]
  C1 --> C5["C5: Core Engine, Scheduler & Resource Batcher"]
  C2 --> C5
  C3 --> C5
  C4 --> C5
  C5 --> C6["C6: CLI + Loopback HTTP API + Systemd Units"]
  C6 --> C7["C7: Grafana Dashboards & Live OTLP Verification"]
  C4 --> C8["C8: K3s Job Runner & PVC Evidence"]
  C8 --> C9["C9: Release-It! Multi-Phase Soak/Fault Runner"]
  C6 --> C10["C10: Starter Manifests (object-store, mini-gateway, mansio) & E2E Acceptance"]
  C7 --> C10
```

| Chunk | Owned Paths | Deliverables & Acceptance | Parallel With |
| --- | --- | --- | --- |
| **C1: Domain & SQLite Store** | `labexp/go.mod`, `internal/domain/`, `internal/store/` | Pure domain types & invariants, pure-Go SQLite WAL schema, migrations, immutable `events` triggers, transactional queue leases, read-only `Query()`. Unit + property + race tests. | — |
| **C2: Manifest Config & Output Parsers** | `internal/config/`, `internal/runner/parser/` | `labexp/v1` YAML/JSON parser (`yaml.v3`), strict `argv` template validation, parsers for `exit-code`, `go-test-json`, `go-fuzz`, `custom-json`. Fixture & fuzz tests. | C3 |
| **C3: OTel Telemetry & Host Guard** | `internal/telemetry/`, `internal/hostguard/` | OTel Go SDK cumulative metrics exporter (`otlpmetrichttp`), bounded label enforcement, `httptest` OTLP tests. Linux `/proc` + `statfs` hostguard with fake-fs tests. | C2 |
| **C4: Local Runner** | `internal/runner/`, `internal/runner/local/` | `Runner` interface, `local` executor (`loop`/`range`/`duration`), writable worktree isolation, optional `systemd-run --user --scope` cgroup caps, `rusage`/`/proc` peak RSS sampler, atomic `result.json`, graceful cancellation. | C3 |
| **C5: Engine, Scheduler & Batcher** | `internal/engine/` | Repo/exp CRUD, campaign expansion, continuous cursor refill, rolling `resource_profiles` updater, dynamic chunk sizing, priority + fairness + FFD bin-packer, failure circuit breaker, `replay`, `gc`. Fake-runner & property tests. | — (joins C1–C4) |
| **C6: CLI, HTTP API & Systemd** | `internal/cli/`, `internal/httpapi/`, `cmd/labexp/`, `systemd/` | Full CLI (`--json`), loopback HTTP API, `labexp-daemon.service`, `otel-collector-port-forward.service`, tested `examples/quickstart.sh` + saved SQL queries. | C8 (after C4) |
| **C7: Grafana Dashboards & OTLP Proof** | `platform/observability/grafana/labexp-*.json`, `deployment-patch.yaml`, `apply.sh` | Provision Overview + Detail/Soak dashboards; live proof of `labexp_*` series in `lab-prometheus` queried from Grafana pod. | C8 |
| **C8: K3s Job Runner** | `internal/runner/k8s/`, `platform/labexp/` | `lab-experiments` namespace, `ResourceQuota`/`LimitRange`, retained evidence PVC, lightweight `k3s kubectl`/REST `batch/v1` Job submitter (`backoffLimit: 0`, direct in-cluster OTLP), pod/OOM extraction, cancellation cleanup. | C6, C7 |
| **C9: *Release It!* Scenario Runner** | `internal/runner/scenario/` | Multi-phase orchestrator: SUT readiness, loadgen + independent canary, timed fault schedule (`k8s-pod-delete`, `k8s-netpol-isolate`, `k8s-scale`), PromQL + canary exit assertions, incident bundle, teardown. | — (after C8) |
| **C10: Repo Manifests & Live Acceptance** | `labexp/manifests/{object-store,mini-gateway,template}.yaml`, `README.md`, `STATE.md`, `index.md` | Real manifests for `object-store` and `mini-gateway` (plus generic `template.yaml` for future repos; `mansio` deferred while being redone); live DST sweep + intentional failure replay + profile calibration + Grafana verification + docs updates. | — (final) |

### Key Property Tests & Invariants by Chunk

Following [GO-CODING-APPROACH.md](../GO-CODING-APPROACH.md) (*Effective Software Testing* + design-by-contract), every chunk must include property tests and/or `testing.F` fuzz targets for its core invariants — plus always-on test assertions guarding pre/post-conditions. The landed labexp chunks wrote their property tests with hand-rolled seeded `math/rand/v2` (and in one case `math/rand`) generators, as this plan then directed. New property tests follow the standards' *Property-based tests & fuzzing* rule instead (`pgregory.net/rapid`, no hand-rolled generators or shrinkers, 2027-01-01); the existing tests move to rapid only when their owning work touches them:

| Chunk | Key Places for Property Tests & Fuzzing | Required Invariants |
| --- | --- | --- |
| **C1** (`domain`, `store`) | Seed chunk partitioning, `ComputeResourceProfile`, UTC timestamp codec, stateful SQLite queue/lease model | Contiguous non-overlapping partitions without `int64` overflow; `P50 <= P90 <= max`, OOM bumps RSS floor, chunk size clamped to `[min, max]`; lexical time order == `time.Before`; randomized queue/lease/cursor sequences match in-memory reference model (<=1 live lease, monotonic `seed_cursor`, immutable `events`). |
| **C2** (`config`, `parser`) | Manifest YAML/JSON round-trip & template validation; `testing.F` fuzzing on `go-test-json`, `go-fuzz`, `custom-json` parsers | Valid manifests round-trip losslessly; malformed inputs/unknown template vars never panic; parsed `passed + failed + skipped == total_terminal_subtests`; `REPLAY:` lines preserved verbatim. |
| **C3** (`telemetry`, `hostguard`) | Snapshot-to-OTLP attribute filtering & counters; `HostGuard.Admit` boundary monotonicity | Emitted OTel label keys strictly inside static allowlist (never leaking `run_id`/`seed`/`commit`/errors); worsening CPU load/RAM/disk monotonically transitions admission `true -> false`. |
| **C4** (`runner/local`) | `loop` seed execution, atomic `result.json`, cancellation cleanup | Executed seed set matches requested `[base, base+count)` (or prefix on cancel); `result.json` is never partial/corrupt; cancel leaves zero orphaned child processes. |
| **C5** (`engine`) | FFD bin-packer & repo fairness; continuous cursor refill; failure circuit breaker | Scheduled CPU/RAM sums never exceed budget; `exclusive` runs never co-schedule with any other run; aging prevents multi-repo starvation; cursor never skips/duplicates seeds; `K` consecutive identical failure fingerprints reliably trip auto-pause and a pass resets the streak. |
| **C6** (`cli`, `httpapi`) | CLI `--json` contract & HTTP API status mapping | `--json` stdout always parses as valid JSON (`[]` for empty collections, never `null`); exit codes strictly in `{0, 1, 2, 3}`; admission errors map cleanly to `429`/`503`/`504`. |
| **C8 & C9** (`runner/k8s`, `runner/scenario`) | K8s Job manifest builder; scenario fault timeline & teardown state machine | Generated Jobs always enforce `backoffLimit=0`, explicit requests/limits, non-root `securityContext`, valid DNS-1123 names (`<=63` chars); fault schedule executes in monotonic offset order; teardown policy (`always`/`on-success`/`never`) holds across all pass/fail combinations. |

---

## 11. Approved Decisions (2026-12-03)

1. **Tool name & module path:** `labexp` under `/home/nick/Software/lab-tools/labexp` (`github.com/nickstrad/lab-tools/labexp`).
2. **Manifest format:** YAML (`gopkg.in/yaml.v3` isolated in `internal/config`) + canonical JSON.
3. **K3s Job runner integration:** Lightweight validated-manifest `k3s kubectl` / REST adapter (no `k8s.io/client-go` dependency).
4. **Canonical lab runner:** `labexp` supersedes the shell-script `c12-campaign-runner` and `c20-workload-scheduler` chunks in [home-lab-platform-chunks.md](home-lab-platform-chunks.md) as the single extensible experiment runner for the lab.
