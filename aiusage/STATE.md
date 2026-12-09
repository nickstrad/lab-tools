# aiusage state

Goal/spec: `/root/briefs/ai-usage-brief.md`; this pass implements only the cloud
Addendum and Named additions. Survey, source links and blockers:
[README.md](README.md#cloud-billing-addenda).

Status: cloud extension complete, verified and pushed on `feat/ai-usage`.
Implementation: 8d33809381a53fb41fd09fa7a39cfd201dc14c6f, based on b7b48f9.
Original AI implementation a66dce3bc41aefa67d89e275fde3e65c16ad6b88 has unchanged
provider packages. This state checkpoint is published after the implementation.

Done: names-only local secrets/environment inventory; isolated Browser Use
balance and ElevenLabs quota/overage adapters; explicit offline gaps for Vercel,
Cloudflare, turbopuffer, Neon, Render, Convex, Infisical, GitHub, Perplexity,
Google Cloud/YouTube/Drive and DigitalOcean. Environment/explicit literal-file
configuration, credits rendering and balance-only rows preserve unknown values.
README/tests contain durable findings; no separate knowledge entry/script needed.

Live evidence (2026-12-09): Browser Use billing HTTP 200, three USD balances with
null subscription period end; ElevenLabs subscription HTTP 200, credit quota/
reset and USD overage, null upcoming invoice. Combined Linux binary JSON returned
both integrations and all gap rows; credential strings absent. GitHub `/user`
succeeded, usage and premium-request billing both HTTP 404; Perplexity Computer
analytics HTTP 401 with existing ordinary API key. Other routes could not be
authenticated with locally inventoried credentials. No paid generation or auth
scope changes. Optional invoice parsing is documented/tested, not live verified.

Validation: unit suite, race suite, vet, gofmt, diff check, CGO-free Linux amd64
and macOS arm64 builds passed. New parser/auth/config/CLI/coverage tests are
offline and synthetic. VM kb searches failed before allocating IDs because the
installed CLI's configuration is missing; corpus was not opened.

Next: Twin owns later tweak dispatch/landing. No merge or separate review chain,
per brief. AI subscription gaps remain documented. No pending cloud build work;
new credentials/supported account billing routes unblock the documented gaps.

Resume: branch `feat/ai-usage`; checks exited, no detached agents. Run checks from
`aiusage/`. Temporary worktree is cleaned after verified publication; recreate
from `/root/Software/lab-tools` with:

```sh
git worktree add /root/Software/lab-tools-aiusage-cloud feat/ai-usage
```
