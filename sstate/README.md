# sstate

`sstate` keeps shared_state coordination data in SQLite: plans of chunks,
**leases** on chunks, and an append-only event log. Any number of agents
(Claude, Codex or anything else that can run a command) work the same plan by
claiming chunks through the CLI. Nobody hand-edits board files. A
coordination directory holds one database, `<dir>/state.db`. The
human-readable board is an `sstate export` artifact.

The rule is: **writes go through `sstate` commands only.** Never write to a
shared_state database with direct SQL. Reads are fine, through
`sstate query` (below) or any read-only SQLite connection.

**[examples/](examples/) is the canonical source for usage examples.**
[quickstart.sh](examples/quickstart.sh) is a runnable round trip on a
fictional plan. [example-plan.md](examples/example-plan.md) walks through
it with the expected `status` output. [queries/](examples/queries/) holds
saved read-only queries. A test runs all of them against the built binary, so
they cannot drift from the CLI. Other docs should link here rather than copy
them.

## Build and install

Go 1.26 or newer. No cgo is needed:

```sh
cd sstate
go build ./cmd/sstate
# or install on your Go binary path:
go install github.com/nickstrad/lab-tools/sstate/cmd/sstate@latest
# verify a new host end to end (scratch dir, fictional plan):
SSTATE=./sstate sh examples/quickstart.sh
```

Configuration comes from flags or the environment. Flags win.

| flag | env | meaning |
| --- | --- | --- |
| `--dir` | `SSTATE_DIR` | coordination directory (required) |
| `--plan` | `SSTATE_PLAN` | plan slug for plan-scoped commands |
| `--actor` | `SSTATE_ACTOR` | your agent identity; required on every mutating command |
| `--json` | | machine-readable output |

Actors are 1–64 characters: lowercase letters, digits and `. _ - @ : /`,
starting with a letter or digit (`opus`, `astra`, `sonnet-2`,
`codex@muse`). Uppercase is rejected rather than folded, so one agent cannot
show up under two spellings. Plan and chunk slugs are lowercase
`[a-z0-9][a-z0-9._-]{0,63}`.

## Data model

```text
plans 1───* chunks 1───* leases          (≤1 unreleased lease per chunk)
              │  └──* chunk_deps *──┘    (chunk → depends_on chunk)
plans 1───* events *───0..1 chunks       (append-only; every change writes ≥1)
schema_migrations                        (versioned, idempotent migrate)
```

| table | columns |
| --- | --- |
| `plans` | id, slug (unique), title, description, created_at |
| `chunks` | id, plan_id, slug (unique per plan), title, detail, owner_side (nullable), status (todo/claimed/in-progress/blocked/review/done), blocked_on, created_at, updated_at |
| `chunk_deps` | chunk_id, depends_on_chunk_id (no self-deps) |
| `leases` | id, chunk_id, holder, scope, acquired_at, heartbeat_at, expires_at, released_at, release_reason (released/expired/completed) |
| `events` | id (autoincrement), ts, actor, plan_id, chunk_id (nullable), type, payload (JSON object) |

Times are stored as fixed-width UTC strings with nanoseconds
(`2026-12-02T03:10:00.000000000Z`), so string order is time order. Events
are ordered by `id`. The schema enforces the invariants as well as the code:

- `UNIQUE INDEX leases_one_unreleased ON leases(chunk_id) WHERE released_at IS NULL`
- triggers reject any `UPDATE` or `DELETE` on `events`, any `DELETE` on
  `leases`, and any change to a released lease;
- `CHECK`s on status, release reason and JSON-object payloads, plus
  foreign keys.

`owner_side` is free text naming the seat family a chunk was planned for
(e.g. `astra`, `opus`). It is advisory. Any actor may hold any chunk's
lease.

## Leases

A lease grants its holder the right to modify a chunk's work: its folder,
branch and artifacts. **Holding the live lease is the only sanctioned way to
change a chunk's work.** `scope` records the folder or path the lease
covers. Set it with `claim --scope PATH`; the default is empty
("unspecified"), because the tool cannot guess your worktree.

