# aiusage

Read-only usage reporter for AI subscriptions and the configured OpenRouter key.
Survey performed on vm-1 on 2026-12-09, before implementation. No model calls,
credential refreshes, account changes or paid API requests were made.

## Survey and gaps

| Provider | Route and authentication | Fields and live result |
| --- | --- | --- |
| OpenRouter | Official `GET https://openrouter.ai/api/v1/key`, bearer `OPENROUTER_API_KEY` (found in `~/Software/.secrets/yt-transcribe.env`). Uses the current-key route rather than the older `/auth/key` alias. | Live: credit cap, cap remaining, lifetime and period usage, reset cadence. Monthly cap was $230, remaining $218.6186108; lifetime usage $228.19882514 differs from monthly usage $11.3813892. Display cap consumption as `limit - limit_remaining`, never lifetime usage against a monthly cap. |
| Anthropic / Claude | Internal subscription `GET https://api.anthropic.com/api/oauth/usage`, bearer `claudeAiOauth.accessToken` from `~/.claude/.credentials.json`, `anthropic-beta: oauth-2025-04-20`. Unofficial API fallback; verified live. | Weekly utilization (4%, precise field 3.3%) and RFC3339 reset; five-hour and model-specific meters null. Reporter uses `utilization`, matching the ordinary meter, and reports absent standard windows as unavailable. |
| OpenAI / Codex | First-party CLI backend `GET https://chatgpt.com/backend-api/wham/usage`, bearer `tokens.access_token` and `ChatGPT-Account-Id` from `~/.codex/auth.json`. Internal endpoint used by the open-source CLI; not a public usage API. | Live primary window was weekly (`limit_window_seconds=604800`), 20% used, Unix reset; secondary null. Window duration determines scope, not primary/secondary position. |
| Google / Antigravity | Official CLI fallback `agy usage --json`; CLI owns Google subscription auth. | Live `command.data.groups[].buckets[]`: `remaining_fraction`, `window`, `reset_time`; weekly and 5h buckets for Gemini and Claude/GPT groups. Some unused buckets return epoch reset: display unknown. No model turn (num_turns=0). |
| Muse | Installed CLI `muse usage --json` (help: “no model turn”), existing subscription login. | Live schemaVersion=1, allowance=null, reason=server_sent_no_usage. This is unavailable, not zero consumption or unlimited allowance. |

### Gaps

- **Muse numeric allowances:** the server supplied none, even on a second read-only check.
  A non-null documented or verified allowance schema is needed before implementing
  numeric extraction. The adapter recognizes the verified no-data response and
  flags any future non-null schema for verification; it never guesses field names.
- **Absent Claude/Codex windows:** neither account currently exposes a five-hour
  meter. The server must supply it; no local token counter reconstructs the quota.
  Claude model-specific windows are supported if returned but were null live.
- **Subscription absolute limits:** Claude, Codex and Antigravity supply utilization,
  not an absolute token/dollar budget. Their limit column is a normalized 100%,
  not a promised number of requests. Remaining is derived as 100 minus used.
- **OpenRouter exact reset timestamp:** current-key metadata exposes a cadence
  (`monthly`), not the next timestamp. Display cadence separately in JSON and in
  the reset column; no inferred date. An uncapped key has unknown limit/remaining.
- **API billing outside these subscriptions:** no Anthropic admin or OpenAI org
  admin key was found among environment names or the existing secrets-file key
  names. Admin organization usage APIs require suitable credentials/roles and
  measure API usage rather than the personal subscription pools. Implementing
  those separate billing scopes needs an owner request and supplied admin auth.
  A Gemini Developer API key likewise does not expose Antigravity subscription quota.
- **Stability/auth:** Claude and Codex internal routes may change. Expired or
  rejected credentials are unavailable with HTTP status; use the owning CLI to
  sign in. The reporter never refreshes or rewrites credentials. Antigravity and
  Muse require their CLI on PATH and an existing login; no dashboard scraping.

