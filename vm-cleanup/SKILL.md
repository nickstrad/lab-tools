---
name: vm-cleanup
description: Evaluate a lab VM's disk, find new disk-growth scenarios, extend and run the evidence-based cleanup script (Go build cache + Docker pruning with the cleanup.keep=true label opt-out), and record results in the per-environment scenario write-ups. Use when a VM's disk is filling, when the disk guard records an ASK, or for routine disk hygiene.
---

# vm-cleanup operating loop

Files in this folder:
- [`cleanup.sh`](cleanup.sh) is the script.
- [`PROTOCOL.md`](PROTOCOL.md) defines the `cleanup.keep=true` label and the
  err-toward-remaking rule.
- [`scenarios/`](scenarios/README.md) holds one write-up per environment.

On vm-1 the disk guard (`/root/bin/disk-guard.sh`, systemd `disk-guard.timer`,
state in `/root/runs/disk-guard/`) runs an installed copy,
`/root/bin/vm-cleanup.sh --apply --include-anon-volumes`, when the root disk
reaches 93%.

## 1. Evaluate the machine fresh

Do not reuse an earlier write-up's numbers. Measure now:

- `df -h /` and the guard's last record:
  `cat /root/runs/disk-guard/last-action.txt` and `tail /root/runs/disk-guard/disk-guard.log`.
- The big consumers:
  - `du -xh --max-depth=1 / /root /root/Software /tmp 2>/dev/null | sort -rh | head -30`
  - `docker system df`
  - the lab-tools `disk-usage.sh --docker /root`
- The Docker last-used report, if the reporter exists:
  `/root/runs/disk-guard/docker-last-used.sh`.
- Compare with the environment's write-up (`scenarios/<env>.md`): what is new
  since its last entry?

## 2. Look for new disk-growth scenarios

Look for anything that grows and is not in the write-up. Examples: a new tool,
a new build pattern (new Dockerfiles, new image families), a new cache
directory, a new artifact producer (test temp dirs, run output, worktree
farms, database snapshots).

For each new scenario:
- Add it to `scenarios/<env>.md` in the shape that
  [`scenarios/README.md`](scenarios/README.md) defines.
- If it fits the script's shape, **extend `cleanup.sh`** to cover it. It fits
  when it is a rebuildable cache or artifact with a last-used or age signal you
  can read at runtime. Keep the same discipline: gather evidence at runtime, use
  a stated threshold, make dry-run show exactly what apply would do, and honor
  the label where the resource can carry one. Note the extension and its
  threshold in the write-up.
- If it does not fit (it needs a human judgment, like dirty worktrees), mark it
  write-up only.

Also flag **unlabeled things that look precious** in the write-up. Examples:
long-lived named volumes with real data, or hand-built images with no
Dockerfile in any repo. For each one, recommend either *label it*
(`cleanup.keep=true`, see PROTOCOL.md) or *make it rebuildable* (commit the
Dockerfile or compose file, or a seed/restore script). Prefer rebuildable:
err on the side of remaking or reloading to keep disk usage low.

## 3. Run: dry-run, read, apply

1. `./cleanup.sh` (dry-run). Read the evidence. Check that the
   `protected (cleanup.keep=true)` lines match what you expect, and that no
   candidate belongs to work running right now (`pgrep -af "docker (build|run|compose)"`).
2. `./cleanup.sh --apply` (add `--include-anon-volumes` to match the guard).
   Save its output with the run.
3. Record the date, before/after `df`, and the reclaimed amount per category in
   the write-up's run history.
4. If you changed `cleanup.sh`, re-install the guard's copy once the change has
   landed on lab-tools `main`:
   `install -m 0755 vm-cleanup/cleanup.sh /root/bin/vm-cleanup.sh`.

## Safety rules

- Kill nothing. Do not stop containers, builds or agent sessions to free space.
- Touch no running workload's data. Leave containers and anything they
  reference alone.
- Volumes stay report-only unless the owner rules otherwise for that scenario.
  The one standing exception is unreferenced *anonymous* volumes older than 12
  hours (`--include-anon-volumes`), which the guard already removed before this
  script existed.
- Never `docker system prune`, never force-remove an image or volume, and never delete
  `/var/lib/docker` or `/var/lib/containerd` directly.
- Worktrees, repo checkouts, `/root/runs`, databases and the kb are never
  cleanup targets for this script.
