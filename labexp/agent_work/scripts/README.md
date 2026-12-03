# scripts/

Reusable scripts, tools and harnesses for agents. Each one gets one line
below. Fix or delete broken scripts. A script changes coordinated data
only by calling the data's owning tool.

| Script | What it does / how to run | Last result | Author, date |
| --- | --- | --- | --- |
| `adversarial/` | Reusable `//go:build adversarial` per-wave Go attack harnesses (`wave1`..`wave4`); run via `make test-adversarial` or `go test -tags=adversarial -race -v ./agent_work/scripts/adversarial/...` | In progress (W1 & W2 catch-up running) | coordinator (Gemini 4 Neon), 2026-12-03 |
