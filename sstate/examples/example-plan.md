# Example plan walkthrough (fictional)

`example-plan` is a made-up plan used by [quickstart.sh](quickstart.sh) and
by the tests that keep these examples in sync with the CLI. The actors
`alice` and `bob` and the chunks below are fictional. Run the whole thing
against a scratch directory:

```sh
SSTATE=./sstate sh examples/quickstart.sh            # new mktemp dir
SSTATE=./sstate sh examples/quickstart.sh /tmp/demo  # or a dir you choose
```

## 1. Set up

```sh
export SSTATE_DIR=/tmp/demo SSTATE_PLAN=example-plan
sstate init
sstate plan create --actor alice --title "Example plan (fictional)" example-plan
sstate chunk add --actor alice --owner-side team-a --title "Write the schema" schema
sstate chunk add --actor alice --owner-side team-b --title "Build the API" --dep schema api
sstate chunk add --actor alice --title "Write the docs" --dep api docs
sstate chunk add --actor alice --title "Set up CI" ci
```

`--dep` names a chunk that already exists in the plan, so dependencies are
acyclic. `--owner-side` records which team or seat family the chunk was
planned for. It does not reserve the chunk: any actor can claim any chunk.

## 2. Lease, contend, finish

```sh
sstate claim --actor alice --ttl 15m --scope /tmp/demo/work/schema schema
sstate heartbeat --actor alice --ttl 30m schema
sstate claim --actor bob schema          # exit 3: alice holds a live lease
sstate start --actor alice schema
sstate complete --actor alice --message "schema landed" schema   # also releases the lease
```

bob's failed claim prints
`sstate: chunk schema is leased by alice until <UTC time>` and exits 3. With
`--json`, stdout carries
`{"error":{"code":"lease_held","holder":"alice","expires_at":"…",…}}`.
If alice stopped heartbeating and her lease expired, bob's claim would
succeed instead. The history would then show `lease-expired`,
`lease-acquired` and `lease-taken-over`.

## 3. Read the state

After the script finishes, `sstate status` shows this (times are local; the
columns are padded to fit the content):

```text
Plan example-plan — Example plan (fictional) (as of 2026-12-02 02:41:17 UTC)
todo 3, done 1

CHUNK   STATUS  SIDE    HOLDER  LEASE EXPIRES  OPEN DEPS  TITLE
schema  done    team-a  -       -              -          Write the schema
api     todo    team-b  -       -              done       Build the API
docs    todo    -       -       -              api        Write the docs
ci      todo    -       -       -              -          Set up CI
```

`OPEN DEPS` lists the dependencies that are not done yet. It shows `done`
when every dependency is done and `-` when the chunk has none. A chunk under
a live lease shows its holder and `<local expiry> (in 12m)`. An expired,
unreleased lease shows `<holder> (expired)`. `sstate status --json` has
the same data as `{"plan":{…},"generated_at":"…","chunks":[…]}`.

Further reads:

```sh
sstate events --limit 20                    # newest 20 events, oldest first
sstate events --chunk schema --json         # one chunk's history
sstate export --out /tmp/demo/BOARD.md      # Markdown board, written atomically
sstate query --file examples/queries/blocked-or-waiting.sql
```

The saved queries in [queries/](queries/) are read-only `.sql` files. Each
starts with a header comment (`-- answers:`, `-- db:`, `-- date:`,
`-- author:`).
