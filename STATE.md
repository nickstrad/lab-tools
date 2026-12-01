# Current state

Goal: provide the layered Perplexity CLI and optional HTTP server.
Spec: `/root/briefs/labtools-pplx-amendment-brief.md` (2026-12-01).
Status: amendment landed on main after Astra PASS; live smoke PASS. Publication verification is recorded in the external report.

Done:
- `1be63c54e1ec8da274b29c7c0f3335ed38513f0c`: fresh Sol built validated domain values, shared search service/client interface, Perplexity/CLI/HTTP adapters, `--api-key` override, server mode, documentation and tests.
- Astra reviewed the committed implementation and independently passed `go test ./...`, `go test -race ./...`, `go vet ./...`, build of `./cmd/pplx-search`, and whitespace checks. Review: `/root/runs/labtools-pplx-amend-review.md`.
- Unit coverage per layer, testing/quick contract properties, service/CLI fake-upstream integration, actual main subprocess test, and HTTP integration through a real random-port listener all pass.
- One live CLI query, `Go programming language documentation`, with `--json -n 3 --domain go.dev`, returned 3 results. Key sourced privately from the authorized environment file.

In progress: no implementation or agent runs remain. Coordinator publishes this checkpoint and verifies remote main and clean tree.
Next: verify publication in `/root/runs/labtools-pplx-report.md`, Amendment pass section. No further implementation planned.
Open decisions/blockers: none.
Resume: `/root/Software/lab-tools`, branch `main`; compare `git rev-parse HEAD` with `git ls-remote origin main`, and check `git status --short`. If publication was interrupted, push this reviewed main and complete the report. Sol exited 0; logs/result/exit are `/root/runs/labtools-pplx-amend-sol.*`.

Limitations: server is unauthenticated and defaults to localhost; external binding is explicit. Tests are offline; live smoke is separate.
Knowledge/scripts assessment: README and tests contain reusable design, operating guidance, and fixtures; no additional project knowledge or scripts needed.
