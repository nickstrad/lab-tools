# aiusage state

Goal/spec: `/root/briefs/ai-usage-brief.md`, including cloud Addendum and Named
additions. Survey, source links and blockers: [README.md](README.md).

Status: Antigravity row fix on branch `aiusage-antigravity-path` (2026-12-27,
stacked on `aiusage-openai`, unmerged, unreviewed): `command.Resolve` falls back
to `~/.local/bin` and `/root/.local/bin` when `agy`/`muse` are not on PATH, so
minimal-PATH report jobs show the Antigravity rows again. Next: review, merge
after `aiusage-openai`. Muse still reports `server_sent_no_usage` even with a
full PATH; that is a separate Muse-side gap.
Previous: OpenAI org API spend row added on branch `aiusage-openai` (2026-12-27,
unmerged, unreviewed): `internal/openai` (Costs API, month-to-date vs recorded
$100 limit), `OPENAI_ADMIN_KEY` in config, live check $5.39. Next: review, then
merge to main. Earlier baseline: Astra final tweak pass PASS on `feat/ai-usage`
(merged to main).
Implementation 7937850 is pushed to origin; this commit records the handoff.
Reviewed baseline: adfc482, including AI implementation a66dce3 and cloud
implementation 8d33809. Working tree: `/root/Software/lab-tools-astra-aiusage`.

Review covers all seven adapters, offline billing-gap registrations, credential
loading, bounded HTTP/subprocess I/O, redacted failures and README accuracy.
Small fixes: explicit missing Codex weekly row; consistent epoch reset handling;
safe OpenRouter display-label fallback; credential-file close-error handling;
more precise GitHub/Perplexity blockers and ElevenLabs output documentation.
Regression tests cover the changed behavior; removed an unused Codex fixture.
No secret values were printed or added. No fresh authenticated API calls in this
pass; Sol's 2026-12-09 live evidence remains recorded in README. Browser Use and
ElevenLabs public response contracts rechecked against official documentation.

Validation: unit and race suites, vet, parser fuzzing (13,861 executions), gofmt,
diff check and CGO-free Linux amd64/macOS arm64 builds passed.
Next: Twin owns merge to main. No further review/fix work is pending.
No new integration or credential work is required for this tweak pass. Remaining
provider gaps need the credentials or verified schemas described in README.

Resume: inspect git status and this file in the worktree above; run checks from
`aiusage/`. No detached agents or running test/build processes. Findings are
captured in README/tests; no additional knowledge entry
or reusable script is needed. VM kb searches failed before allocating IDs due
to missing configuration; the corpus was not opened.
