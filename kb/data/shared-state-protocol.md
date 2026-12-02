---
title: shared_state and agent_work — portable multi-agent coordination
summary: Agents from any vendor work plans of chunks through sstate (SQLite leases, events, read-only SQL); shared_state/ and agent_work/ in this repo are the portable templates generalized from the nickstradlab instance.
tags: [shared_state, agent_work, sstate, coordination, leases, sqlite, agents, codex, claude, templates]
updated: 2026-12-02
---

# shared_state and agent_work — portable multi-agent coordination

Agents from any vendor coordinate a plan of chunks through one folder per plan. Its `state.db` is owned by the `sstate` CLI in this repo (`sstate/`), whose README, `--help` and tested `examples/` are the source of truth: if any doc disagrees, the tool wins. All writes go through the tool, and direct SQL is read-only. Useful read queries are saved with a header and are candidates for new commands. A claim is a TTL lease (one live lease per chunk, never stolen, takeover recorded after expiry) that grants exclusive rights to the chunk's work folder. Events are the shared history, and `BOARD.md` is an export. The portable templates are `shared_state/` (protocol, AGENTS snippet, templates, `bootstrap.sh`) and `agent_work/` (workbench protocol and skeleton). They were generalized on 2026-12-02 from the live nickstradlab instance at `~/AI/shared_state` (protocol v2, first plan `home-lab-platform`). Check it with `shared_state/bootstrap.sh --help`.

[Read the writeup](../writeups/shared-state-protocol.md)
