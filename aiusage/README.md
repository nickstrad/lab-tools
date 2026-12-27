# aiusage

Read-only reporter for AI subscriptions, the configured OpenRouter key, and cloud
billing/credit balances. Cloud addenda survey completed on vm-1 on 2026-12-09.
Survey performed on vm-1 on 2026-12-09, before implementation. No model calls,
credential refreshes, account changes or paid API requests were made.

## Survey and gaps

### AI providers (existing build)

| Provider | Route and authentication | Fields and live result |
| --- | --- | --- |
| OpenRouter | Official `GET https://openrouter.ai/api/v1/key`, bearer `OPENROUTER_API_KEY` (found in `~/Software/.secrets/yt-transcribe.env`). Uses the current-key route rather than the older `/auth/key` alias. | Live: credit cap, cap remaining, lifetime and period usage, reset cadence. Monthly cap was $230, remaining $218.6186108; lifetime usage $228.19882514 differs from monthly usage $11.3813892. Display cap consumption as `limit - limit_remaining`, never lifetime usage against a monthly cap. |
| Anthropic / Claude | Internal subscription `GET https://api.anthropic.com/api/oauth/usage`, bearer `claudeAiOauth.accessToken` from `~/.claude/.credentials.json`, `anthropic-beta: oauth-2025-04-20`. Unofficial API fallback; verified live. | Weekly utilization (4%, precise field 3.3%) and RFC3339 reset; five-hour and model-specific meters null. Reporter uses `utilization`, matching the ordinary meter, and reports absent standard windows as unavailable. |
| OpenAI / Codex | First-party CLI backend `GET https://chatgpt.com/backend-api/wham/usage`, bearer `tokens.access_token` and `ChatGPT-Account-Id` from `~/.codex/auth.json`. Internal endpoint used by the open-source CLI; not a public usage API. | Live primary window was weekly (`limit_window_seconds=604800`), 20% used, Unix reset; secondary null. Window duration determines scope, not primary/secondary position. |
| Google / Antigravity | Official CLI fallback `agy usage --json`; CLI owns Google subscription auth. | Live `command.data.groups[].buckets[]`: `remaining_fraction`, `window`, `reset_time`; weekly and 5h buckets for Gemini and Claude/GPT groups. Some unused buckets return epoch reset: display unknown. No model turn (num_turns=0). |
| Muse | Installed CLI `muse usage --json` (help: “no model turn”), existing subscription login. | Live schemaVersion=1, allowance=null, reason=server_sent_no_usage. This is unavailable, not zero consumption or unlimited allowance. |
| OpenAI API (org) | Official Costs API `GET https://api.openai.com/v1/organization/costs?start_time=<1st of month, America/Chicago>&bucket_width=1d&limit=31`, bearer read-only Admin key `OPENAI_ADMIN_KEY`; follows `next_page` (bounded). Added 2026-12-27 on owner request. | Daily USD buckets summed into month-to-date spend (live $5.39 on 2026-12-27). The API has no balance or limit route, so the $100/month organization limit is the recorded constant `openai.MonthlyLimitUSD` (update it by hand if the owner changes the limit). Percent used is in the reason column; reset is the next Chicago month start. Buckets are daily, so the first bucket boundary may not align exactly with Chicago midnight. |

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
- **API billing outside these subscriptions:** OpenAI org API spend is now
  reported (see the OpenAI API row above). No Anthropic admin key was found among environment names or the existing secrets-file key
  names. Admin organization usage APIs require suitable credentials/roles and
  measure API usage rather than the personal subscription pools. Implementing
  those separate billing scopes needs an owner request and supplied admin auth.
  A Gemini Developer API key likewise does not expose Antigravity subscription quota.
- **Stability/auth:** Claude and Codex internal routes may change. Expired or
  rejected credentials are unavailable with HTTP status; use the owning CLI to
  sign in. The reporter never refreshes or rewrites credentials. Antigravity and
  Muse require their CLI and an existing login; no dashboard scraping. The CLI
  is looked up on PATH, then in `$HOME/.local/bin` and `/root/.local/bin`, so
  scheduled jobs with a minimal PATH still find it.

