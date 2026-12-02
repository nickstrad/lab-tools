# shared_state templates

- `plan-dir/`: the layout of one coordination folder. `bootstrap.sh
  --plan` creates it and runs `sstate init` and `plan create` there.
  `state.db` and `BOARD.md` are made by the tool, never by hand.
- `plan-dir/queries/expired-unreleased-leases.sql`: a **marked copy** of an
  example saved query, so a stamped plan folder starts with one. Regenerate
  it from `sstate/examples/queries/`; don't edit it here. Check it with
  `diff <(tail -n +2 shared_state/templates/plan-dir/queries/expired-unreleased-leases.sql) sstate/examples/queries/expired-unreleased-leases.sql`.

Usage examples (a full plan and chunk set, the claim/release round trip and
more queries) live in [sstate/examples](../../sstate/examples/). They are
tested against the CLI and are not copied here.
