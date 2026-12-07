# mstate Go conversion plan

Status: plan only. This document authorizes no conversion, deployment or live
plan adoption. Owner directive: `/root/briefs/mstate-agentwork-goplan-brief.md`
(Nick, 2026-12-06). Python remains the reference implementation until parity.

## Goal and scope

Ship one static Go binary per Linux host, with no Python runtime dependency.
Go matches sstate and the repository's tool language policy, simplifies remote
installation, and keeps supervision and transport in one executable. Produce
binaries with `CGO_ENABLED=0` for each supported host architecture and verify
the resulting executables on those hosts. sstate remains a separate authority
CLI; this work changes no sstate behavior or ownership boundary.

Convert mstate's config normalization and DSA compatibility, CLI and aliases,
authority operations, sstate adapter, durable journal/recovery, worker SSH RPC,
artifact transfer/outbox, supervisor/watchdog, landing evidence, exports/cache,
and installer metadata. Include agent_work scaffolding and deposit validation.
Retain the existing CLI, config locations and environment-variable precedence.
No new coordination model, wire version, lease policy or database migration is
part of this conversion. The existing Python tests are permitted as test/spec
assets while the runtime moves to Go.

## Module layout

Follow [the repository Go approach](../GO-CODING-APPROACH.md), with a separate
`mstate/go.mod`, module `github.com/nickstrad/lab-tools/mstate`, and
`cmd/mstate/main.go`. Mirror the current Python responsibilities in packages:

| Python responsibility | Proposed Go package |
| --- | --- |
| identifiers, schemas, config policy, errors | `internal/domain` |
| authority handle/mutate, admissions, attempts, queue | `internal/authority` |
| effect/record/finish, receipts and recovery | `internal/journal` |
| sstate process adapter | `internal/sstate` |
| Client, SSH serve-stdio, uploads and outbox | `internal/transport` |
| run worker, supervision, watchdog and stop proof | `internal/worker` |
| artifact inventory, checksums, gate/review/deposit proofs | `internal/evidence` |
| readable exports and worker cache | `internal/export` |
| argument parsing, config discovery, installation | `internal/cli`, `internal/install` |

Domain packages stay pure; services own interfaces; OS, git, sstate and SSH
adapters implement them. Keep Linux `/proc`, CLOCK_BOOTTIME, subreaper and
process-tree operations behind explicit Linux adapters. Embed versioned
agent_work templates in the binary so scaffolding needs no Python or source
checkout. Avoid splitting packages where it would introduce import cycles;
final package boundaries are an implementation decision within this plan.

## Compatibility contract

Preserve all externally observable behavior unless an owner-approved change
is specified separately:

- Wire JSON: request/response shapes, identity/peer binding, optional fields,
  canonical encoding for hashes, integer and empty/null distinctions, manifest
  hashes, receipts, error details and request digests. Do not silently normalize
  data differently across hosts. Preserve config schema and field defaults.
- Journal semantics: durable intent before side effects, fsync and atomic file
  publication, immutable records, exact replay arguments, idempotency by request
  UUID and payload, interrupted uploads, crash reconciliation, quarantine,
  queued reservation recovery and safe failure of uncertain operations.
- Lease and safe-deadline math: authority fencing, admission/slot accounting,
  BOOTTIME elapsed time, margins and clock/reboot reconciliation. Never replace
  BOOTTIME with wall time or a monotonic clock that excludes suspend. Preserve
  finite supervision, renewal failure behavior, descendant cleanup and qualified
  stop proof, including double forks, new sessions and reboot cases.
- CLI and exits: command names and flags, `dsa-state` alias, environment and
  config precedence, JSON stdout, successful status and error exit codes
  (including contention, transport and evidence failures). Existing mstate
  codes take precedence over the defaults for new tools in the Go guide.
- Evidence and publication: exact-SHA gates/reviews/deposits, branch checks,
  dependency ancestry, configured seat pairings, claims, and no automatic git
  commit/merge/fetch/push. Existing authority state remains readable and reusable.

