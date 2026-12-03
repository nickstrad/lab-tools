# Pain points

One entry per incident, newest last:

`### YYYY-MM-DD — <short title> (<agent identity>)`
What happened, what it cost, the evidence (command/output), and a
suggested fix. Orchestrators review this file and either fix the problem,
file a question, or accept the friction with a stated reason.

## Entries

### 2026-12-03 — Parallel subagent approval timeouts on `sstate` and leading-env `go` commands (coordinator, Gemini 4 Neon)
During Wave 1 (`carbon-c01`) and Wave 2 (`carbon-c03`, `carbon-c04`), subagents hit 60s interactive approval timeouts when running `sstate` against `~/AI/shared_state/labexp` (outside the workspace) or running commands prefixed with env vars like `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...` (which do not match a narrow `command(go)` allowlist).
- **Cost:** Required sequential retries and coordinator fallback runs for `-race` / `vet`.
- **Mitigation applied:** Coordinator owns all `sstate` lease/state transitions so subagents remain strictly inside `/home/nick/Software/lab-tools`; documented `command(*)` / `Shift+Tab` / `--dangerously-skip-permissions` in `kb/data/agy-permissions.md` and `~/AI/data/agy-permissions.md`.

### 2026-12-03 — `go.mod` contention across concurrent Wave 2 agents (coordinator, Gemini 4 Neon)
Concurrent Go subagents adding different dependencies (`gopkg.in/yaml.v3` vs `go.opentelemetry.io/otel`) in parallel would collide on `labexp/go.mod` and `go.sum`.
- **Mitigation applied:** Coordinator pre-added approved wave dependencies during the Wave 1 review pass, forbade subagents from editing `go.mod`/`go.sum`, and ran `go mod tidy` during the Wave 2 review pass — zero merge conflicts.

### 2026-12-03 — `internal/runner/local` race test latency (~42s under `-race`) (coordinator, Gemini 4 Neon)
`TestPropertyLoopSeedExecutionAndAtomicResults` spawns the compiled test binary repeatedly as a helper subprocess; under `-race`, each subprocess startup adds race-detector overhead (~42s total vs 1.5s non-race).
- **Suggested fix:** Keep `testing.Short()` or bounded iteration count when running `-race` if CI latency grows, while preserving full iterations in standard `go test`.
