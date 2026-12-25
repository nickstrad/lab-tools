# Lab Tools

Small Go and bash utilities for lab machines.

Tools in this repo are written in Go or bash: new tools default to Go;
bash is for thin wrappers and glue, written to the same conventions as the Go code so the repo reads as one language family. Other languages require a recorded owner
exception. mstate's existing Python implementation is the known exception;
its [Go conversion plan](docs/mstate-go-conversion-plan.md) tracks the transition.

## Multi-host work coordination

[mstate](mstate/README.md) coordinates project-configured claims, leases, finite
workers, artifacts and a landing queue through one sstate authority. Start a new
project with its config/plan templates. `dsa-state` remains the DSA compatibility
entry point; installation never initializes or adopts a live plan.

## Systems Performance lessons

[Systems Performance on Ubuntu](https://github.com/nickstrad/distributed-systems-algorithms/blob/main/systems-performance/README.md): 5–10 minute lessons with runnable code, an optional follow-up and a growing tool index.

## Experiment runner

[labexp](labexp/README.md) runs repository experiments locally or in k3s and records results, replay commands, and resource profiles in SQLite.

[labext](labexp/labext/README.md) is the bridge between other repos and labexp. Repos are built into runnable artifacts that follow a generic [artifact contract](labexp/labext/ARTIFACT-CONTRACT.md), and the wrappers that register them with the labexp queue live in `labexp/labext/`.

## Artifact backups

The [artifact-backup Go CLI](artifact-backup/README.md) polls configured
GitHub Release assets and backs them up to R2 through rclone. It also backs
up local harness bundles. See the [Linux setup and restore guide](kb/writeups/artifact-backup-r2.md)
for the credential loader, systemd timer, and Grafana dashboard.

## Firecracker microVM hosts

[firecracker/](firecracker/README.md) prepares an x86_64 or aarch64 host to
run Firecracker microVMs. `sudo firecracker/fc-host-setup.sh` checks
`/dev/kvm` and installs a pinned release, a guest kernel and a smoke-test
rootfs under `/opt/lab-firecracker`. It ends with a capability report.
`sudo firecracker/fc-smoke-test.sh` boots one microVM, checks it, and shuts
it down. Both scripts are safe to re-run.

## Disk usage

`disk-usage.sh` shows filesystem capacity for the requested directories and
lists their largest immediate entries, including the total. Each scan stays
on the starting filesystem. With no arguments it scans the current directory.

```sh
./disk-usage.sh
./disk-usage.sh "$HOME" /var/log
./disk-usage.sh --docker "$HOME"
```

Run it on Linux with Bash and GNU coreutils. The optional Docker report
requires the Docker CLI and access to the local daemon at
`/var/run/docker.sock`. An incomplete report exits with status 1. Invalid
options or directory arguments exit with status 2.

The script adapts the reporting portions of a lab VM disk guard and a
companion disk usage script. It reads usage data and prints to the terminal.

## VM disk cleanup

[vm-cleanup/](vm-cleanup/README.md) holds `cleanup.sh`, which clears the Go
build cache and prunes Docker build cache and images from last-used evidence.
It runs as a dry-run unless you pass `--apply`. On vm-1 the disk guard runs it
at 93%. Docker
images, volumes and containers labeled **`cleanup.keep=true`** are never removed.
Everything unlabeled is prunable, so label what must survive and prefer
rebuildable artifacts: see [the protocol](vm-cleanup/PROTOCOL.md). The folder's
[skill](vm-cleanup/SKILL.md) and [scenario write-ups](vm-cleanup/scenarios/README.md)
cover the evaluation loop.

## Ubuntu terminal tools

```sh
./install-shell-tools.sh --dry-run
sudo ./install-shell-tools.sh
```

The installer adapts the APT package list from a lab VM bootstrap script.
It checks for fzf, ripgrep, fd, zoxide, Delta, GitHub CLI, bat, eza, btop,
tmux, direnv, hyperfine, jq, unzip, Starship, Lazygit, Glow, and sysstat
(which provides iostat, mpstat, pidstat and sar). It skips
commands already on PATH, lists packages with no APT candidate, and installs
the remaining packages from your configured repositories. Ubuntu provides
fd as `fdfind` and bat as `batcat`.

A normal run refreshes the APT indexes and uses APT's usual confirmation
prompt. A dry run uses the current indexes without refreshing them or
installing packages. Packages reported as unavailable in a dry run may
appear after the indexes are refreshed. The installer only changes the
system through APT.

## Ubuntu lab dependencies

```sh
./install-lab-dependencies.sh --dry-run
sudo ./install-lab-dependencies.sh
```

Installs Docker, Go, PostgreSQL, and Mosh from Ubuntu 26.04 LTS package
repositories. Mosh provides roaming SSH-based terminal sessions. Use the
separate terminal tools installer above for shell utilities.

APT may briefly start services during package installation. The installer
then stops and disables Docker, its socket, containerd, and the PostgreSQL
umbrella service. PostgreSQL clusters configured for automatic startup are
switched to manual startup. Run the script when those services can be stopped
safely.

Start Docker with `sudo systemctl start docker.service`. Stop it with
`sudo systemctl stop docker.socket docker.service containerd.service`.
Use `pg_lsclusters` to find PostgreSQL cluster names and versions, then run
`sudo pg_ctlcluster VERSION NAME start` or `sudo pg_ctlcluster VERSION NAME stop`.

## Perplexity search

`pplx-search` searches the web through the Perplexity search API. It requires
Go 1.26 or newer to build. It reads `PERPLEXITY_API_KEY` from the
environment, or you can use `--api-key` to override it. A flag value is
visible in shell history and the process list, so the environment is the
better default on a shared machine. The key is stored in Infisical
(`prod:/shared`), so run it through [lab-secrets](secrets/README.md):
`lab-secrets run -- pplx-search -n 5 Go release notes`.

```sh
cd pplx-search
go build ./cmd/pplx-search
# Or install on your Go binary path:
go install github.com/nickstrad/lab-tools/pplx-search/cmd/pplx-search@latest

./pplx-search -n 5 Go release notes
./pplx-search --json --domain go.dev --domain golang.org Go tutorials
printf '%s\n' 'recent astronomy discoveries' | ./pplx-search --json
```

Put flags before query words. `-n` and `--max-results` select the number of
results (default 10, clamped to 1–10). Repeat `--domain` to filter domains.
Without query arguments, the tool reads piped stdin. Default output shows
numbered titles, URLs, and snippets; `--json` emits only an array of those
fields, including `[]` when there are no results. Errors go to stderr and
exit nonzero. Requests have a 30-second deadline and retry once after a
brief delay on HTTP 429 or 5xx. Redirects are rejected to protect the token.
Malformed upstream responses fail without printing their contents. Results
are limited to the requested count even if the upstream API returns more.

Run the optional HTTP server with the same key resolution:

```sh
./pplx-search serve
./pplx-search serve --addr 127.0.0.1:9090
curl 'http://127.0.0.1:8080/healthz'
curl 'http://127.0.0.1:8080/search?q=Go+tutorials&n=5&domain=go.dev&domain=golang.org'
```

The default address is `127.0.0.1:8080`. `GET /healthz` returns `ok`;
`GET /search` returns the same JSON array as `--json`. Supply exactly one
nonblank `q`; optional integer `n` defaults to 10 and is clamped to 1–10.
Repeat `domain` for filters. Invalid parameters return HTTP 400, upstream
failures return 502, and unsupported methods return 405. The server uses
its startup key; search requests have no API-key parameter. SIGINT or
SIGTERM gracefully shuts down the server. Binding to an external interface
exposes this unauthenticated service to that interface's network.

The code separates immutable, validated domain values (`internal/domain`),
the search service and its client interface (`internal/search`), and the
Perplexity, CLI, and HTTP adapters. Both frontends call the shared service.
Assertions guard programmer contracts; external input validation returns
errors. The executable lives in `cmd/pplx-search`.

Run the offline suite from `pplx-search/`:

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./cmd/pplx-search
```

Tests cover each layer, randomized query/count/response parsing contracts,
local fake upstream servers, the executable entrypoint, and HTTP requests
through a real listener. They do not call the live API.

## Browser Use Cloud

`bu-cloud` runs agents through API v4 and manages cloud browsers for CDP
clients. Build with Go 1.26 or newer. It reads `BROWSER_USE_API_KEY`, which
is stored in Infisical (`prod:/shared`), so run it with
`lab-secrets run -- bu-cloud ...`:

```sh
cd bu-cloud
go build ./cmd/bu-cloud
./bu-cloud run --task 'Return the title of https://example.com' --timeout 2m
./bu-cloud browsers list
./bu-cloud browser start --timeout-minutes 10
./bu-cloud browser stop <browser-uuid>
```

Output is JSON. Runs cancel and stop their owned browsers on exit;
a standalone browser remains your responsibility to stop. See
[bu-cloud/README.md](bu-cloud/README.md) for billing, configuration, limits,
output fields and tests. API v4 has no max-steps option; use `--timeout`.

## Lab secrets (Infisical)

`secrets/lab-secrets` runs commands with the shared lab credentials from
Infisical Cloud, using folders `/shared` and `/<host>`.
`secrets/secret-inventory.sh` compares credential copies across machines
without printing values. See [secrets/README.md](secrets/README.md).

```sh
lab-secrets run -- pplx-search "query"
```

## Multi-agent patterns: shared_state and agent_work

Portable patterns for running several AI agents, from any vendor, on one
machine or repo. Point an agent at a folder and say "add this here":

- [shared_state/](shared_state/) — many agents work one plan of chunks
  through a per-plan SQLite database owned by `sstate` (below): leases
  grant exclusive rights to a chunk, events give the shared history, and
  direct SQL is read-only. It has a protocol, an AGENTS.md snippet,
  templates and `bootstrap.sh` for a new host. Canonical link:
  https://github.com/nickstrad/lab-tools/tree/main/shared_state
- [agent_work/](agent_work/) — an agents' workbench for any repo or host:
  reusable scripts, saved read queries, questions, side quests for cheap
  models, pain points and a kb, with an adoption snippet. Canonical link:
  https://github.com/nickstrad/lab-tools/tree/main/agent_work

Both were generalized from the live nickstradlab instance at
`~/AI/shared_state`. The `sstate` tool is the source of truth for the
mechanics.

## Agent skills (Claude Code, Codex, OpenCode, Antigravity)

[agent-skills/](agent-skills/) holds global skills shared by every agent CLI. One `SKILL.md` per skill is symlinked into `~/.claude/skills`, `~/.codex/skills`, `~/.config/opencode/skills` and `~/.gemini/config/skills` by `agent-skills/install.sh`, so a `git pull` updates all four. Claude Code subagents a skill ships in `agents/` are linked into `~/.claude/agents`.

- [draw-visual](agent-skills/draw-visual/SKILL.md): draws terminal-readable Unicode diagrams from Mermaid sources and keeps Markdown embeds regenerable. Runs in the `visual-drawer` subagent in Claude Code.
- [save-ongoing-work](agent-skills/save-ongoing-work/SKILL.md): saves the current thread to `~/AI/ongoing-work/<date>-<slug>/` as a self-contained `HANDOFF.md`, artifacts that would otherwise be lost, and `resume.sh`, which reopens the exact CLI session. Keeps `~/AI/ongoing-work/INDEX.md` current.

```sh
~/Software/lab-tools/agent-skills/install.sh
```

## shared_state coordination (sstate)

`sstate` keeps shared_state coordination data in SQLite: plans of chunks,
TTL leases on chunks (at most one live lease per chunk, never stolen,
expired leases taken over with recorded events) and an append-only event
log. Any number of agents can share one coordination directory. Writes go
through the CLI only, and reads may also use read-only SQL. Build with Go
1.26 or newer (no cgo), then verify with the tool's own round trip:

```sh
cd sstate
go build ./cmd/sstate
SSTATE=./sstate sh examples/quickstart.sh       # scratch dir, fictional plan
```

Usage, lease semantics, schema, JSON shapes and exit codes are in
[sstate/README.md](sstate/README.md). Tested usage examples are in
[sstate/examples/](sstate/examples/), which is the canonical source; other
docs link there instead of copying commands. The multi-agent pattern built
on it is [shared_state/](shared_state/) (above).

For new Go tools, follow [GO-CODING-APPROACH.md](GO-CODING-APPROACH.md),
which records the per-tool module layout, layering and verification pattern.

## Home lab platform

[Grafana with SQLite](kb/writeups/grafana-k3s.md) runs on nickstradlab. The
[k3s deployment files](platform/grafana/) and [Tailscale helpers](infra/tailscale/)
cover repeatable setup and phone access.

Pinned single-server k3s/containerd bootstrap lives in `infra/`. The active
metrics path is OpenTelemetry SDK → Collector → Prometheus → Grafana.
See [deployment, verification, and probe controls](platform/observability/README.md).
Start with [the operations runbook](runbooks/home-lab-platform.md), including
preview commands, private UI access, verification and data-preserving recovery.
`STATE.md` records actual installation progress and any pending sudo command.

The [cross-repository plan](docs/home-lab-platform-plan.md) covers campaign
execution, evidence, shared telemetry and conservative host budgets, with
separate [Object Store](docs/object-store-platform-plan.md) and
[Mini Gateway](docs/mini-gateway-platform-plan.md) implementation plans.
The [lab knowledge base](kb/README.md) records reusable machine/access notes.

See [K3s startup troubleshooting and Kubernetes commands](kb/writeups/k3s-node-registration.md).

## AI usage and cloud billing

[aiusage](aiusage/README.md) reports OpenRouter key headroom and Claude, Codex,
Antigravity and Muse subscription availability, plus Browser Use USD balances
and ElevenLabs credit quota/overage, in one table or JSON array. The README
includes the cloud billing survey and explicit gaps for other platforms.

```sh
cd aiusage
go install ./cmd/aiusage
aiusage
aiusage --json
```

OpenRouter uses `OPENROUTER_API_KEY` or an explicitly selected existing secrets
file; subscription adapters use existing CLI logins. Cloud adapters accept
`BROWSER_USE_API_KEY` and `ELEVENLABS_API_KEY` from the environment or the same
explicit file. No model turns are made.
