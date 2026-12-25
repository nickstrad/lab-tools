# lab-tools kb

Agent- and human-readable knowledge about the lab machines and the tooling in
this repo: what is set up where, how it was done, and how to verify it. Kept in
the repo so any agent working on any lab box starts from the same facts
instead of re-deriving them.

## Layout

- `data/` — one short entry per topic. YAML front matter (`title`, `summary`,
  `tags`, `updated`) plus a paragraph or two with the facts another session
  needs, and a link to the full writeup.
- `writeups/` — the full procedure/record behind an entry: exact commands,
  why the setup is shaped this way, verification steps, and limits.

## Adding an entry

1. Write the full procedure in `writeups/<topic>.md`.
2. Add the short entry as `data/<topic>.md` with front matter, linking to
   `../writeups/<topic>.md`.
3. Update `updated:` whenever you change an entry, and correct entries in
   place when the setup changes — a stale entry is worse than none.

No secrets in the kb: public keys, hostnames, tailnet addresses and paths are
fine; private keys, passwords and tokens never are.

## Entries

- [labexp scheduler, run evidence, and Grafana dashboards](data/labexp.md)

- [GitHub artifact backups to R2 on nickstradlab](data/artifact-backup-r2.md)

- [OTel Collector, Prometheus, and Grafana heartbeat](data/observability-prometheus.md)
- [Host metrics through the OTel Collector](data/host-metrics-otel.md) — options
  ranked by cost, the per-node host agent design, how it got there, and the network-namespace gotcha.

- [Grafana on k3s with SQLite](data/grafana-k3s.md)
- [Tailscale Serve and Funnel on Linux](data/tailscale-serve-funnel.md)

- [Muse (Twin) SSH access to a new VM](data/muse-ssh-access.md) — how Muse
  gets SSH access to a new lab VM: its public key in `authorized_keys`,
  the Tailscale-proxy connection path, and the fingerprinted helper pattern.
- [Home lab platform](data/home-lab-platform.md) — pinned k3s/Prometheus
  installation, current sudo checkpoint and project integration plans.
- [K3s startup troubleshooting and commands](data/k3s-node-registration.md)
- [shared_state and agent_work](data/shared-state-protocol.md) — portable
  multi-agent coordination: plans of chunks through `sstate` (SQLite leases,
  events, read-only SQL), plus the `shared_state/` and `agent_work/` templates
  generalized from the nickstradlab instance.
- [Antigravity CLI permissions and hands-free approvals](data/agy-permissions.md) —
  `Shift + Tab` modes, `/permissions` allowlists (`command(*)`), `Ctrl + K`/`Alt + J`
  subagent shortcuts, and `--dangerously-skip-permissions` resume commands.

- [Unattended OpenSSH alongside Tailscale SSH](data/ssh-over-tailscale.md)

- [Docker cleanup and the `cleanup.keep=true` label](data/vm-cleanup.md): what
  vm-cleanup prunes, how to protect an image, volume or container, and the
  err-toward-remaking rule.
