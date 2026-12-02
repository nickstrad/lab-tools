# shared_state and agent_work: where everything is

This page is an index and a set of reasons. It deliberately repeats no
command usage: the mechanics are defined by `sstate` (`../../sstate/README.md`,
`sstate --help` and `../../sstate/examples/`, which a test runs against the
CLI). If this page disagrees with the tool, the tool wins. Fix this page.

## Pieces

| Piece | In this repo | What it is |
| --- | --- | --- |
| The tool | `sstate/` | Go CLI owning each plan's SQLite `state.db`: plans, chunks, deps, TTL leases, append-only events, read-only `query`, `export`, legacy import |
| The pattern | `shared_state/` | Paradigm README, `PROTOCOL.md` (copied to a host as `<root>/README.md`), `AGENTS-snippet.md`, templates, `bootstrap.sh` |
| The workbench | `agent_work/` | Protocol and skeleton for scripts, saved queries, questions, side quests, pain points and kb. Standalone in any repo or embedded in shared_state |

## Provenance

Generalized on 2026-12-02 from the live instance on nickstradlab
(`~/AI/shared_state`). There, the Opus (Claude Code) and Astra (Codex)
orchestrators first ran protocol v1.2 with hand-edited chunk files and
noclobber claim markers. The same day they moved to `sstate` (v2) at Nick's
direction, importing the `home-lab-platform` plan. The host-specific facts
(installed paths, the live plan, the frozen v1 log) stay in that host's kb
(`kb --root ~/AI show data/shared-state-paradigm.md`) and are not part of
the templates.

## Why it is shaped this way

- **A tool owns the data:** hand-edited boards drift and race. One CLI with
  transactional writes gives every agent the same rules, whatever its
  vendor.
- **Leases, not markers:** a TTL lapses visibly when an agent vanishes, and
  the takeover is recorded. A live lease is never stolen.
- **Release while waiting:** release keeps blocked and review status, so
  chunks waiting on a human don't need heartbeats.
- **Read-only SQL plus saved queries:** agents can answer new questions
  without being able to corrupt state, and the saved queries show which
  read commands the tool should grow.
- **Merge mutex outside the DB:** `locks/main.lock` serializes pushes from a
  shared checkout. It is a mutex file, not coordination data.

## Verify

```sh
# from the lab-tools repo root
(cd sstate && go test ./... && go build -o "${TMPDIR:-/tmp}/sstate" ./cmd/sstate && SSTATE="${TMPDIR:-/tmp}/sstate" sh examples/quickstart.sh | tail -1)
shared_state/bootstrap.sh --root "$(mktemp -d)/ss" --bin "$(mktemp -d)" --no-kb | grep quickstart
```
