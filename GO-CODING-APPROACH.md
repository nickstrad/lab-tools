# Go coding approach

Use `pplx-search` as the reference implementation. `bu-cloud` applies the
same structure to a stateful provider. Read the reference source and tests
before starting another tool; document necessary differences in the new
tool's README.

## Layout and dependencies

Each tool has its own directory, `go.mod`, tests and README. Its module is
`github.com/nickstrad/lab-tools/<tool>`; its executable is
`cmd/<tool>/main.go`. Keep generated binaries out of git. Match the Go
version in the reference module unless the task requires another version.

Dependencies point inward:

- `internal/domain` contains pure values and validation. It imports no
  provider, service, frontend or I/O packages. Construct validated inputs;
  keep their state private. Enforce design-by-contract at internal
  boundaries with explicit pre-condition, post-condition and invariant
  assertions for programmer contracts; return structured errors for invalid
  external data. Copy slices at ownership boundaries.
- `internal/<use-case>` owns the client interface and shared service. It
  accepts domain values and handles use-case rules, including resource
  ownership and cleanup. It never imports a provider or frontend.
- `internal/<provider>` implements that interface using the provider's
  documented wire format. Validate external responses before returning
  domain values. JSON output DTOs may expose fields, but validate them at
  boundaries. Do not pass arbitrary upstream JSON through to stdout.
- `internal/cli` parses flags and input, calls the service, and renders
  output. An optional `internal/httpapi` translates HTTP requests into the
  same service calls. Neither frontend implements provider behavior.
- `cmd/<tool>` wires dependencies, environment lookup, signals and process
  exit. Keep behavior in testable packages.

