# Current state

Goal: add a standalone Perplexity search CLI in `pplx-search/`.
Spec: user-provided “Brief — lab-tools: a general Perplexity search tool in Go” (2026-12-01).

Status: Sol implementation complete; ready for Astra review and live smoke check.

Done (this implementation commit): CLI, offline HTTP tests, README instructions,
and binary ignore rule. Passed in `pplx-search/`: `go test ./...`,
`go test -race ./...`, `go vet ./...`, and `go build`.
In progress: nothing running; review/smoke/landing belong to Astra.
Next: Astra reviews the diff, confirms `search_domain_filter` against the source
adapter, performs the authorized live smoke check, and handles landing.
Open decisions/blockers: no build blockers. The source adapter is outside the
builder's permitted worktree, so its domain field was not independently read.
Resume: use `/root/Software/lab-tools/agent-work/sol-build`; inspect git status
and the latest `pplx-search:` commit. No background runs are used.

Durable knowledge/scripts assessment: none beyond the shipped README and tests;
no separate reusable material or knowledge commit is needed.
