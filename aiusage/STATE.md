# aiusage state

Goal/spec: `/root/briefs/ai-usage-brief.md`; route survey and gaps are in
[README.md](README.md). Built from origin/main f1b32d5 on `feat/ai-usage`.

Status: build complete; ready to commit and publish for Astra's separate tweak pass.

Done: Go CLI with table/JSON, isolated provider adapters, bounded/redacted I/O,
immutable rows, literal secrets-file reader and offline tests. Live JSON smoke
returned OpenRouter USD cap/headroom, Claude weekly utilization/reset, Codex weekly
utilization/reset, four Antigravity buckets, Muse no-data unavailable. A later
table smoke hit a Codex network timeout and still printed every other provider.

Validation: unit suite, race suite, vet, gofmt, diff check, 3-second parser fuzz
campaign (372 executions), CGO-free Linux amd64 and macOS arm64 builds passed.
Tests require no real credentials or spending.

Next: commit and push branch; Twin dispatches Astra and owns landing. No merge or
independent review chain in this build, per the brief. Muse numeric allowance,
absent five-hour windows and exact OpenRouter reset time remain documented gaps.

Resume: `/root/Software/lab-tools-ai-usage`, branch `feat/ai-usage`. No detached
build agents; checks have exited. Run tests from `aiusage/`. README/tests already
capture durable project findings; no extra knowledge entry or reusable script
was needed.
