# Current state

Goal: add the general Browser Use Cloud v4 CLI and a standing Go coding guide.
Spec: `/root/runs/bu-cloud-tool/sol-brief.md`; Nick's 2026-12-01 bu-cloud brief.
Status: implementation complete in `bu-cloud-sol`, awaiting independent review and live smoke.

Done:
- Existing `pplx-search` is published on main (baseline `f419cc3cf02ffc45cbc724657c8e8d41ef4910c7`; prior publication evidence: `/root/runs/labtools-pplx-report.md`).
- `d85cbd29d71c20e41fa29cc2725ed37f1d4b3c81` added `bu-cloud/`: its own module, pure domain, provider adapter, service/client interface, CLI and executable. Commands: run, browsers list, browser start, browser stop.
- Added owned-run cancellation and browser stop cleanup on completion, cancellation, timeout and polling errors; standalone browser lifetime and output-failure cleanup; request deadlines, redirects rejected, UUID/response validation and redacted failures.
- Added per-layer tests, fake HTTP integration, real executable wiring and a read-only key-gated live list test. No live key loaded or used by builder.
- Added `GO-CODING-APPROACH.md`, tool README and root README pointer. API v4 has no maxSteps/run timeout field; documented rejection of --max-steps and local --timeout instead.

In progress: independent review and live smoke, owned by coordinator. Builder implementation and offline checks are complete.
Next:
1. Independently review committed `bu-cloud-sol` diff and offline checks.
2. Coordinator runs authorized live list + trivial timed run, then confirms/stops only smoke-owned browsers.
3. Address review findings; land only after passing review. Coordinator pushes main and writes `/root/runs/bu-cloud-tool/summary.md`.

Open decisions/blockers: no build blocker. Vendor schema cannot enforce a step cap or server run deadline; local deadline and model/search budget are documented. Lost creation responses can prevent ID-based cleanup; errors instruct inspection before retrying.
Resume: `/root/Software/lab-tools-bu-cloud-sol`, branch `bu-cloud-sol`; inspect git status/log. Builder result: `/root/runs/bu-cloud-tool/sol-result.md`. Coordinator owns orchestration; builder must not dispatch agents, source the real key, merge or push.
Validation: `go test ./...`, `go test -race ./...`, `go vet ./...`, CGO-disabled Linux amd64 and darwin arm64 builds, and `git diff --check` all passed. Test commands explicitly unset BROWSER_USE_API_KEY, skipping the read-only live test. Live validation pending.
Knowledge/scripts assessment: the new guide, README and tests cover the reusable project findings. No separate docs/knowledge or work-scripts additions warranted; no new VM findings for kb.