Sources: [OpenRouter current-key contract](https://openrouter.ai/docs/api/api-reference/api-keys/get-current-api-key),
[Claude organization usage API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api),
[Codex first-party backend client](https://github.com/openai/codex/blob/main/codex-rs/backend-client/src/client/rate_limit_resets.rs),
[Antigravity usage CLI](https://antigravity.google/docs/cli/commands/usage/),
[Muse authentication](https://dev.meta.ai/docs/muse-code/auth), plus installed CLI
help and live allowlisted response fields. Claude's internal response shape and
Muse's no-data shape were verified live, not taken from a public API contract.

The required VM knowledge-store search could not run: the installed `kb` expects
`.kb/kb.toml`, absent in both the global location and `/root/Raw/knowledge`.
No search ID was allocated, so feedback could not be recorded. The corpus was
not opened. Project findings are recorded here rather than in the VM store.

## Install and run

Requires Go 1.26 to build, plus `agy` / `muse` on PATH for their rows. Verified
with agy 1.5.27 and Muse 1.4.28. Missing CLIs leave the other providers working.

```sh
cd aiusage
go build -o /tmp/aiusage ./cmd/aiusage
# Or install to your Go binary directory:
go install ./cmd/aiusage

# Read the existing file without executing shell code:
AIUSAGE_SECRETS_FILE="$HOME/Software/.secrets/yt-transcribe.env" \
  OPENROUTER_KEY_NAME=vm-1 /tmp/aiusage
AIUSAGE_SECRETS_FILE="$HOME/Software/.secrets/yt-transcribe.env" \
  OPENROUTER_KEY_NAME=vm-1 /tmp/aiusage --json
```

`OPENROUTER_API_KEY` in the environment takes precedence over the optional
`AIUSAGE_SECRETS_FILE`. That file accepts literal `NAME=value`, `export NAME=value`,
and matching single/double quotes. It performs no expansion, command execution
or sourcing; use literal values without trailing comments. No file is scanned
implicitly. `OPENROUTER_KEY_NAME` is only a display label (default `configured key`),
not an API-selected key or a verified key identity. The live key above was the
existing configured credential; `vm-1` is its owner-provided name.

Claude credentials come from `${CLAUDE_CONFIG_DIR:-$HOME/.claude}/.credentials.json`;
Codex credentials from `${CODEX_HOME:-$HOME/.codex}/auth.json`. Only their existing
OAuth access tokens are read. macOS keychain-only Claude auth is a gap for this
file-based adapter: no keychain extraction is attempted. The owning CLI must
provide a supported credential file for this adapter. Secrets never appear in
flags, logs or output; error bodies, transport diagnostics and subprocess stderr
are discarded. Tokens are sent only to fixed provider HTTPS endpoints, with
redirects rejected. CLI processes inherit the existing environment and own auth.

The table has provider, scope/key, used, limit, remaining, reset and status/reason.
Percent limits are normalized to 100%. USD is key-cap consumption (or lifetime
usage for uncapped keys). `—` means unknown. Reset is an upstream timestamp, reset
cadence, or unknown; epoch sentinel times are unknown. No estimate is made from
local token logs. JSON is an array of validated rows with `provider`, `scope`,
`unit` (`USD` / `percent` / empty), `used`, `limit`, `remaining`, `reset_at`,
`reset_cadence`, `status`, `reason`. Unknown numbers are null and unknown strings
are empty. Available and unavailable rows may coexist for a single provider.

Each provider has a 15-second budget; HTTP and CLI requests have 12-second
budgets. Requests run sequentially, at most five providers, with no retries or
polling. HTTP bodies, credential files and CLI stdout are bounded to 1 MiB;
Antigravity groups/buckets also have fixed bounds. Ctrl-C/SIGTERM cancels work
and subprocesses. A completed report exits 0 even if all providers are unavailable;
invalid flags/arguments exit 2, cancellation or output failure exits 1. Help reads
no credentials and makes no requests. This command never falls back to a paid
model call or enables API billing.

Only ordinary Codex subscription windows and Claude standard/Sonnet/Opus windows
are parsed. Extra Codex model pools, credit balances, code-review quotas and Claude
extra-usage billing are outside this report and were not populated in the live
survey. Extending those scopes needs a documented or verified response and tests.

## Structure and verification

Per-tool standard-library Go module. `internal/domain` owns immutable validated
rows, `internal/report` owns provider isolation and deadlines, individual provider
packages parse wire formats, `httpfetch` / `command` bound I/O, `config` resolves
credentials, `cli` renders output, and `cmd/aiusage` wires these together. Compared
with the search reference, there is no query, HTTP server, logging subsystem or
retry loop: this is a read-only one-shot report with no need for them. Provider
errors are returned as unavailable rows so partial reports remain useful.

Offline tests use synthetic payloads, fake local HTTP servers and temporary CLI
scripts; they need no credentials, network access or spending. They cover every
implemented parser (including Muse's verified no-data shape), missing/null and
invalid values, weekly-only Codex responses, conservation of percentage headroom,
provider failure isolation, configuration precedence, executable wiring, CLI
syntax/rendering, cancellation, redirects, oversized output and redaction.

```sh
go test ./...
go test -race ./...
go vet ./...
go test ./internal/cli -run '^$' -fuzz FuzzParsers -fuzztime 3s -parallel 2
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/aiusage-linux ./cmd/aiusage
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o /tmp/aiusage-macos ./cmd/aiusage
```

Live verification is opt-in: run the examples with your existing credentials.
The initial binary smoke returned OpenRouter credit numbers, Claude weekly
percent/reset, Codex weekly percent/reset, all four Antigravity buckets, and Muse's
explicit unavailable reason. No secrets are included in fixtures or snapshots.
