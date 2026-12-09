# aiusage — pain points

What stops `aiusage` from showing complete data, and what unblocks each item.
Survey basis: `aiusage/README.md` (live survey on vm-1, 2026-12-08).
Last updated: 2026-12-08.

## 1. Credentials Nick can configure (biggest payoff first)

- **Infisical machine identity on vm-1** — vm-1 has no Infisical login yet, so
  every secret that already lives in Infisical is unreachable from the tool.
  Finishing the vm-1 Infisical migration (see
  `runbooks/vm-1-infisical-setup.md`) is the single biggest unlock: it makes
  the Cloudflare token below reachable and is the durable home for the rest
  of these.
- **Cloudflare** — needs the account ID plus an API token with billing read.
  An R2 token already exists in Infisical (`prod:/shared`,
  `CLOUDFLARE_R2_API_TOKEN`) but is not reachable from vm-1 until the item
  above is done, and its scope may not cover billing.
- **Vercel** — no token on vm-1. Needs a Vercel API token (team-scoped if the
  projects live under a team) with usage/billing read.
- **Neon** — no Neon API key on vm-1. Needs a Neon API key (and org ID if the
  projects sit under an organization) to read consumption/billing.
- **GitHub** — the existing token's scopes do not include billing; the
  billing endpoints return 404. Needs a token with billing read for the
  account/org whose spend should show.
- **Anthropic / OpenAI admin keys** (optional) — no admin/org key exists on
  vm-1. Only needed if Nick wants API billing reported; the tool already
  covers the personal subscription pools (Claude, Codex) without them.

## 2. No programmatic route exists (nothing to configure)

- **turbopuffer** — no public account-billing route found, and no local key.
- **Render** — no public spend/invoice route found, and no local key.
- **Convex** — no public account-spend route found; would also need a
  management token.
- **Infisical billing** — no public billing route found (usage of the tool
  itself is unaffected; this is only about Infisical's own plan/spend data).
- **Perplexity** — the analytics endpoint rejects the current key (401) and
  no supported API-key balance route was found.
- **DigitalOcean** — no billing-read token present; not currently a
  configured platform.
- **Muse numeric allowance** — the server returns no numeric allowance
  (`allowance=null`). The adapter reports it as unavailable and will flag any
  future non-null schema instead of guessing.

## 3. Data the providers only half-give

- **Claude / Codex 5-hour meters** — neither account exposes one; weekly is
  all the servers return. No local counter can reconstruct the quota.
- **OpenRouter reset date** — the key metadata gives the cadence (`monthly`),
  never the exact reset timestamp. The tool shows the cadence, not a guessed
  date.
- **Subscription quotas are percentages only** — Claude, Codex and
  Antigravity report utilization, not an absolute token or dollar budget, so
  "remaining" is 100 minus used, not a promised number of requests.

## 4. Fragility to know about

- **Claude and Codex routes are internal endpoints** (the ones their own
  CLIs use), not public APIs. They can change without notice; when one
  breaks, the tool reports that provider as unavailable with the HTTP status
  rather than wrong numbers.
- **Antigravity and Muse depend on their CLIs** being installed, on PATH,
  and logged in on the machine running the tool. No dashboard scraping is
  done, by design.
- **The tool never refreshes or rewrites credentials.** An expired login is
  fixed by signing in with the owning CLI, not by the tool.
