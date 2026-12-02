# agent_work inside shared_state

shared_state embeds the [agent_work workbench](../../agent_work/) at
`<root>/agent_work/`, stamped from
[agent_work/templates](../../agent_work/templates/) with its protocol
copied to `agent_work/PROTOCOL.md` (`bootstrap.sh` does both). Nothing is
duplicated here. Two specifics apply inside shared_state:

- `queries/` is the **canonical home for saved read queries** against plan
  databases. Plan-specific queries may live in `<plan-dir>/queries/` with a
  line in `agent_work/queries/README.md`. Run them with `sstate query
  --file <path>`.
- agent_work never writes coordination data. Scripts that change a plan
  call `sstate`. The kb for the paradigm on a host is the store rooted at
  `<root>` itself (`kb init --root <root> --model none`), not
  `agent_work/kb/`.