Sources: [OpenRouter current-key contract](https://openrouter.ai/docs/api/api-reference/api-keys/get-current-api-key),
[Claude organization usage API](https://platform.claude.com/docs/en/manage-claude/usage-cost-api),
[Codex first-party backend client](https://github.com/openai/codex/blob/main/codex-rs/backend-client/src/client/rate_limit_resets.rs),
[Antigravity usage CLI](https://antigravity.google/docs/cli/commands/usage/),
[Muse authentication](https://dev.meta.ai/docs/muse-code/auth), plus installed CLI
help and live allowlisted response fields. Claude's internal response shape and
Muse's no-data shape were verified live, not taken from a public API contract.

### Cloud billing addenda

Inventory inspected **names only** in `/root/Software/.secrets/` and the process
environment. JSON files were inspected by field path; `key-doc.txt` by provider/
key labels. Credentials were consumed privately for the read-only live probes.
No secrets, emails, invoice URLs or raw account responses are stored in fixtures.

| Local source | Names relevant to this survey |
| --- | --- |
| `jobsearch.env` | `PERPLEXITY_API_KEY`, `BROWSER_USE_API_KEY`; `JOBSEARCH_*` limits are application policy, not upstream allowance |
| `c4-video.env` | `ELEVENLABS_API_KEY`, `ELEVENLABS_VOICE_ID`, `YOUTUBE_CLIENT_ID`, `YOUTUBE_CLIENT_SECRET`, `YOUTUBE_REFRESH_TOKEN` |
| `c4-video-gdrive.env` | `GDRIVE_CLIENT_ID`, `GDRIVE_CLIENT_SECRET` |
| `gdrive-credentials.json`, `youtube-credentials.json` | OAuth `installed.client_id`, `client_secret`, `project_id`, endpoint/redirect fields; not Cloud Billing credentials |
| `gemini-neon.env`, `yt-transcribe.env`, `key-doc.txt` | Gemini/Google API-key names/labels and `OPENROUTER_API_KEY`; **Neon here is the Gemini agent seat, not neon.tech** |
| Process environment | No cloud billing key/token names. Local PostgreSQL connection names do not identify a cloud billing account. |
| Existing GitHub CLI login | `~/.config/gh/hosts.yml`; authenticated API worked. Scopes: `admin:public_key`, `gist`, `read:org`, `repo`; no `user`. |

No Vercel, Cloudflare/R2, turbopuffer, Neon database, Render, Convex, Infisical,
DigitalOcean, AWS or other hosting credential name was found in these sources.
Known Vercel/Wrangler/Neon/Infisical/doctl/AWS/Google ADC credential files were
also checked for existence; none checked was present. This is a bounded inventory,
not a claim about every file on disk. `infisical` and `lab-secrets` are absent from
PATH, and the documented machine-identity directory is absent. The runbook's
Infisical `prod:/shared` Cloudflare/R2/rclone keys describe **nickstradlab**; they
are not available vm-1 credentials. No remote export or new login was attempted.

| Platform | Route, data shape and auth | Live result / blocker |
| --- | --- | --- |
| **Browser Use — live** | Official `GET https://api.browser-use.com/api/v2/billing/account`, `X-Browser-Use-API-Key: BROWSER_USE_API_KEY`. Numeric `totalCreditsBalanceUsd`, `monthlyCreditsBalanceUsd`, `additionalCreditsBalanceUsd`; optional `planInfo.subscriptionCurrentPeriodEnd`. | HTTP 200 with `jobsearch.env` key. Implemented three USD **remaining balance** rows. Live monthly balance zero, top-up positive, period end null. Used/cap unknown; no lifetime spend or invoice line items. Billing is documented on v2 even though agent runs use v4. |
| **ElevenLabs — live (inventory addition)** | Official `GET https://api.elevenlabs.io/v1/user/subscription`, `xi-api-key: ELEVENLABS_API_KEY`. `character_count`, `character_limit`, `next_character_count_reset_unix`; `current_overage.amount` string/currency; nullable `next_invoice.amount_due_cents` and billing cadence. | HTTP 200 with `c4-video.env` key. Implemented quota in **credits** (legacy wire name “characters”), remaining/reset, and separate USD current overage. Live overage zero, next invoice null, monthly cadence. Optional upcoming invoice parsing is documented/tested, not live verified. Overage excludes base subscription fee; no price estimate. |
| **Vercel — gap** | Official `GET https://api.vercel.com/v1/billing/charges?teamId=…&from=…&to=…`, bearer token with permitted team role. FOCUS 1.3 JSONL daily service/charge records: usage, effective/billed costs and billing/charge period dates. First-party CLI also exposes billing usage. | No token/team scope found; cannot verify spend. Supply team-authorized token and team ID, then verify streamed response. Integration invoice-submission routes are not account-spend reads. |
| **Cloudflare — gap** | Official `GET /client/v4/accounts/{account_id}/billing/history`, bearer token with `Billing Read` or `Billing Write`: dated amounts, currency, amount-to-pay, invoice references/status. `/billing/credits` and `/billing/unpaid-invoice` expose credits/unpaid amounts. GraphQL analytics covers selected product usage, not a complete invoice. | No local account ID/token. R2 S3 credentials alone do not authorize billing; remotely documented R2 API token has no locally verified billing permission. Supply account ID and Billing Read token; separately scope product analytics. No live request possible. |
| **turbopuffer — gap** | Public API/OpenAPI covers regional namespaces, metadata and per-request billable usage with bearer API key. Account usage is in the dashboard. No account-wide billing/invoice route found in surveyed public API. | No local key or documented account-spend shape. Needs supported billing API or owner-provided export. Namespace size/single-query bytes are not monthly spend; no billable query made. |
| **Neon (neon.tech) — gap** | Official `GET https://console.neon.tech/api/v2/consumption_history/v2/projects` and branch variant: cursor-paginated hourly/daily/monthly invoice-aligned consumption (compute-unit seconds, storage byte-months, network bytes, extra branches). Bearer Neon personal/org key with org scope; supported paid plans. | No Neon API key/org credential. `gemini-neon.env` cannot authenticate here. Supply Neon key with access and verify plan eligibility. Consumption units alone are not a USD invoice/credit balance. No live request possible. |
| **Render — gap** | Public `https://api.render.com/v1` OpenAPI exposes CPU/memory/bandwidth/disk/resource metrics with bearer API-key permissions. No account invoice/current-spend/balance route found in that spec. Billing/plan usage is in dashboard. | No Render key. Metric times public rate is not an authoritative bill. Needs supported billing API/export and authorized credential. No live request possible. |
| **Convex — gap** | Public Management API provisions/manages projects and deployments using personal/team/OAuth management tokens. Team dashboard supplies daily resources, spending limits, upcoming/past invoices. No public account-spend route found in surveyed management reference. | No local management token. Deployment keys are not automatically team billing credentials. Needs supported billing API/export and authorized team token. No live request possible. |
| **Infisical — gap** | Cloud US `https://app.infisical.com`; `/api/docs/json` covers organization/project/identity APIs. No organization billing/plan/invoice route found in that OpenAPI. Dashboard provides plan/identity usage. | No local CLI, identity files or `INFISICAL_TOKEN`; no authenticated check. Runbook project `nick_strad_software` does not authorize org billing, nor does project Viewer access. Needs supported API/export and billing-authorized org credential. Do not infer $0 from old free-plan note. |
| **GitHub — gap (live auth/blocker check)** | Official `GET /users/{username}/settings/billing/usage`: dated product/SKU quantities, units, gross/discount/net amounts; `/settings/billing/premium_request/usage` covers Copilot premium requests. Enhanced billing eligibility and fine-grained `Plan: read` (or appropriate classic user scope). | `/user` succeeded; both billing routes returned **HTTP 404** with existing `gh` token, which lacks `user` scope. Could be permissions/platform eligibility, not zero spend. Needs eligible account and billing-authorized token with successful read. No scope escalation/auth refresh. |
| **Perplexity — gap (live auth/blocker check)** | Ordinary API key serves inference/search; API Portal supplies billing/balance/API usage. Separate official `GET https://api.perplexity.ai/v1/analytics/computer/usage?dataset=credit_usage&start_time=…&end_time=…` returns completed **Computer org credit** buckets, not Sonar/Search balance; needs org-admin-created analytics key. | Existing `PERPLEXITY_API_KEY` returned **HTTP 401** on documented analytics read. No supported API-key account-balance route found in public docs. Needs supported API billing read/export; org analytics key unblocks Computer only. No cookie extraction or paid search/model probe. |
| **Google Cloud / YouTube / Drive — gap (inventory addition)** | Cloud Billing cost/usage/credits export to BigQuery requires billing/BigQuery IAM, OAuth scopes and configured dataset. Billing-account metadata/budget APIs are not current spend. YouTube quota is shown in Cloud Console, separate from a bill. | Gemini keys and installed-app YouTube/Drive client secrets/refresh token do not establish billing IAM/export access. No ADC/service-account credential found. Needs authorized auth and existing cost export. No OAuth refresh, paid BigQuery query or inferred spend from media/Drive APIs. |
| **DigitalOcean — gap (known VM host)** | Official `GET https://api.digitalocean.com/v2/customers/my/balance`: account balance, month-to-date balance/usage and generation time. History/invoice endpoints give dated amounts/line items. Bearer token with billing-read permissions. | No token/doctl config. Root access to droplet does not authorize host billing account. Supply billing-read token; no live request possible. |

“No route found” means **not found in the linked public reference/spec during this
survey**, not proof that an internal dashboard endpoint cannot exist. These
platforms emit fixed `unavailable` survey-gap rows and make no network request.
New credentials do not silently enable unimplemented adapters: verify the route
and add tested parsing first. HTTP 401/404 do not prove zero spend or no account.

Official cloud sources, checked 2026-12-09:

- [Browser Use billing contract](https://docs.browser-use.com/cloud/api-v2/billing/get-account-billing), [credit semantics](https://docs.browser-use.com/cloud/guides/billing).
- [ElevenLabs subscription contract](https://elevenlabs.io/docs/api-reference/user/subscription/get/), [credits/billing](https://elevenlabs.io/docs/overview/administration/billing).
- [Vercel billing charges API](https://vercel.com/changelog/access-billing-usage-cost-data-api).
- [Cloudflare history](https://developers.cloudflare.com/api/accounts/billing/history/methods/list/), [API index](https://developers.cloudflare.com/api/).
- [turbopuffer API](https://turbopuffer.com/docs/api-overview), [dashboard usage](https://turbopuffer.com/docs/byoc/).
- [Neon consumption API/plans](https://neon.com/platforms), [org authentication](https://neon.com/docs/manage/orgs-api).
- [Render API](https://render.com/docs/api), [OpenAPI](https://api-docs.render.com/openapi/render-public-api-1.json).
- [Convex Management API](https://docs.convex.dev/management-api/convex-management-api), [team billing/usage](https://docs.convex.dev/dashboard/teams/teams).
- [Infisical reference](https://infisical.com/docs/api-reference/overview/introduction), [Cloud US OpenAPI](https://app.infisical.com/api/docs/json), local [vm-1 runbook](../runbooks/vm-1-infisical-setup.md).
- [GitHub usage/permissions](https://docs.github.com/en/rest/billing/usage).
- [Perplexity projects/billing](https://docs.perplexity.ai/docs/getting-started/projects), [Computer analytics](https://docs.perplexity.ai/docs/admin/computer-analytics-api).
- [Google cost export](https://docs.cloud.google.com/billing/docs/how-to/export-data-bigquery), [YouTube quotas](https://developers.google.com/youtube/data/getting-started).
- [DigitalOcean billing API](https://docs.digitalocean.com/reference/api/reference/billing/).

The required VM knowledge-store search could not run: the installed `kb` expects
`.kb/kb.toml`, absent in both the global location and `/root/Raw/knowledge`.
No search ID was allocated, so feedback could not be recorded. The corpus was
not opened. Project findings are recorded here rather than in the VM store.

## Install and run

Requires Go 1.26 to build, plus `agy` / `muse` on PATH or in `~/.local/bin`
for their rows; the CLIs themselves need `HOME` set to find their login. Verified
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
or sourcing; use literal values without trailing comments. Apart from the OpenAI
default file described below, no file is scanned
implicitly. `OPENROUTER_KEY_NAME` is only a display label (default `configured key`),
not an API-selected key or a verified key identity. Empty labels, labels longer
than 100 bytes, surrounding whitespace or control characters fall back to
`configured key`. The live key above was the
existing configured credential; `vm-1` is its owner-provided name.

Cloud adapters accept `BROWSER_USE_API_KEY` and `ELEVENLABS_API_KEY`; environment
wins over the **same explicit** `AIUSAGE_SECRETS_FILE` literal reader. Select
`~/Software/.secrets/jobsearch.env` for Browser Use or `c4-video.env` for ElevenLabs.
For all keyed services together, inject their environment variables with your
secrets manager or select one private file containing literal assignments.
`OPENAI_ADMIN_KEY` (read-only OpenAI Admin key) resolves from the environment,
then `AIUSAGE_SECRETS_FILE`, then — the one implicit file read —
`$HOME/Software/.secrets/social-story-hosting.env` (`config.DefaultOpenAISecretsFile`),
read with the same literal parser and used only for that variable.
Never pass keys as flags. The reporter does not extract GitHub credentials;
its GitHub row records the survey blocker rather than a runtime integration.

Claude credentials come from `${CLAUDE_CONFIG_DIR:-$HOME/.claude}/.credentials.json`;
Codex credentials from `${CODEX_HOME:-$HOME/.codex}/auth.json`. Only their existing
OAuth access tokens are read. macOS keychain-only Claude auth is a gap for this
file-based adapter: no keychain extraction is attempted. The owning CLI must
provide a supported credential file for this adapter. Secrets never appear in
flags, logs or output; error bodies, transport diagnostics and subprocess stderr
are discarded. Tokens are sent only to fixed provider HTTPS endpoints, with
redirects rejected. CLI processes inherit the existing environment and own auth.

The table has provider, scope/key, used, limit, remaining, reset and status/reason.
Percent limits are normalized to 100%. OpenRouter USD is key-cap consumption (or
lifetime usage for uncapped keys); cloud USD scopes distinguish balances, overage
and invoice amounts. `—` means unknown. Reset is an upstream timestamp, reset
cadence, or unknown; epoch sentinel times are unknown. No estimate is made from
local token logs. JSON is an array of validated rows with `provider`, `scope`,
`unit` (`USD` / `percent` / `credits` / empty), `used`, `limit`, `remaining`, `reset_at`,
`reset_cadence`, `status`, `reason`. Unknown numbers are null and unknown strings
are empty. Available and unavailable rows may coexist for a single provider.

Cloud USD balances have **null used/limit** and a known remaining balance; zero
remaining differs from unknown. ElevenLabs credit counts stay in `credits`, never
dollars. Quota remaining is clamped at zero when over limit; used retains actual
usage. Current overage and upcoming invoice scopes are explicit and must not be
summed as total spend. Only monthly Browser Use balances carry a supplied period
end; top-up/aggregate balances do not inherit it. Payment dates are not resets.
Non-USD billing amounts are unavailable while quota remains usable; no conversion.

Each provider has a 15-second budget; HTTP and CLI requests have 12-second
budgets. Requests run sequentially: five existing AI adapters, two cloud adapters
and eleven offline gap entries, with no retries or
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
Missing standard Claude windows and missing Codex 5h/weekly windows are explicit
unavailable rows; if Codex supplies no windows at all, it emits one subscription
unavailable row. ElevenLabs billing cadence was observed during the survey but
is not emitted: its quota reset uses `next_character_count_reset_unix`. A null
upcoming invoice is omitted, not reported as a zero bill.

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
Cloud cases also cover balance-only rows without fabricated spend, zero balances,
nullable billing/reset fields, cents-to-USD invoices, unsupported currencies,
over-quota credits, API-key headers/redirect rejection and all named platforms.
A combined live Linux binary check returned Browser Use's three USD balances and
ElevenLabs quota/current overage; credential strings were absent from its JSON.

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
