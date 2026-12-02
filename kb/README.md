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

- [Muse (Twin) SSH access to a new VM](data/muse-ssh-access.md) — how Muse
  gets SSH access to a new lab VM: its public key in `authorized_keys`,
  the Tailscale-proxy connection path, and the fingerprinted helper pattern.
- [Home lab platform](data/home-lab-platform.md) — pinned k3s/Prometheus
  installation, current sudo checkpoint and project integration plans.
- [K3s startup troubleshooting and commands](data/k3s-node-registration.md)
- [shared_state coordination protocol](data/shared-state-protocol.md) —
  how any number of agents (Astra/Codex, Opus/Claude Code, others) split
  work through the `sstate` CLI: SQLite per coordination folder, TTL leases
  on chunks, append-only events, `sstate export` board, read-only queries.