Record intentional differences as explicit owner decisions; passing tests by
loosening an invariant is not parity.

## Strangler sequence and acceptance gates

Each item uses a fresh worktree and an independent cross-family review before
landing. Each implementation brief names its seat, permissions and checks;
this plan does not dispatch those items.

1. Capture reference fixtures and add a test backend selector before changing
   behavior. Enumerate commands and their outputs, exits, side effects and fault
   checkpoints; record Linux/SSH prerequisites and tested source hashes.
2. Add the Go binary and pure config/schema validation, hashing and CLI help.
   A command dispatcher delegates whole unported commands to the pinned Python
   reference, using the same argv/config/env and exact exit status. Clearly
   expose the active implementation in installation metadata, without adding
   wire fields. This transitional build still requires Python.
3. Port reads, exports and cache, then the sstate/SSH adapters. A read command
   that creates lock directories must retain those documented side effects.
   Run each ported command through the parity harness before enabling it.
4. Port authority mutations and journal/recovery as an atomic dependency group.
   Do not let two runtimes own a single in-flight transaction. Persist formats
   stay compatible, and cutover happens only after incomplete journals and
   active attempts are reconciled. Exercise crash checkpoints in both directions.
5. Port artifact transfer/outbox and enqueue/decision evidence, then worker
   supervision/watchdog and stop/recover. Route an entire worker lifecycle to
   one implementation until all its subprocess entry points are ported.
6. Port installation/aliases and embedded templates. Remove Python fallback
   only when every command is Go and the complete parity matrix passes.
7. Stage a controlled host rollout with the same policy and source revision,
   reconcile active attempts first, verify installed hashes, and retain a tested
   rollback binary. Live changes require their own owner-approved adoption brief.

Python stays runnable as the reference through these stages. A partial Go
binary must never silently use Go for an unsupported mutation or reinterpret
an incomplete journal. Rollback is a controlled switch between compatible
implementations after verified stop/reconciliation, not simultaneous writers.

## Parity strategy

Refactor the existing `dsa-state/tests` harness to run the same scenarios against
BOTH implementations. Its direct Python API tests need a backend adapter that
can invoke the Go CLI/RPC; retain Python unit tests and expose the same fault
injection points through synthetic-only configuration. Do not count a suite
that still imports only Python as evidence for Go. Preserve all current
fixtures and add golden JSON, exit-status and resulting-state comparisons;
ignore only documented nondeterministic IDs/timestamps in comparisons, never
in checksums or identity bindings inside a run.

Run the full synthetic suite for Python and Go: DSA compatibility, Atlas custom
policy, invalid configs, contention/fencing, deadlines, crash/retry recovery,
process cleanup, uploads/outbox, exact-SHA evidence, agent_work scaffolding and
no-deposit completion. Add Go race tests and adapter tests for concurrency and
OS failures; run `go test ./...`, `go test -race ./...`, `go vet ./...`, and
static builds. Fuzz schema/path and journal inputs without production paths.

The two-host synthetic cycle must pass with Python/Python, Go/Go, Python
authority/Go worker and Go authority/Python worker. Pin the exact binaries,
configs, sstate revision and SSH keys in isolated test roots. Cover remote
claim/retry/heartbeat, competing local claim, run/upload/enqueue/decision,
stop and stale-holder rejection, plus interrupted transport and recovery.
Capture artifacts, exit files and host source hashes. Passing local tests
does not substitute for mixed-host acceptance. No live plan is a test fixture.

## Definition of done

Every CLI command and installation path runs as Go with no Python fallback.
Both-backend parity and the full mixed-host matrix pass, including crash and
supervision cases; reviews pass and evidence is saved. All authorized hosts
run the verified static Go binary and compatibility alias, with reconciled
state and a documented rollback procedure. Documentation and metadata name
the Go runtime. Remove Python runtime code or freeze it as an explicitly
versioned, read-only specification/fixture with its tests; it must no longer
be installed or required by workers. Keep the language exception documented
until those conditions are met.