Prefer the standard library. Add a dependency only for a concrete need;
record the reason and keep it inside the layer that uses it. The
standing, already-justified dependencies are `github.com/nickstrad/dst`
for deterministic simulation (see
[Deterministic simulation: reuse dst](#deterministic-simulation-reuse-dst))
and `pgregory.net/rapid` for property tests, in test files only (see
*Property-based tests & fuzzing*); name them as the reason, do not
re-argue them. A provider's
SDK recommendation does not imply a Go SDK exists: verify the official
API contract before choosing a client or encoding requests.

## Configuration and output

Resolve configuration at the edge and inject it. Use environment variables
for credentials; never print or commit them. `pplx-search` has an existing
key override flag; new tools default to environment-only secrets because
flags appear in history and process listings. If an API base is configurable,
document whether it includes the version path, validate it, and explain
that the chosen host receives credentials.

Use `flag.FlagSet` with `ContinueOnError`. Put flags before positional
arguments. Support help without credentials. Exit 0 on success/help,
2 on flag or command syntax errors, and 1 on validation/runtime failures.
Write diagnostics to stderr with a tool-name prefix. JSON output must be
machine-readable and contain no progress chatter; empty collections are
`[]`. Document whether JSON is optional (`pplx-search`) or always on
(`bu-cloud`), plus output fields and any failure output.

Give requests finite deadlines and honor context cancellation. Reject
redirects carrying credentials. Bound response sizes and redact transport
errors and upstream bodies. Retry only when safe, with a small bound and
cancellable waits; never retry non-idempotent creation blindly. For paid
resources, track ownership, set supported server limits, and use a fresh,
bounded cleanup context after cancellation. Report cleanup failure with a
nonzero exit; preserve a validated terminal result when the tool's documented
output contract permits it. Account for asynchronous provisioning with bounded
rechecks rather than assuming a single list proves cleanup.

## Error handling, logging and concurrency

- **Error handling:** wrap errors with operation context using `%w` and expose
  sentinel or typed errors for callers to inspect with `errors.Is` /
  `errors.As`. Handle an error once — either return it with context or log and
  terminate at the boundary, never both. Never silently discard errors
  (especially `Close` on writers or cleanup calls). Distinguish validation,
  conflict/budget, domain failure and infrastructure/retriable errors clearly,
  and redact credentials or raw upstream payloads before surfacing errors.
- **Structured logging:** use standard-library `log/slog` writing exclusively
  to `stderr` (never `stdout`, which is reserved for command/JSON output).
  Inject `*slog.Logger` at the edge instead of calling global `log.Printf`.
  Attach structured, bounded fields (`component`, `op`, entity IDs) and never
  log secrets or unbounded payloads.
- **Concurrency (*Concurrency in Go* norms):**
  - **No goroutine leaks:** every spawned goroutine must have an explicit
    termination condition (`ctx.Done()` or `done` channel) and be joined via
    `sync.WaitGroup` before shutdown returns. Never launch fire-and-forget
    goroutines.
  - **Lexical confinement & channel ownership:** confine mutable state or
    channel writes to a single owning scope; expose read-only (`<-chan`)
    channels to consumers, and let only the writer close a channel.
  - **Error propagation from goroutines:** return structured `{Value, Err}`
    results over channels or collect errors across worker groups so the
    orchestrator (not a deeply nested worker) decides how to react, retry or
    cancel.
  - **Bounded concurrency & backpressure:** cap workers, queue depths and
    in-flight operations explicitly (semaphores, fixed worker pools, bounded
    buffers); never spawn an unbounded goroutine per input item.
  - **Cancellation & heartbeats:** pass `context.Context` first, guard every
    blocking `select` and backoff sleep with `ctx.Done()`, and emit periodic
    heartbeats/liveness signals from long-running daemon/supervisor loops so
    stalled workers are detectable.

## Stability, backpressure and overload control

Apply *Release It!* and *Backpressure in Microservices* norms to any service,
daemon, scheduler or worker pipeline:

- **Integration points, timeouts and SLA inversion:** treat every remote call,
  subprocess or external dependency as a hostile integration point. Enforce
  explicit connect, read, write and overall deadlines everywhere — never wait
  indefinitely. Never allow a secondary dependency (such as telemetry export
  or optional enrichment) to invert the availability SLA of a core path.
- **Explicit admission boundaries:** apply admission control *before* expensive
  parsing, I/O or fan-out. Every queue and resource pool has a finite,
  documented capacity derived from latency/memory budgets (never unbounded
  channels, slices or connection pools). Prefer non-blocking enqueue
  (`TryEnqueue` returning `ErrFull` / `ErrClosed`) or bounded checkout
  deadlines so overload fails fast rather than blocking goroutines.
- **Workload-driven full-queue policies:** choose `reject-new` for commands,
  writes and audit work where accepted items must not vanish; use
  `drop-oldest` or coalescing only for freshness-oriented telemetry/status
  streams. Document the caller contract (`429`/`503`, `Retry-After`,
  idempotency) and never return `202 Accepted` before actual admission.
- **Compose resilience in safe order:**
  `rate limit -> backpressure -> bulkhead / worker pool -> circuit breaker -> bounded retry with jitter -> downstream`.
  Every hop carries a deadline (`worker_deadline = min(service_timeout, caller_deadline - margin)`).
- **Avoid stale work and retry storms:** track both queue depth and queue age;
  cancel work at pickup if its caller deadline can no longer be met. Enforce
  retry budgets with jittered exponential backoff; never amplify a slow
  downstream by blindly adding workers or retries.
- **Steady state, bulkheads and graceful lifecycle:** bound every result set,
  response body, log volume and retention footprint so memory and disk stay
  flat over long runs (preventing unbounded result sets and database
  eutrophication). Isolate unlike workloads (interactive, batch, telemetry)
  into separate queues/pools. Fail fast at startup on invalid configuration,
  expose honest readiness/handshaking probes (rejecting traffic while draining
  or stale), and drain in-flight work cleanly within a bounded timeout on
  `SIGINT`/`SIGTERM`. Keep overload paths cheap (`O(1)` admission, sampled
  rejection logs).
- **Nasty-fault test harnesses:** beyond clean mocks, test integration
  boundaries against local fault harnesses that simulate real production
  pathologies — slow drip-fed responses, hangs past timeout, abrupt resets,
  refused connections, pool exhaustion, 5xx bursts and oversized payloads.

## Decoupled state snapshots and telemetry adapters

Decouple state values from the frameworks and code that export, persist or
render them (matching `object-store`, `mini-gateway`, *Release It!*
Transparency / Vital Signs and *Backpressure in Microservices*):

- **Plain state values, zero framework lock-in:** pure domain, simulation,
  queue and engine packages must not import OpenTelemetry, Prometheus, HTTP or
  file-export libraries. Instead, key modules maintain a lightweight, bounded
  **state helper** that produces plain immutable Go value structs (e.g.,
  `Snapshot()` or bounded metric/event values) capturing vital signs
  (`accepted`, `processed`, `rejected`, `dropped`, `failed`, `queued`,
  `inflight`, `queue_wait_seconds`, pool utilization, circuit-breaker state,
  resource usage).
- **Translate at the edge via pluggable adapters:** edge adapters read those
  snapshots or receive bounded events and export them to whichever sink fits
  the workload — the **OpenTelemetry Go SDK → shared Collector → Prometheus**
  for live operational monitoring, **atomic finalized `.csv` segments** on
  local disk for offline inspection and test/simulation analysis, structured
  `slog` logs, or read-only admin/status endpoints.
- **SQLite for operational state, DuckDB over CSV for offline analysis (where
  applicable):** not every small tool needs a database or CSV pipeline, but
  when a project tracks durable state/metadata or emits tabular test,
  simulation or soak metrics that do not always need to go to Prometheus:
  - Lean on **embedded SQLite** (`modernc.org/sqlite`) for durable
    transactional state, run history and read-only ad-hoc inspection.
  - Lean on **atomic finalized `.csv` segments + offline DuckDB CLI queries**
    (as in `object-store` and `mini-gateway`) for readable, self-documenting
    SQL analysis and automated test assertions — keeping the Go binary
    `CGO_ENABLED=0` with no runtime DuckDB driver or writer. Write CSV
    segments atomically (temp-file + rename so queries ignore unfinished
    files), ship reusable `views.sql` / `queries.sql` or per-scenario
    assertion `.sql` files, and run `duckdb -bail -init /dev/null :memory:`
    from the CSV directory using relative `*.csv` globs rather than
    interpolating paths into SQL.
- **Cardinality and flush discipline:** enforce strictly bounded metric labels
  (never put run UUIDs, seeds, request IDs, pod UIDs or raw error strings into
  metric labels — keep those in SQLite, CSV or logs). Use cumulative counters
  and explicit-bucket histograms for the Collector remote-write pipeline, and
  explicitly flush telemetry exporters before process exit.

## SQLite in production

When a tool uses embedded SQLite (`modernc.org/sqlite` for `CGO_ENABLED=0`),
apply *Production SQLite* norms:

- **Connection and pragma baseline:** open connections at startup and reuse
  them (never open per request). Configure `PRAGMA journal_mode = WAL` (and
  verify it took effect), `PRAGMA synchronous = NORMAL` (or `FULL` when
  power-loss durability outweighs throughput), `PRAGMA foreign_keys = ON` on
  *every* connection (it is not persistent), `PRAGMA busy_timeout = 5000`,
  `PRAGMA temp_store = MEMORY`, and explicit `cache_size` / `soft_heap_limit`
  within the process memory budget.
- **Single-writer discipline and locking:** respect SQLite's single-writer
  model (`SetMaxOpenConns(1)` on writer handles, and dedicated read-only
  `?mode=ro` + `PRAGMA query_only = ON` connections for ad-hoc readers). Use
  `BEGIN IMMEDIATE` for any transaction that may write to eliminate DEFERRED
  read-to-write upgrade deadlocks. Keep transactions short (no network calls or
  slow I/O inside a transaction) and close read transactions promptly so they
  never pin WAL frames and cause unbounded `-wal` growth.
- **Schema, indexing and security:** use parameterized queries exclusively and
  allowlist any dynamic identifiers. Validate JSON columns with
  `CHECK (json_valid(...))`. Design composite, partial and covering indexes
  from actual query patterns (leftmost-prefix rule) and verify with
  `EXPLAIN QUERY PLAN`. Run `PRAGMA optimize` periodically and close databases
  gracefully (with passive checkpoint) on shutdown.
- **Storage and backup safety:** restrict directory/file permissions (`0700`
  dir, `0600` `.db`/`.db-wal`/`.db-shm`), mount directories rather than single
  `.db` files in containers, and never place SQLite on NFS/EFS/shared network
  filesystems. Never back up an active WAL database with raw `cp` — use the
  Online Backup API, `VACUUM INTO`, or Litestream, and test restores with
  `PRAGMA integrity_check`.

## Deterministic simulation: reuse dst

Nick's direction, 2027-01-01. This rule also stands for sibling repos that
take this file as their reference.

- **Reuse, never rebuild:** deterministic simulation machinery comes from
  `github.com/nickstrad/dst` (tag `v0.1.0`, spec version 1, frozen) and is
  never re-created from scratch in a consumer. Package `dst` gives virtual
  time, an event queue ordered by time then sequence number, cancellable
  timers with generation-checked handles, named random streams, step,
  same-instant and queue limits, invariant checks with first-failure-wins,
  typed outcomes, a trace with a SHA-256 digest, and a replay record.
  Package `simtest` gives the seed sweep as subtests, the replay line and
  the rerun-and-compare determinism check.
- **Consuming it:** require a tag in `go.mod` (`go get
  github.com/nickstrad/dst@v0.1.0`, then `go mod tidy`) and do not commit
  a `go.work`. Rust consumers take the `dst` crate as a git dependency at
  the same tag. Access, local checkouts and upgrades: dst's
  `docs/consuming.md`.
- **What stays in the consumer:** what can fail and what correct means for
  that system: the fault registry and schedule text, shrinkers, its own
  node, network or store model, its invariants and error types. The dst
  kernel knows no faults, nodes or networks. In `mini-gateway`, the kernel
  now owns the clock, queue, timer handles, run loop, limits, invariant
  checks, stream derivation and trace digest; its `internal/sim` layer keeps
  faults, schedule text, the shrinker, the `REPLAY:` line, its error types,
  `Snapshot`, the state digest and quiesce checks
  (`docs/knowledge/sim-dst-layer.md` there). The
  `distributed-systems-algorithms` adapter likewise keeps nodes,
  incarnations, timers and its network and store models over the kernel.
- **Planning rule:** when planned work needs simulation dst does not have
  (I/O and disk faults, persistence across restarts, a new paradigm), the
  plan names the **dst extension** as part of the work, done in dst by its
  own spec-first process (the semantics rule, then the TLA+ and Lean
  models, then the conformance vectors, then each library), rather than
  growing a local simulator in the consumer. A plan that touches such an
  area and is silent on dst is incomplete.

## Tests, portability and handoff

Place unit, specification, property and integration tests beside each layer
(following *Effective Software Testing* practices):

- **Specification-based tests:** derive cases systematically from input/output
  contracts, equivalence partitions, boundary values (zero, one, max, overflow,
  empty, nil) and state transitions — not just happy paths.
- **Design-by-contract & always-on test assertions:** guard internal
  programmer assumptions with explicit pre-conditions, post-conditions,
  type/state invariants and runtime assertions (e.g., monotonic cursors,
  non-negative budgets, single-holder leases, bounded queue depth). Keep
  cheap invariant assertions active in normal execution and ensure all
  assertions (including heavier state-consistency checks, if gated) are
  enabled during unit, property, fuzz and DST test runs so bugs fail loudly
  at the point of violation, while keeping structured validation errors for
  untrusted external inputs.
- **Property-based tests & fuzzing:** lean into property tests and Go
  `testing.F` fuzz targets whenever a component has real algebraic,
  ordering, conservation, idempotency, round-trip, or stateful model
  invariants (such as parsers, schedulers, bin-packers, state machines and
  lease stores). Avoid trivial properties that merely restate the
  implementation.
  - **Use the established library:** a test that generates inputs is
    written with `pgregory.net/rapid` in Go (the house choice, as in
    `object-store` and dst; its state machines cover stateful models), and
    with `proptest` in Rust for sibling repos. Do not hand-roll generators,
    case loops or shrinkers. Native `testing.F` stays the fuzzing tool.
  - **When no library is needed:** a plain invariant assertion, a
    table-driven or example-based test, or a fixed-seed deterministic
    regression is not a property test. The library is for anything that
    generates inputs and would gain from shrinking.
  - **Existing tests:** hand-rolled property tests already in a repo are
    not rewritten by this rule; they move to the library when the owning
    work touches them or when Nick directs it.
- **Unit & offline integration tests:** test domain invariants, service rules
  with interface fakes, provider shapes/errors with `httptest`, frontend
  translation/output, and offline end-to-end flows through the real executable
  wiring. Test cancellation, secret redaction and resource cleanup where
  relevant.
- **Adversarial & mutation testing:** for complex or security/reliability-critical
  tools, run per-wave adversarial harnesses (living in `<tool>/agent_work/scripts/adversarial/`
  under `//go:build adversarial`) and scoped mutation testing on decision-heavy
  packages. See [docs/adversarial-testing.md](docs/adversarial-testing.md).

Offline tests must require no real credentials or spending. Gate live tests
explicitly and document the gate; prefer read-only checks. Keep paid smoke
runs separate and record what was actually exercised.

Before handoff run `go test ./...`, `go test -race ./...`, `go vet ./...`,
`git diff --check`, and `CGO_ENABLED=0` builds for Linux amd64 and macOS
arm64. Write binaries to temporary paths. Avoid host-specific runtime paths
and shell commands so one binary runs on another box without setup beyond
configuration.

Update the root README with installation, usage and a link to the tool's
README. Keep detailed behavior and deviations there. Update root `STATE.md`
at each checkpoint with the goal/spec, current status, commits, pending
checks or review, blockers and exact resume location. A tool needs its own
state file only when it has an independent workstream. Assess durable
project knowledge and reusable scripts; add them only if README/tests do
not already cover the finding.

## New-tool checklist

1. Read the reference, root README and STATE; verify the provider contract.
2. Create the module, domain values, interface/service, provider and CLI.
3. Wire environment, signals, deadlines, output and any cleanup in `cmd/`.
4. Test each boundary and the executable; pass the offline checks above.
5. Document setup, output, lifecycle, limitations and deviations; update STATE.
6. Commit for independent review. Record live evidence separately and land
   only through the project's review and publication process.
