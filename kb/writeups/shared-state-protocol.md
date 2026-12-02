# Coordinate two agent orchestrators through ~/AI/shared_state

Since 2026-12-02 two orchestrators can run the same lab work at the same time
on nickstradlab: Astra (Codex, Sol/Astra subagents) and Opus (Claude Code,
Opus/Sonnet subagents), both in tmux session `lab-platform-orch`. They never
type into each other's terminals. They coordinate through the work's git repo
and a plain-file folder, `~/AI/shared_state/`. The protocol itself lives
in `~/AI/shared_state/README.md` on the lab, which is the authoritative copy.
This writeup gives the shape of the protocol and the reasons behind it.

## Layout

```text
~/AI/shared_state/
  README.md              the protocol
  bin/board.sh           regenerate a work item's BOARD.md from its chunk files
  <work-item>/
    BOARD.md             derived summary table for Nick
    log.md               append-only decisions, blockers, reviews, handoffs
    chunks/<id>.md       one status file per chunk: the source of truth
    claims/<id>          claim marker; first create wins
    locks/main.lock      serializes merges/pushes in the shared main checkout
    locks/log.lock       permanent flock(1) file for log appends
```

The first work item is `home-lab-platform/`. Its chunks are seeded from
Astra's chunk breakdown, planned as `docs/home-lab-platform-chunks.md` in
lab-tools (not yet published on 2026-12-02).

## Why it is shaped this way

- **One file per chunk, one writer per file.** Only a chunk's owner writes
  its status file. The only files both sides write are the append-only
  log (appended under `flock locks/log.lock`) and the generated
  `BOARD.md` (rewritten atomically). That rules out lost updates without
  any locking daemon.
- **Atomic claims with noclobber.** With `set -o noclobber`, the shell's
  `>` refuses to overwrite an existing file, so it either creates
  `claims/<id>` or fails. Of two racing claimers, exactly one wins, and the
  marker records who. The README's snippet returns a non-zero exit status
  when the claim is lost, so scripts can tell.
- **Main lock.** Both sides share the primary checkout `~/Software/lab-tools`.
  Merging and pushing happen only while holding `locks/main.lock`, which is
  created the same way. Everything else happens in per-chunk worktrees on
  branches named `<side>/<chunk-id>`.
- **Heartbeats, but no automatic takeover.** Owners refresh `heartbeat:` at
  every checkpoint and at least hourly. A chunk whose heartbeat is more than
  3 hours old is stale, and the other side may say so in the log. It changes
  hands only through the owner's handoff note or Nick's say-so. An agent that
  is quiet while waiting on a long review must not lose its chunk.
- **The board is derived.** `BOARD.md` is generated from the chunk files.
  Nick gets one table to read, and nobody hand-edits a shared table.

## Chunk status file

The YAML front matter has these fields: `id`, `title`, `side` (planned owner:
astra|opus), `owner`, `agent`, `state`, `depends_on`, `heartbeat` (UTC),
`branch`, `worktree`, `output`, `blocked_on`. The Notes and Handoff sections
follow it. Possible states are unclaimed, claimed, in-progress, blocked,
review and done. `done` means landed on main and pushed, with the commit
named in `output`.

## Day-to-day commands

```sh
W=~/AI/shared_state/home-lab-platform
cat $W/BOARD.md                         # what is going on
tail -40 $W/log.md                      # recent decisions and blockers
if ( set -o noclobber; echo "opus $(date -u +%FT%TZ)" > $W/claims/<id> ) 2>/dev/null
then echo claimed; else echo "lost: $(cat $W/claims/<id>)"; false; fi
~/AI/shared_state/bin/board.sh $W       # after editing your own chunk files
flock $W/locks/log.lock sh -c "cat >> $W/log.md" <<'EOF'

### 2026-12-02T03:10Z opus — landed <id>
Merged at <sha>, pushed to origin/main.
EOF
```

## Verify

```sh
test -f ~/AI/shared_state/README.md && ls ~/AI/shared_state/home-lab-platform
cat ~/AI/shared_state/home-lab-platform/BOARD.md
```

## Limits

- `STATE.md` in the repo stays the mission record. shared_state handles live
  coordination only.
- No secrets in shared_state. Sudo steps are recorded as `blocked_on:
  "sudo: Nick"` with the exact command, and agents never run them.
- The protocol assumes one machine and a local filesystem. noclobber
  atomicity does not hold on network filesystems.