- **Unreleased**: `released_at IS NULL`. The schema allows at most one per
  chunk.
- **Live**: unreleased *and* `expires_at > now`. An index cannot reference
  the current time, so liveness is decided inside the claim transaction.
- TTL: `--ttl`, default **15m**, range 1s–168h. `heartbeat` renews it from
  now. `import-legacy` defaults to 24h (see below).

`claim` runs in one `BEGIN IMMEDIATE` transaction:

| unreleased lease on the chunk | result | events |
| --- | --- | --- |
| none | new lease, outcome `acquired` | `lease-acquired` |
| live, held by someone else | **error** `lease_held` naming holder and expiry, exit 3; nothing written. A live lease is never stolen. | — |
| live, held by you | **idempotent renew**: same lease, expiry = now + ttl, outcome `renewed`. A different non-empty `--scope` is an error; release and re-claim to change scope. | `heartbeat` (payload `via: claim`) |
| expired (anyone's) | old lease closed with `release_reason=expired`, new lease inserted, outcome `taken-over` | `lease-expired`, `lease-acquired`, plus `lease-taken-over` when the holder changes |

Claiming a `todo` chunk sets it to `claimed`. Claiming a chunk in any other
non-done status (an orphaned `in-progress`, `blocked` or `review` chunk)
keeps its status, so a takeover continues the work. A `done` chunk cannot be
claimed.

- `heartbeat`: holder only, and the lease must still be live. If your
  lease has expired, you get `lease_expired` (exit 3). Run `claim` again,
  which records the expiry.
- `release`: the holder frees the lease early (`release_reason=released`).
  You may release your own lease even after it expired, as long as nobody
  has taken it over. A `claimed` or `in-progress` chunk returns to `todo`.
  `blocked` and `review` keep their status, because that state outlives
  the holder.
- `complete` sets `done` **and releases the lease**
  (`release_reason=completed`, `lease-released` event).

### Status transitions

`claim` needs no lease. Every other transition requires the actor to hold
the chunk's live lease (`not_holder` / `lease_expired`, exit 3, otherwise).

```text
todo        --claim-->     claimed
claimed     --start-->     in-progress
review      --start-->     in-progress          (rework)
claimed | in-progress           --review-->    review
claimed | in-progress | review  --block-->     blocked      (--reason required)
blocked     --unblock-->   in-progress
claimed | in-progress | review  --complete-->  done         (terminal; releases the lease)
claimed | in-progress           --release-->   todo         (todo, blocked, review: unchanged)
```

The full table lives in `domain.Transition` and is tested cell by cell.
Disallowed moves fail with `invalid_transition` (exit 1).

## Many agents, one database

Nothing assumes two sides. Correctness under concurrency comes from SQLite:

- **WAL** journal mode: readers never block the single writer.
- **busy_timeout = 10s** on every connection, so a writer waits for the lock
  instead of failing immediately.
- **BEGIN IMMEDIATE** for every write transaction (`_txlock=immediate`): the
  write lock is taken before the read-check-insert, so claimers queue
  instead of deadlocking on a read-to-write upgrade. Reads use deferred
  snapshot transactions on a separate pool.
- The **partial unique index** is a schema backstop: even buggy code cannot
  create a second unreleased lease.
- **TTL takeover** replaces "ask Nick" for dead agents: an expired lease can
  be taken by anyone, and the history records it.

Tests race 16 goroutines (each with its own connections) and 12 separate OS
processes on the same claim. Exactly one wins, the rest get `lease_held`,
and exactly one `lease-acquired` event is written. The database must be on
a local filesystem; SQLite locking is unreliable on network filesystems.

## Commands

Put flags before positional arguments. Every command accepts `--dir` and
`--json`; mutating commands need `--actor`. Human output shows local time;
JSON shows UTC (RFC 3339, nanoseconds). See [examples/](examples/) for a
full session.

| command | what it does | JSON on stdout |
| --- | --- | --- |
| `init` | create dir + `state.db`, migrate (idempotent) | `{"dir","db","schema_version"}` |
| `plan create [--title] [--description] <slug>` | add a plan | Plan |
| `plan list` | list plans | `[Plan]` |
| `chunk add [--title] [--detail] [--owner-side] [--dep slug]… <slug>` | add a todo chunk; deps must already exist (so they are acyclic) | Chunk |
| `chunk list` | the plan's chunks | `[Chunk]` |
| `chunk show [--events 20] <chunk>` | chunk, lease history, recent events | Chunk + `"leases":[Lease]`, `"events":[Event]` |
| `claim [--ttl 15m] [--scope PATH] <chunk>` | acquire / renew / take over | `{"outcome","lease":Lease,"previous":Lease\|null,"chunk":Chunk}` |
| `heartbeat [--ttl 15m] <chunk>` | renew your live lease | Lease |
| `release [--message] <chunk>` | free your lease | Chunk |
| `start` / `review` / `unblock` / `complete [--message] <chunk>` | holder-only transitions | Chunk |
| `block --reason R [--message] <chunk>` | holder-only; reason says what blocks and who unblocks | Chunk |
| `note [--chunk C] <text…>` (or text on stdin) | append a note event; replaces appending to log.md | Event |
| `status` | board: statuses, holders, expiries, open deps | `{"plan":Plan,"generated_at","chunks":[Chunk]}` |
| `events [--chunk] [--actor] [--type] [--since T\|DUR] [--after ID] [--limit 100] [--follow] [--interval 2s]` | filter/tail the log; `--limit` keeps the newest N (0 = all), oldest first | `[Event]`; with `--follow`, one Event per line (NDJSON) until SIGINT |
| `export [--out FILE] [--events 20]` | render the board as Markdown (UTC); `--out` writes atomically via temp file + fsync + rename | with `--out`: `{"plan","out","bytes"}` |
| `import-legacy [--plan P] [--ttl 24h] <folder>` | import a legacy folder (below) | `{"plan":Plan,"chunks","leases","notes","warnings":[]}` |
| `query [--limit 1000] [--timeout 30s] (--sql S \| --file F \| -)` | one read-only SQL statement | array of row objects (keys in column order) |

Shapes. Nullable fields are `null`, never omitted, and lists are `[]` when
empty.

- **Plan**: `{"id","slug","title","description","created_at"}`
- **Chunk**: `{"id","plan","slug","title","detail","owner_side"|null,"status","blocked_on","depends_on":[slug],"created_at","updated_at","lease":Lease|null}`.
  `lease` is the unreleased lease, which may be expired; check `live`.
- **Lease**: `{"id","chunk","holder","scope","acquired_at","heartbeat_at","expires_at","released_at"|null,"release_reason"|null,"live"}`
- **Event**: `{"id","ts","actor","plan","chunk"|null,"type","payload":{…}}`.
  Types: `plan-created`, `chunk-added`, `lease-acquired`, `lease-released`,
  `lease-expired`, `lease-taken-over`, `heartbeat`, `status-changed`
  (`from`, `to`, `action`, optional `reason`/`message`), `note` (`text`),
  `legacy-imported`. Lease events carry `lease_id`.

### Errors and exit codes

| exit | meaning |
| --- | --- |
| 0 | success or help |
| 1 | validation or runtime failure (not found, exists, invalid transition, refused query, I/O) |
| 2 | usage: unknown command or flag, wrong argument count |
| 3 | **lease conflict**: `lease_held` (claim contention), `not_holder`, `lease_expired` |

Diagnostics go to stderr as `sstate: <message>`. With `--json`, stdout also
gets one error object:
`{"error":{"code","message","exit","chunk"?,"holder"?,"expires_at"?}}`. Codes:
`usage`, `lease_held`, `not_holder`, `lease_expired`, `invalid_transition`,
`invalid_input`, `not_found`, `exists`, `not_initialized`, `write_refused`,
`runtime`. Commands other than `init` refuse to create a database
(`not_initialized`), so a typo in `--dir` cannot start a stray coordination
folder.

### Ad-hoc read queries

`sstate query` exists because the lab has no `sqlite3` binary. It opens a
**separate** connection with `mode=ro`, `PRAGMA query_only=ON`,
`SQLITE_LIMIT_ATTACHED=0` and a deny-by-default SQLite authorizer. Only
SELECT/read, recursive CTEs, functions other than `load_extension`, and a
short list of read-only PRAGMAs without assignments compile. That
connection is the enforcement: a test runs every write form (INSERT, UPDATE,
DELETE, REPLACE, DROP, CREATE [TEMP], ALTER, ATTACH, DETACH, PRAGMA
assignments, VACUUM, ANALYZE, REINDEX, SAVEPOINT, `WITH … INSERT`) on it
directly and checks the database is unchanged. A statement check also runs
first: exactly one statement, starting with SELECT, WITH, VALUES, EXPLAIN or
an allowed PRAGMA, with `--` and `/* */` comments allowed. It gives a
clearer error message. Refusals are `write_refused`, exit 1. Output is
bounded by `--limit` (default 1000; a truncation notice goes to stderr), and
the query has a `--timeout` (default 30s).

**Direct SQL writes are never sanctioned**, through this command or any
other tool. A Python fallback is fine for reads only:

```sh
python3 -c 'import sqlite3,sys; c=sqlite3.connect("file:"+sys.argv[1]+"?mode=ro", uri=True); print(c.execute(sys.argv[2]).fetchall())' \
  "$SSTATE_DIR/state.db" 'SELECT slug, status FROM chunks'
```

Save useful queries as `.sql` files with a header comment (`-- answers:`,
`-- db:`, `-- date:`, `-- author:`); see [examples/queries/](examples/queries/).
Saved queries are candidates for future read commands.

### Importing a legacy folder

`import-legacy <folder>` reads a pre-sstate coordination folder
(`chunks/<id>.md` with YAML-ish front matter, `claims/<id>`, `log.md`)
in one transaction:

- plan slug = folder name (override with `--plan`), description = the
  log.md preamble;
- one chunk per `chunks/*.md` (dotfiles and other files ignored). `state`
  maps `unclaimed→todo`, the others 1:1; unknown states import as `todo` with
  a warning. `side` becomes `owner_side`, `depends_on` becomes `chunk_deps`
  (unknown or self deps are skipped with a warning), the body becomes
  `detail`, and `blocked_on` is kept for blocked chunks. Every legacy field
  (owner, agent, heartbeat, branch, worktree, output, blocked_on, claim
  marker) is preserved in the `chunk-added` event's `payload.legacy`;
- a **fresh live lease** for each non-done chunk with a legacy owner (or a
  claim marker's first word). The holder is that owner, the scope is its
  `worktree`, and the TTL is `--ttl` (default 24h, so the owner has time to
  notice the migration and start heartbeating). A `todo` chunk with a claim
  becomes `claimed`;
- every `log.md` entry (`### <UTC> <actor> — <kind> <topic>` or
  `## <time> — <Actor>`) becomes a `note` event by the heading's actor,
  lowercased. The original timestamp and heading are kept in the payload.
  Entries without a valid actor are attributed to the importer, with
  `legacy_actor` in the payload;
- a closing `legacy-imported` event summarizes counts and warnings.

Parsing tolerates CRLF, a BOM, missing or unterminated front matter, quoted
values and block lists. A second import of the same plan is refused
(`exists`); nothing is half-imported. The legacy folder is only read.

## Testing

```sh
go test ./...
go test -race ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/sstate-linux ./cmd/sstate
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o /tmp/sstate-macos ./cmd/sstate
```

- **Unit tests per layer**: domain values, the full transition table and the
  lease state machine; service rules against an in-memory store
  (`internal/coordtest`); the SQLite store against temp databases
  (migrations, pragmas, schema triggers and indexes, corrupt-row detection);
  the CLI dispatcher against temp databases (exit codes, JSON shapes,
  injected clock for expiry); and the built executable.
- **Property tests**: a seeded random op generator (claim, heartbeat,
  release, complete, block, start, review, unblock, clock advance) runs
  across up to 8 actors and 5 chunks. It is checked against a reference
  model after every op, on the in-memory store (200 seeds × 300 ops) and on
  real SQLite (25 seeds × 150 ops). Invariants checked: at most one
  unreleased and at most one live lease per chunk; event ids strictly
  increase and earlier events never change; each lease row has exactly one
  `lease-acquired` event; status and holder agree with the model; done
  chunks hold no lease.
- **Concurrency**: goroutines with separate connections and separate OS
  processes race one claim (see above), under `-race`.
- **Examples**: `cmd/sstate` runs `examples/quickstart.sh` with the built
  binary and runs every `examples/queries/*.sql` through `query --file`. It
  skips when no POSIX `sh` exists.
- **Fuzz targets** (native Go fuzzing; the seed corpus runs as part of
  `go test`):

  ```sh
  go test -run '^$' -fuzz '^FuzzLeaseOps$'   -fuzztime=20s ./internal/coord     # op sequences vs model + invariants
  go test -run '^$' -fuzz '^FuzzCLIArgs$'    -fuzztime=20s ./internal/cli       # arbitrary argv; exit code in 0–3, invariants hold
  go test -run '^$' -fuzz '^FuzzQuery$'      -fuzztime=20s ./internal/sqlite    # arbitrary SQL never mutates the DB
  go test -run '^$' -fuzz '^FuzzFrontMatter$' -fuzztime=20s ./internal/legacy
  go test -run '^$' -fuzz '^FuzzParseLog$'   -fuzztime=20s ./internal/legacy
  go test -run '^$' -fuzz '^FuzzParsers$'    -fuzztime=20s ./internal/domain    # actor/slug/ttl/since/text
  go test -run '^$' -fuzz '^FuzzTransition$' -fuzztime=20s ./internal/domain
  ```

## Layout and deviations from GO-CODING-APPROACH.md

`internal/domain` (pure values, transition graph, lease decisions) ←
`internal/coord` (Store interface, Service, typed errors) ←
`internal/sqlite` (store adapter, read-only query) and `internal/legacy`
(pure parser of legacy folders) ← `internal/cli` ← `cmd/sstate` (wiring,
signals, exit).

- **Dependency**: `modernc.org/sqlite` (pure Go, no cgo) is the one
  justified non-stdlib dependency. The standard library has no SQLite.
  Only `internal/sqlite` imports it; `internal/cli` uses its result type and
  error sentinels, while the opener and query function are injected from
  `cmd/sstate`. `go.mod` says `go 1.26.0` because `go mod tidy` normalizes
  it that way with the dependency.
- **Exit code 3** for lease conflicts (the house pattern has 0/1/2), so
  scripts can tell "someone else holds it" from a failure.
- **JSON errors**: with `--json`, the error object goes to stdout as well
  as the stderr line. `--json` is optional, as in `pplx-search`.
- **Entities** (`Plan`, `Chunk`, `Lease`, `Event`) are structs with
  exported fields and `Validate()`, like bu-cloud's result DTOs. Input
  values (`Actor`, `Slug`) are constructed with private state. Stores
  validate every row they read.
- **Deadlines**: there is no network. Write waits are bounded by the 10s
  busy timeout; `query` has its own timeout. SIGINT/SIGTERM cancel the
  context (and end `events --follow`).
- `internal/coordtest` is a test-support package: the in-memory store and
  the property harness, shared by the coord, sqlite and cli tests.
- There is no HTTP frontend.
