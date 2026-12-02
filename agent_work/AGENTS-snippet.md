# AGENTS.md snippet for agent_work

Paste the section below into the repo's or host's `AGENTS.md` /
`CLAUDE.md`. Replace `<agent_work>` with the folder's path (`agent_work/`
or `.agent-work/`), `<owner>` with the human owner's name, and
`<YYYY-MM-DD>` with the adoption date.

```markdown
## agent_work (<owner>'s ruling, <YYYY-MM-DD> — standing instruction)

`<agent_work>` is the agents' shared workbench; its protocol is
`<agent_work>/PROTOCOL.md`. Before starting, skim its `kb/`, open
`questions/` and `pain-points/` for your area.

- Keep what is worth keeping, in the session that produced it: reusable
  scripts (`scripts/`, indexed), useful read queries (`queries/`, with a
  header), questions you could not settle (`questions/`), small tasks for a
  quick model (`side-quests/`), friction you hit (`pain-points/`), and
  verified facts (`kb/`).
- Attribute and date everything you add. No secrets.
- agent_work holds knowledge about the work, never a side channel for
  changing coordinated data: change such data only through its owning tool.
- Escalate to <owner> only genuine owner decisions; everything else is a
  question for `any-agent`.
```
