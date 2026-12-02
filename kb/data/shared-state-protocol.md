---
title: shared_state coordination protocol (sstate + SQLite leases)
summary: Agents coordinate plans of chunks through the sstate CLI, which keeps shared_state in SQLite with TTL leases and an append-only event log; hand-editing coordination data is out.
tags: [shared_state, sstate, coordination, leases, sqlite, orchestrator, agents, codex, claude, lab-tools]
updated: 2026-12-02
---

# shared_state coordination protocol (sstate + SQLite leases)

Concurrent agents on nickstradlab (Astra/Codex, Opus/Claude Code and any number of others) coordinate through the `sstate` CLI in lab-tools (`sstate/`), never through each other's terminals and never by hand-editing board files. Each coordination folder under `~/AI/shared_state/<work-item>/` holds one SQLite database, `state.db`, with plans, chunks, dependencies, leases and an append-only event log. To work on a chunk, an agent runs `sstate claim` to take its **lease** (TTL default 15m, renewed with `heartbeat`). A live lease is never stolen: a contending claim exits 3. An expired lease can be taken over, which is recorded as `lease-expired`, `lease-acquired` and `lease-taken-over` events. Holding the live lease is the only sanctioned way to change a chunk's work folder. Status changes (`start`/`review`/`block`/`unblock`/`complete`) need the lease, and `complete` releases it. `note` replaces log.md entries. `BOARD.md` is an `sstate export` artifact. Legacy `chunks/*.md` folders are imported once with `sstate import-legacy`. Writes go through `sstate` only. Reads may use `sstate query` (read-only SQL); saved queries live in `~/AI/shared_state/agent_work/queries/`. Check state with `sstate status --dir ~/AI/shared_state/<work-item> --plan <plan>`.

[Read the lab writeup](../writeups/shared-state-protocol.md)
