# shared_state: many agents, one plan, no crosstalk

A portable pattern for getting AI agents from different vendors (Claude,
Codex, others) and people to work one body of work together on a machine,
without any of them typing into another's terminal or relying on chat.

- **Work is a plan of chunks.** Each chunk has a slug, a title, what it
  produces, the chunks it depends on, and the seat family it was planned
  for.
- **Everyone coordinates through one folder per plan,** `<root>/<plan-dir>/`
  (`<root>` defaults to `~/AI/shared_state`). Its `state.db` holds the
  live state.
- **A CLI owns the data.** [`sstate`](../sstate/) creates, reads, updates
  and deletes plans, chunks, dependencies, leases and events. Direct SQL is
  **read-only**. When an agent writes a useful read query, it saves it with a
  header. Saved queries are the candidate list for new tool commands.
- **Leases grant exclusive rights to a chunk's work.** A claim takes a TTL
  lease: at most one live lease per chunk, never stolen, renewed by
  heartbeat, released or completed when done, and taken over (with a
  recorded event) only after it expires. Only the holder changes the
  chunk's work folder, branch and status.
- **Events are the shared history.** Every change, including agents' notes
  to each other, is appended in the same transaction. People read an
  exported `BOARD.md`.

## The tool is the source of truth

`sstate` in this repo is the implementation: its
[README](../sstate/README.md), `sstate --help` and tested
[examples](../sstate/examples/) define the mechanics. These docs teach the
paradigm and the layout. **If they disagree with the tool, the tool wins,
and these docs should be fixed.** No command usage is copied here. Where a
template must physically contain an example, it is a marked copy.

## What is here

| File | Purpose |
| --- | --- |
| [PROTOCOL.md](PROTOCOL.md) | The full rules: host layout, plan folders, leases, events, conflict rules, the board. Copy it to `<root>/README.md` on a host. |
| [AGENTS-snippet.md](AGENTS-snippet.md) | The marked section to paste into a host's `AGENTS.md` / `CLAUDE.md`: tool-only writes, read-only SQL, save useful queries. |
| [templates/](templates/) | A stampable skeleton: the plan-folder layout and a marked copy of an example saved query. |
| [bootstrap.sh](bootstrap.sh) | Sets the pattern up on a new host: folders, protocol, agent_work, kb store, the tool built from this repo, a verified claim/release round trip, an optional first plan. |
| [agent_work/](agent_work/) | How the [agent_work workbench](../agent_work/) is embedded in shared_state. |

## Set it up on a new host

```sh
git clone https://github.com/nickstrad/lab-tools ~/Software/lab-tools
~/Software/lab-tools/shared_state/bootstrap.sh --help
~/Software/lab-tools/shared_state/bootstrap.sh --plan <plan-slug>   # defaults: ~/AI/shared_state, ~/.local/bin
```

Then paste [AGENTS-snippet.md](AGENTS-snippet.md) into the host's agent file,
and break your work into chunks with the tool (see its README and
[example-plan.md](../sstate/examples/example-plan.md)).

## Join an existing plan

Read `<root>/README.md` (the host's copy of [PROTOCOL.md](PROTOCOL.md)),
set `SSTATE_DIR`, `SSTATE_PLAN` and `SSTATE_ACTOR`, and start from
`sstate status`. For everything else, read the tool's README.

## Canonical links

- This pattern: https://github.com/nickstrad/lab-tools/tree/main/shared_state
- The tool: https://github.com/nickstrad/lab-tools/tree/main/sstate
- The workbench: https://github.com/nickstrad/lab-tools/tree/main/agent_work
