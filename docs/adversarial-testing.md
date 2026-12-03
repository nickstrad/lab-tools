# Adversarial Testing & Mutation Testing Approach

> **Status:** Living engineering playbook (v1, 2026-12-03). Iterate on this document as harnesses catch real bugs or reveal diminishing returns.

---

## 1. Philosophy: Assume Hostile Inputs, Hostile Dependencies, and Flawed Assumptions

Unit and specification tests prove that code works as designed. **Adversarial testing** tries to *break* the design: finding unhandled edge cases, concurrency races, sandbox escapes, resource exhaustion, partial-write corruption, and broken failure handling *before* long-running unattended jobs expose them.

**Core workflow (per wave / per milestone):**
1. **Build wave lands** with normal unit, specification, property, and integration tests.
2. **Adversarial red-team pass** runs independently against the wave's boundaries (and catches up on prior waves if none exists yet).
3. **Harnesses live in `<tool>/agent_work/scripts/adversarial/`** so they are reusable, extendable by future agents, and cleanly separated from production binaries.
4. **Findings fold back immediately:** every real defect discovered becomes (a) a fix in production code, (b) a passing regression test, and (c) a brief note in `agent_work/pain-points/PAIN-POINTS.md` if it reflects a systemic class of mistake.
5. **Promote selectively:** once an adversarial test stabilizes, runs fast, and guards a permanent invariant, promote it into the package's normal `*_test.go` suite; keep heavy stress/fault/soak harnesses in `agent_work/scripts/adversarial/`.

---

## 2. Where Adversarial Harnesses Live (and Why)

Store reusable adversarial scripts and Go harnesses inside the tool's own workbench:

```text
<tool>/agent_work/
├── scripts/
│   ├── README.md                 # index: what each harness attacks, how to run, last result
│   └── adversarial/
│       ├── harness_test.go       # shared helpers (//go:build adversarial)
│       ├── wave1_adversarial_test.go
│       ├── wave2_adversarial_test.go
│       └── ...
└── pain-points/
    └── PAIN-POINTS.md            # systemic findings & friction
```

### Build-Tag Pattern for Go Repos (`//go:build adversarial`)
- In Go, a separate `go.mod` cannot import `<tool>/internal/...` packages.
- Putting adversarial Go harnesses in `<tool>/agent_work/scripts/adversarial/` with `//go:build adversarial` solves both constraints:
  - Normal `go build ./...` and `go test ./...` completely ignore them (zero impact on binary size or fast inner-loop tests).
  - Running `go test -tags=adversarial -race -count=1 -v ./agent_work/scripts/adversarial/...` (or `make test-adversarial`) lets the harness attack `internal/` boundaries directly.
- Non-Go shell/Python/DuckDB harnesses live alongside in `agent_work/scripts/` and are indexed in `agent_work/scripts/README.md`.

### Promotion Criteria (Workbench → Core Test Suite)
Promote an adversarial check into standard `*_test.go` when **all** hold:
- It caught a real bug or guards a security/durability boundary (e.g., SQLite sandbox breakout, symlink escape, `int64` overflow, goroutine leak).
- It is deterministic, offline, and runs in `< 200ms` (even under `-race`).
- It rarely changes as implementation details evolve.

Keep heavy concurrency storms, multi-second timeout/drip-feed harnesses, and large-payload stress tests in `agent_work/scripts/adversarial/`.

---

## 3. High-Leverage Attack Catalog (by Layer)

Focus effort where real bugs hide:

