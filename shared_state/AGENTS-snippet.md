# AGENTS.md snippet for shared_state

Paste the section below into the host's `AGENTS.md` / `CLAUDE.md`. Replace
`<owner>` with the human owner, `<YYYY-MM-DD>` with the adoption date,
`<root>` with the shared_state folder (default `~/AI/shared_state`) and
`<lab-tools>` with the local lab-tools checkout. Keep the heading so later
agents can tell it is a standing instruction.

```markdown
## shared_state coordination data (<owner>'s ruling, <YYYY-MM-DD> — standing instruction)

Applies to every agent working with `<root>/` (multi-agent plans of
chunks). Protocol: `<root>/README.md`. Tool, and source of truth for usage:
`sstate` (`<lab-tools>/sstate/README.md` and `examples/`). If the docs and
the tool disagree, the tool wins.

- The `sstate` CLI is the only way to create, update or delete
  coordination data. Never write to a shared_state database (`state.db`)
  with direct SQL, from any client.
- Direct read queries are fine when the tool doesn't show what you need:
  `sstate query` (read-only connection), or open the database read-only
  (`file:<plan-dir>/state.db?mode=ro`).
- Save any useful ad-hoc read query, one `.sql` file per query, with a `--`
  comment header giving what it answers, which DB it is for, the date and
  the author. Cross-plan queries go in `<root>/agent_work/queries/` (the
  canonical home). Plan-specific queries go in `<plan-dir>/queries/` with a
  line in the canonical index. Saved queries are the candidate list for
  future `sstate` read commands.
- Claim a chunk's lease before touching its work. Never work around a lease
  someone else holds. Never type into another agent's terminal.
```
