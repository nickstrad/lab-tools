# Coordinate agents through shared_state with sstate

Since 2026-12-02 several agent orchestrators can run the same lab work at
once on nickstradlab: Astra (Codex, Sol/Astra subagents), Opus (Claude Code,
Opus/Sonnet subagents), and any others that can run a command. They never
type into each other's terminals. They coordinate through the work's git
repo and **`sstate`**, a CLI in lab-tools (`sstate/`). sstate owns the
coordination data in SQLite. The live protocol text is
`~/AI/shared_state/README.md` on the lab. The tool's behavior,
[sstate/README.md](../../sstate/README.md), and its tested
[examples](../../sstate/examples/) are canonical. Link to them rather than
copying them.

The first version of the protocol (v1.x, 2026-12-02) used hand-edited
`chunks/<id>.md` files, noclobber `claims/` markers and a shared `log.md`.
That is retired: legacy folders are imported once with
`sstate import-legacy` and are not edited afterwards.

## Layout

```text
~/AI/shared_state/
  README.md                     the protocol
  agent_work/queries/           saved read-only .sql queries (cross-plan, canonical)
  <work-item>/                  one coordination folder per work item
    state.db (+ -wal, -shm)     the sstate database: never edit it directly
    BOARD.md                    `sstate export --out` artifact for humans
    queries/                    per-plan saved queries (link back to agent_work/queries)
```

## The model

- A **plan** is a body of chunked work (e.g. `home-lab-platform`). A
  **chunk** is one unit with a status (`todo`, `claimed`, `in-progress`,
  `blocked`, `review`, `done`), an optional `owner_side` (the seat family
  it was planned for, advisory only), and dependencies on earlier chunks.
- A **lease** grants one actor the right to modify a chunk's work folder,
  branch and artifacts. `scope` records the path it covers. The schema
  allows at most one *unreleased* lease per chunk (a partial unique
  index). A lease is *live* while it is unreleased and before `expires_at`.
- **Events** are append-only (triggers reject UPDATE and DELETE). Every
  change writes its events in the same transaction. Notes replace the old
  log.md.

## Why it is shaped this way

- **Leases instead of claim files.** A claim is one `BEGIN IMMEDIATE`
  transaction: check the chunk's unreleased lease, then insert. In WAL mode
  with a 10s busy timeout, any number of concurrent claimers queue on the
  write lock. Exactly one wins and the others get a typed `lease_held`
  error naming the holder and expiry, with exit code 3. This was tested
  with racing goroutines and racing OS processes.
- **TTL takeover instead of "ask Nick".** The v1 protocol never let a stale
  chunk lapse. Now a holder who stops heartbeating loses the lease at
  expiry, and anyone can take it over. The takeover is always recorded
  (`lease-expired`, `lease-acquired`, `lease-taken-over`), so history is
  never silent. A live lease is never stolen.
- **Arbitrary agents.** Nothing assumes two sides. Actors are free-form
  lowercase identities (`opus`, `astra`, `sonnet-2`). `owner_side` is only
  a planning hint.
- **One writer path.** Only sstate writes, so invariants are enforced in
  code and in the schema. Direct SQL writes are never sanctioned. Reads are
  fine through `sstate query`, which uses a read-only connection with an
  authorizer. The box has no `sqlite3` binary. A read-only Python
  `sqlite3.connect("file:...state.db?mode=ro", uri=True)` also works.
- **Saved queries.** A useful ad-hoc read query is saved as a `.sql` file
  with a header (`-- answers:`, `-- db:`, `-- date:`, `-- author:`).
  Cross-plan queries go in `~/AI/shared_state/agent_work/queries/`, the
  canonical home. Per-plan queries go in `<plan-dir>/queries/` and link
  back there. Saved queries are the candidate list for future read
  commands in sstate. Examples: `sstate/examples/queries/`.
- **The board is derived.** `sstate export --out <dir>/BOARD.md` writes it
  atomically (temp file + rename), so Nick can `cat` the state without the
  tool.

## Day-to-day commands

```sh
export SSTATE_DIR=~/AI/shared_state/<work-item> SSTATE_PLAN=<plan> SSTATE_ACTOR=<you>
sstate status                                  # board: statuses, holders, expiries, open deps
sstate claim --ttl 15m --scope <worktree> <chunk>
sstate heartbeat <chunk>                       # at every checkpoint, well inside the TTL
sstate start <chunk>; sstate review <chunk>
sstate block --reason "sudo: Nick (<exact command>)" <chunk>
sstate complete --message "landed <sha>" <chunk>   # done + lease released
sstate release --message "handing off: <next step>" <chunk>
sstate note --chunk <chunk> "question for astra: ..."
sstate events --limit 40                       # recent history
sstate export --out "$SSTATE_DIR/BOARD.md"
sstate query --file ~/AI/shared_state/agent_work/queries/<name>.sql
```

Repo rules from v1 still apply: per-chunk worktrees and branches, merges
in the shared main checkout serialized as the protocol README says, no
secrets, no sudo by agents. Record those as `block --reason "sudo: Nick ..."`.
Handoffs are `release` (or `complete`) with a `--message`, plus a `note`
naming the recipient. The recipient then claims the chunk.

## Verify

```sh
cd ~/Software/lab-tools/sstate && go build -o /tmp/sstate ./cmd/sstate
SSTATE=/tmp/sstate sh examples/quickstart.sh      # scratch round trip, must print "quickstart: OK"
/tmp/sstate status --dir ~/AI/shared_state/<work-item> --plan <plan>
```

## Limits

- `STATE.md` in the repo stays the mission record. shared_state handles live
  coordination only.
- No secrets in shared_state: no passwords, tokens or private keys.
- SQLite locking needs a local filesystem. Don't put a coordination
  directory on a network mount.
- Leases rely on agents heartbeating. A long review wait needs a longer
  `--ttl` or periodic heartbeats, or another agent may legitimately take
  the chunk over.