| Layer / Surface | High-Leverage Adversarial Vectors |
| --- | --- |
| **Domain & Math** | `int64`/`uint64` overflow (`MaxInt64`, `MinInt64`, `0`, `-1`), `NaN`/`±Inf`, NUL bytes, invalid UTF-8, CRLF/control-char injection, degenerate empty/single-element/huge slices, percentile/clamping edge cases. |
| **SQLite & Storage** | 16–32 goroutine mixed read/write storms (`SQLITE_BUSY`, lost updates, double leases); read-only `Query()` sandbox breakouts (`; DROP`, `ATTACH`, `PRAGMA`, `VACUUM INTO`, comment-obfuscated writes, infinite `WITH RECURSIVE` timeout bombs); trigger bypass probes; abrupt close/WAL recovery + `PRAGMA integrity_check`. |
| **Config, Templates & Parsers** | YAML anchor/alias ("billion laughs") bombs, multi-document YAML smuggling, unknown-field smuggling, oversized files (`>1 MiB`), unknown/nested/piped template expressions, path traversal (`../`, `\..\`, absolute paths, symlinks), multi-MiB newline-free lines (scanner token-too-long bombs), truncated/interleaved NDJSON, ANSI/control chars in replay lines. |
| **Network, OTLP & External Calls (*Release It!*)** | Drip-feeding 1 byte/sec servers hanging past deadline, HTTP 500/429 returning fake secrets/tokens in body (verify redaction!), redirect loops (`302`), 20+ MiB error response body bombs, abrupt TCP resets, concurrent record/flush/close races, high-cardinality label smuggling. |
| **Process, Runner & OS Boundaries** | Shell metacharacter argv payloads (`$(touch ...)`, `; rm`, backticks) proving zero shell interpretation; `SIGTERM`-ignoring grandchildren verifying `-pgid` `SIGKILL` leaves zero orphans; multi-MiB stdout/stderr flood verifying bounded buffers; symlink escapes inside writable workspaces / artifact export paths; cancellation mid-loop verifying atomic `result.json`. |
| **Schedulers, Queues & State Machines** | Pathological bin-packing (999 tiny items + 1 high-priority exclusive + unfittable giant items + starving repo), lease expiry & takeover races, circuit-breaker edge cases (infra errors vs identical/alternating failure fingerprints), retention GC symlink traversal & unique-failure-fingerprint preservation under tight disk caps. |
| **K8s & Multi-Phase Scenarios** | Malformed/truncated `kubectl` JSON, stuck `Pending`/`CrashLoopBackOff`/`OOMKilled`/`Evicted`, Job disappearing mid-poll, cancellation while `kubectl apply` hangs, extreme slug/DNS-1123 collisions, cancellation mid-network-isolation verifying `NetworkPolicy` cleanup runs with a fresh cleanup context. |
| **CLI & HTTP APIs** | Oversized POST bodies, malformed JSON/Content-Type, wrong HTTP methods (`405`), overload/backpressure (`429`/`503`) without goroutine leaks, empty-collection JSON (`[]`, never `null`), exit-code contract verification (`0`/`1`/`2`/`3`). |

---

## 4. When to Push Back or Skip

Adversarial testing is a leverage tool, not busywork. Explicitly **skip or keep lightweight** when:
- **Static declarative files** (e.g., Grafana dashboard JSON, simple YAML manifests): validate schema/JSON syntax and cross-check referenced metric names against code constants rather than inventing synthetic Go attack tests.
- **Trivial getters/DTOs/generated code:** do not write adversarial tests for boilerplate structs with no branching or state transitions.
- **Destructive live-cluster / host-wide chaos in automated unit runs:** never run real pod-kills, fork-bombs, or disk-fillers against a live host inside `go test`; attack those boundaries offline via hostile fakes (`Kubectl`, `httptest`, temp dirs) and reserve live fault tests for explicit, scoped *Release It!* scenarios.

---

## 5. Mutation Testing

Unit, property, and adversarial tests can achieve 90%+ line coverage while still missing weak assertions (tests that *execute* code without *verifying* its behavior). **Mutation testing** measures test-suite strength by automatically introducing small syntactic faults (**mutants**) into production code and verifying that tests fail (**kill** the mutant).

### High-Value Mutation Operators
Focus mutation testing on decision-heavy packages (validation, state machines, parsers, bin-packing schedulers, budget/overflow math, circuit breakers, hostguard admission, SQLite query sandboxing):
- **Conditionals & boundaries:** `<` ↔ `<=`, `>` ↔ `>=`, `==` ↔ `!=`, negating `if` guards (catches off-by-one bugs and missing boundary tests!).
- **Arithmetic & logic:** `+` ↔ `-`, `*` ↔ `/`, `&&` ↔ `||` (catches budget/seed-range math gaps).
- **Return/statement mutations:** early return, dropping error checks, flipping boolean constants (`true` ↔ `false`).

### Practical Execution in Go
1. **Tooling:** Use a Go mutation runner such as [`gremlins`](https://github.com/go-gremlins/gremlins) (`gremlins unleash ./internal/domain ./internal/engine`) or targeted manual/scripted mutant probes in `agent_work/scripts/` when `gremlins` is not installed.
2. **Scope narrowly:** Run mutation testing **per critical package or diff**, never blindly across the whole repo (logging, CLI flag wiring, and string formatting produce noisy low-value mutants).
3. **Triage surviving mutants ruthlessly:**
   - **Real gap** (missing boundary test, weak assertion, missing error check): add a targeted specification or property test to kill it.
   - **Equivalent mutant** (syntactic change with identical observable semantics, e.g., `<=` vs `<` when equality is impossible): document briefly and move on — never contort production code just to chase 100%.
   - **Dead / unreachable code:** simplify or remove the unreachable branch!
4. **Target bar (pragmatic):** Aim for **≥ 80–85% killed non-equivalent mutants** on core algorithmic/security packages (`domain`, `parser`, `hostguard`, `engine/scheduler`, `engine/refill`, `store/query`), and treat *any* surviving mutant on a security/sandbox/budget guard as a must-fix defect.

---

## 6. Agent Execution Checklist

When tasked with an adversarial or mutation pass on a wave:
1. Read the wave's source code and normal tests first to find assumptions the author took for granted.
2. Write targeted, fast, deterministic harnesses in `<tool>/agent_work/scripts/adversarial/waveN_adversarial_test.go` (`//go:build adversarial`).
3. Run with `-tags=adversarial -race -count=1`.
4. Do **not** silently weaken an adversarial test to make it pass: if a real bug surfaces, report the exact file, line, reproducer, severity, and fix recommendation so the coordinator folds the fix in and re-verifies the harness green.
5. Update `<tool>/agent_work/scripts/README.md` with the harness index line and last run result.
