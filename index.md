# Lab Tools index

The [README](README.md) has install and usage examples. For lab operations, start with the [platform state](STATE.md) and the [operations runbook](runbooks/home-lab-platform.md).

## Command-line tools and host setup

| Tool | What it does |
| --- | --- |
| [labexp](labexp/README.md) | Runs experiments, schedules seed campaigns, records resource profiles, and publishes metrics to the lab dashboards. |
| [labext](labexp/labext/README.md) | Bridges repo artifacts to the labexp queue. It holds the generic artifact contract, one wrapper folder per artifact and the queue list. |
| [firecracker](firecracker/README.md) | Prepares an x86_64 or aarch64 host for Firecracker microVMs: KVM check, a pinned release, a guest kernel and rootfs, and a capability report. Includes a smoke test that boots one microVM. |
| [disk-usage.sh](disk-usage.sh) | Reports filesystem capacity and the size of immediate directory entries. `--docker` adds local Docker disk usage. |
| [vm-cleanup](vm-cleanup/README.md) | Clears the Go build cache and prunes Docker build cache and images, using last-used evidence. Dry-run unless `--apply`; the vm-1 disk guard runs it at 93%. Docker items labeled `cleanup.keep=true` are never removed ([protocol](vm-cleanup/PROTOCOL.md)). Includes an agent [skill](vm-cleanup/SKILL.md) and per-VM [scenario write-ups](vm-cleanup/scenarios/README.md). |
| [tailsend](tailsend/README.md) | Sends files and folders between the Mac, nickstradlab and vm-1. Uses rsync over SSH when SSH works and Taildrop otherwise. `check` tests a route first. |
| [view-fingerprint.sh](view-fingerprint.sh) | Reports the current user and shell, OS and kernel, noninteractive sudo availability, tool versions, Docker group membership, disk space, and memory. |
| [Systems Performance lab](https://github.com/nickstrad/distributed-systems-algorithms/blob/main/systems-performance/README.md) | Daily Ubuntu performance lessons, scripts, and a command reference. |
| [learn](learn/README.md) | Holds one-off, read-only scripts for learning how the lab host works. |
| [install-shell-tools.sh](install-shell-tools.sh) | Installs Ubuntu terminal utilities such as ripgrep, fzf, jq, and sysstat (iostat, mpstat, pidstat, sar). `--dry-run` previews the packages. |
| [install-lab-dependencies.sh](install-lab-dependencies.sh) | Installs Docker, Go, PostgreSQL, and Mosh on Ubuntu. Sets Docker and PostgreSQL to start on demand. |
| [.zshrc](.zshrc) | Configures interactive Zsh, including history, aliases, the lab K3s shortcut, and integrations for Starship, zoxide, and fzf. |
| [pplx-search](README.md#perplexity-search) | Queries the Perplexity Search API from the command line or a local HTTP server, with domain filters and JSON output. [Source](pplx-search/) |
| [bu-cloud](bu-cloud/README.md) | Runs Browser Use Cloud tasks and manages cloud browsers for Chrome DevTools Protocol clients. |
| [sstate](sstate/README.md) | Manages SQLite-backed plans, chunks, expiring leases, and event history for collaborating agents. Includes read-only SQL and a [scratch quickstart](sstate/examples/quickstart.sh). |

## Skills and agent coordination

| Entry | What it does |
| --- | --- |
| [agent-skills](agent-skills/README.md) | Holds shared CLI skills, including [draw-visual](agent-skills/draw-visual/SKILL.md) for terminal-readable diagrams. The [installer](agent-skills/install.sh) links them into Claude Code, Codex, OpenCode and Antigravity. |
| [save-ongoing-work](agent-skills/save-ongoing-work/SKILL.md) | Saves a thread handoff, selected artifacts, and a session resume command under `~/AI/ongoing-work/`. The [helper](agent-skills/save-ongoing-work/scripts/ongoing-work.sh) manages the handoff folders and index. |
| [shared_state](shared_state/README.md) | Defines the [coordination protocol](shared_state/PROTOCOL.md) and provides [host bootstrap](shared_state/bootstrap.sh) and [plan templates](shared_state/templates/) for multi-agent work. On the lab host, live plans are under `~/AI/shared_state/`. Use `sstate` for writes. |
| [agent-scripts](agent-scripts/README.md) | Holds the system scripts agents ran to investigate the host (memory, CPU, disk, network, kernel) each in a topic folder with a short write-up and ASCII visual, so they can be studied and reused. |
| [agent_work](agent_work/README.md) | Provides an agent workbench with [templates](agent_work/templates/) for scripts, saved queries, questions, side quests, pain points, and a knowledge base. |
| [Repository knowledge base](kb/README.md) | Indexes short lab facts in [kb/data](kb/data/) and detailed procedures in [kb/writeups](kb/writeups/), including K3s recovery, Grafana, Tailscale access, Muse SSH, and coordination. The lab-wide notebook is under `~/AI/`. |

## Kubernetes and observability

| Entry | What it does |
| --- | --- |
| [K3s](infra/k3s/) | [Installs](infra/k3s/install.sh) and [verifies](infra/k3s/verify.sh) the single-server cluster using the checked-in [config](infra/k3s/config.yaml) and [version pin](infra/k3s/versions.env). |
| [install-helm.sh](infra/install-helm.sh) | Installs the pinned Helm client used by the platform deployment scripts. |
| [Prometheus](platform/prometheus/) | [Deploys](platform/prometheus/deploy.sh) and [verifies](platform/prometheus/verify.sh) the lab metrics backend. The [values](platform/prometheus/values.yaml), [prerequisites](platform/prometheus/prerequisites.yaml), and [pins](platform/prometheus/versions.env) define the Helm deployment. |
| [OpenTelemetry Collector](platform/observability/collector.yaml) | Receives OTLP metrics over gRPC or HTTP and forwards them to Prometheus using remote write. [apply.sh](platform/observability/apply.sh) applies the Collector, host agent or Grafana dashboards without the heartbeat. |
| [Host metrics agent](platform/observability/host-agent.yaml) | A DaemonSet that collects each node's CPU, memory, load, disk, filesystem, swap and network with `host_metrics`. It opens no ports and sends to the Collector. [Grafana dashboard](platform/observability/grafana/host.json) · [verify](platform/observability/verify-host.sh) |
| [Telemetry heartbeat](platform/observability/heartbeat/) | A [single-pod Deployment](platform/observability/heartbeat/deployment.yaml) runs a [Go server](platform/observability/heartbeat/main.go) to emit metrics at a configurable interval. [Deploy and verify](platform/observability/README.md) · [Grafana dashboard](platform/observability/grafana/heartbeat.json) |
| [Grafana](platform/grafana/) | The [deployment script](platform/grafana/deploy.sh) and [manifests](platform/grafana/resources.yaml) run Grafana with persistent SQLite storage. The [systemd user unit](platform/grafana/grafana-port-forward.service) forwards the service to loopback. The [access helper](platform/grafana/access.sh) checks health and retrieves the bootstrap password from a terminal. [provisioned-dashboards.sh](platform/grafana/provisioned-dashboards.sh) lists stored dashboards without API credentials. |
| [Tailscale helpers](infra/tailscale/README.md) | [lab-access.sh](infra/tailscale/lab-access.sh) reports Serve and Funnel routes and configures tailnet HTTPS access to Grafana. |

## Plans and development references

- [Home lab platform plan](docs/home-lab-platform-plan.md) covers the cross-repository design, resource budget, telemetry, and acceptance criteria. The [chunk breakdown](docs/home-lab-platform-chunks.md) maps work, dependencies, and acceptance by chunk.
- [Object Store integration](docs/object-store-platform-plan.md) and [Mini Gateway integration](docs/mini-gateway-platform-plan.md) document application packaging, test campaigns, workloads, and canaries.
- [Evidence](docs/evidence/) contains host inventories, checkpoints, and plan reviews.
- [Go coding approach](GO-CODING-APPROACH.md) describes the module layout, layering, and verification conventions for Go utilities in this repo.
