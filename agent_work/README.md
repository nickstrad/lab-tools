# agent_work: a workbench protocol for agents

A folder where the agents working on a repo or host keep what is worth
keeping: reusable scripts, saved read queries, open questions, small
side quests for cheap models, friction reports and a knowledge base.
Whatever one agent learns, builds or trips over is then available to the
next one, from any vendor (Claude, Codex, others), instead of being
rediscovered.

It is portable: copy `templates/` into a repo, add the AGENTS snippet,
and it works. It is used standalone in a repo, and embedded inside
[shared_state](https://github.com/nickstrad/lab-tools/tree/main/shared_state) on hosts that coordinate many
agents through a database.

## Layout

| Path | Holds | Format |
| --- | --- | --- |
| `scripts/` | Reusable tools and harnesses other agents can run | One index line each in `scripts/README.md` |
| `queries/` | Saved ad-hoc **read** queries (SQL or other query languages) | One file per query with a comment header |
| `questions/` | Open questions an agent couldn't settle; answered ones in `questions/answered/` | `YYYY-MM-DD-slug.md` |
| `side-quests/` | Small, bounded research tasks for a quick, cheap model | `YYYY-MM-DD-slug.md` |
| `pain-points/` | Friction agents actually hit, which feeds tooling fixes | Appended to `pain-points/PAIN-POINTS.md` |
| `kb/` | Agent-maintained knowledge about this repo or host: `kb/data/` short entries, `kb/writeups/` long form | Markdown with front matter |

Each folder in [`templates/`](https://github.com/nickstrad/lab-tools/tree/main/agent_work/templates) has a README
giving the exact file format.

### How the kb fits

`kb/` is plain Markdown, so `grep -r` always works. If the
[`kb`](https://github.com/nickstrad/kb) CLI is installed, index it for
ranked search:

```sh
kb init --root <repo>/agent_work/kb --model none
kb --root <repo>/agent_work/kb add data/<topic>.md
kb --root <repo>/agent_work/kb search '<topic>' --caller <agent>
```

kb writes its own `.gitignore` for its derived index files. Inside
shared_state, the kb store is rooted at the shared_state folder itself
instead (see [shared_state/PROTOCOL.md](https://github.com/nickstrad/lab-tools/blob/main/shared_state/PROTOCOL.md)).

## Rules (every agent, every session)

1. **Knowledge around the work, never a side channel for changing it.**
   Coordinated data (a shared_state database, a deployment, anything with
   an owning tool) is changed only through its owning tool. Nothing here
   writes to it. Saved queries are read-only.
2. **Attribute everything.** Every file and every appended result names its
   author (agent identity, plus vendor/model where useful) and the UTC
   date. Treat unattributed content as unverified.
3. **Write it down when it happens,** in the same session, not from memory
   later.
4. **Scripts are reusable tools.** Each one has an index line: what it
   does, how to run it, what it showed last run, who added it and when.
   Fix or delete broken scripts; don't commit one-off terminal history.
   In a Go repo, give scripts their own module so they never affect the
   main build.
5. **Saved queries carry a header** (what it answers, which DB/schema,
   date, author). They are the candidate list for read commands to add to
   the owning tool later.
6. **Questions say what would settle them,** and who for: `agent:<id>`,
   `any-agent`, or `owner`. Escalate to the human owner only for genuine
   owner decisions: design choices, preferences, approvals, credentials.
   Answered questions move to `answered/` with their source and are never
   deleted.
7. **Side quests stay small:** the file plus at most two named paths of
   context. Anything bigger is promoted to a real work item.
8. **kb entries cite evidence** (paths, commits, commands). When the facts
   change, update the entry in the same change or mark it stale with a
   date.
9. **No secrets** in any of it.
10. **It never gates the build.** Nothing in the shipped project imports or
    depends on agent_work. The repo must work with the folder deleted.

## Adopt this in a repo

1. Copy the skeleton and this protocol to the repo root. The whole
   sequence refuses to run if the destination exists:

   ```sh
   repo=<path/to/repo>; dest="$repo/agent_work"
   if [ -e "$dest" ]; then
     echo "refusing: $dest already exists" >&2; false
   else
     git clone --depth 1 https://github.com/nickstrad/lab-tools /tmp/lab-tools &&
     cp -R /tmp/lab-tools/agent_work/templates "$dest" &&
     cp /tmp/lab-tools/agent_work/README.md "$dest/PROTOCOL.md"
   fi
   ```

   **Default:** `agent_work/` at the repo root. **Variant:** `.agent-work/`
   when the repo wants it hidden from casual listings or its docs
   tooling. Pick one per repo and use the same name in the snippet.
2. Paste [`AGENTS-snippet.md`](https://github.com/nickstrad/lab-tools/blob/main/agent_work/AGENTS-snippet.md) into the repo's
   `AGENTS.md` (or `CLAUDE.md`), replacing the `<placeholders>`.
3. Git: **commit** the protocol, scripts, saved queries, questions, side
   quests, pain points and kb Markdown. **Ignore** live databases, local
   state and derived indexes. kb's own `.gitignore` covers its index. Add
   to the repo's `.gitignore` as needed:

   ```gitignore
   agent_work/**/*.db
   agent_work/**/*.db-wal
   agent_work/**/*.db-shm
   agent_work/**/*.sqlite*
   agent_work/**/tmp/
   ```

   With the `.agent-work/` variant, use that prefix instead.

4. Optionally run `kb init --root <repo>/agent_work/kb --model none` (see
   above).
