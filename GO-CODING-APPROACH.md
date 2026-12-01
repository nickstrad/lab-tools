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
  keep their state private. Assert programmer contracts; return errors for
  invalid external data. Copy slices at ownership boundaries.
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
record the reason and keep it inside the layer that uses it. A provider's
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

## Tests, portability and handoff

Place unit tests beside each layer. Test domain invariants, service rules
with interface fakes, provider shapes/errors with `httptest`, and frontend
translation/output. Add an offline integration through the service and
provider and exercise actual executable wiring. Test cancellation, secret
redaction and resource cleanup where relevant. Property tests help when
there is a useful invariant; avoid tests that merely restate code.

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
