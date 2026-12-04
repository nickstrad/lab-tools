# drive-sync: build plan

Written 2026-12-03. Read [README.md](README.md) first for context.

## Goal

1. New lesson files in Drive show up in `learn/systems-performance/` on the
   lab box without a manual download.
2. Results Nick writes there get back to the matching Drive lesson folder.
3. Nothing is ever deleted or silently overwritten on either side.

## Non-goals

- A true two-way sync (`rclone bisync`). Google Docs are not real files:
  rclone exports them on download (to `.md` or `.docx`), and the exported
  copies cannot be uploaded back as the same Doc. Two writers (the scheduled
  task and Nick) also make conflicts likely. Each direction has one owner
  instead.
- Committing to git automatically. Pulled files are committed by hand after
  review.
- Editing the master Doc. The scheduled task keeps the ledger.

## Design

Use **rclone** with a Google Drive remote. Rclone is already used by
[artifact-backup](../../artifact-backup/README.md) and is installed on the Mac
(Homebrew) and on the lab box (`~/.local/bin/rclone`, but outdated; see
Changes needed).

Two one-way commands, each copying only what its side owns:

| Command | Direction | What it copies | rclone verb |
| --- | --- | --- | --- |
| `pull` | Drive → repo | Everything under the lab root, including the master Doc exported as Markdown | `rclone copy` |
| `push` | repo → Drive | Only result files in lesson folders (allowlist below) | `rclone copy` |

`copy` never deletes at the destination. Never use `rclone sync` or `move`.

### Local layout

```
learn/systems-performance/
├── Systems Performance Lab.md       master Doc snapshot (read-only copy)
├── 00 Starter Kit/
└── Daily Lessons/
    └── 2026-12-03_C01-L02_elapsed-vs-cpu/
        ├── ...lesson files from Drive...
        ├── result.md                written by Nick, pushed
        └── runs/                    raw output from real runs, pushed
```

Keep Drive's folder names exactly, spaces included, so paths map one to one.
Scripts must quote every path.

### Pull rules

- `rclone copy gdrive: "$LOCAL_ROOT" --drive-root-folder-id "$FOLDER_ID"`.
- Google Docs export as Markdown (`--drive-export-formats md`), falling back
  to `docx` when Markdown export is not available. Check the rclone version
  for the `md` export format (see Changes needed, step 1).
- **Don't clobber local edits.** Lesson files are snapshots, so a changed
  file in Drive means a new version. Use `--backup-dir` (for example
  `learn/systems-performance/.drive-sync/conflicts/<timestamp>/`) so that any
  local file a pull would overwrite is moved aside instead of lost. Or skip
  existing files with `--ignore-existing` and report them. Pick one in
  OPEN-QUESTIONS.md, Q3.
- Exclude a local file that matches a push allowlist entry from being
  overwritten by pull (`--exclude` the same patterns), so a Drive-side
  template never replaces Nick's filled-in `result.md`.

### Push rules

- Upload only an allowlist, from `Daily Lessons/*/` only:
  - `result.md`
  - `runs/**` (raw output, for example `timing.txt`, `source-map.txt`, `inventory.txt`)
- Use an rclone filter file checked in as `learn/drive-sync/push-filter.txt`, for
  example:
  ```
  + /Daily Lessons/*/result.md
  + /Daily Lessons/*/runs/**
  - **
  ```
- Never upload the master Doc snapshot, starter kit or lesson scripts.
- **Privacy check before upload.** The Doc says artifacts must exclude
  secrets, full environment dumps, kubeconfigs and payloads. `push` should
  scan the files it will send (for example with `rg -i
  'token|secret|password|BEGIN .*PRIVATE KEY|kubeconfig'`) and stop if it
  finds a match, unless `--force` is given. Always print the file list and
  support `--dry-run`.

### Script interface

`learn/drive-sync/drive-sync.sh`, Bash, Linux first (it also works on the Mac with
Homebrew rclone):

```
drive-sync.sh check            rclone version, remote exists, folder readable, local root writable
drive-sync.sh pull [-n]        Drive -> learn/systems-performance
drive-sync.sh push [-n]        results -> Drive (allowlist + privacy scan)
drive-sync.sh status           rclone check --one-way in both directions: what's new on each side
```

Configuration through environment variables with defaults:

| Variable | Default |
| --- | --- |
| `DRIVE_SYNC_REMOTE` | `gdrive` |
| `DRIVE_SYNC_FOLDER_ID` | `1xcg7LrY-kGWjalJZaddr7pSKpx1P08uj` |
| `DRIVE_SYNC_LOCAL` | `<repo>/learn/systems-performance` |

Behavior:
- `set -euo pipefail`. Exit 0 on success, 1 on failure, 2 on bad usage. This
  matches the other repo scripts.
- Every run logs a one-line summary (files copied, skipped, backed up) and
  writes the rclone log to `learn/systems-performance/.drive-sync/last-<cmd>.log`
  (ignored by git).
- Take a `flock` on `.drive-sync/lock` so a timer run and a manual run don't
  overlap.
- `-n` passes `--dry-run` to rclone.

### Schedule

A systemd **user** timer on the lab box, the same pattern as
`artifact-backup/systemd/`:

- `learn/drive-sync/systemd/drive-sync-pull.service`: runs `drive-sync.sh pull`.
- `learn/drive-sync/systemd/drive-sync-pull.timer`: daily at 19:30
  America/Chicago, half an hour after lesson delivery, with
  `Persistent=true`.
- No timer for `push`. Pushing results is a deliberate step, after reviewing
  them.
- Lingering (`loginctl enable-linger nick`) if it should run while logged
  out. artifact-backup needs the same.

## Changes needed

### On the lab box (nickstradlab)

1. **Update rclone.** It has v1.60.1-DEV (2022). Install a current release
   into `~/.local/bin` (`curl https://rclone.org/install.sh | sudo bash` puts
   it in `/usr/bin`; or download the zip and copy the binary). Then confirm
   that `rclone help backend drive` lists `md` under export formats.
2. **Create the Drive remote.** The box has no browser:
   - On the Mac: `rclone authorize "drive"`. Sign in with the Google account
     that owns the lab folder, the one at `/u/4/` in the browser, which may
     not be the default account.
   - On the lab box: `rclone config` → new remote `gdrive` → type `drive` →
     scope (see OPEN-QUESTIONS.md, Q1) → `root_folder_id` =
     `1xcg7LrY-kGWjalJZaddr7pSKpx1P08uj` → paste the token from the Mac
     when asked "Use web browser to automatically authenticate?" (answer
     `n`).
   - Check: `rclone lsd gdrive:` lists `00 Starter Kit` and `Daily Lessons`.
3. **Keep the credentials out of git.** The token lives in
   `~/.config/rclone/rclone.conf` (mode 600). If it should move to Infisical
   like artifact-backup's R2 keys, see OPEN-QUESTIONS.md, Q5.

### In this repo

4. `learn/drive-sync/drive-sync.sh`, `learn/drive-sync/push-filter.txt` and
   `learn/drive-sync/systemd/drive-sync-pull.{service,timer}`.
5. `.gitignore`: add `learn/systems-performance/.drive-sync/`.
6. `learn/README.md`: change the drive-sync row from planned to built, and
   add a section for `systems-performance/`. The README says every script
   in `learn/` only reads from the host; drive-sync writes files, so reword
   that line. Explain that `systems-performance/` is synced from Drive,
   that lesson files are snapshots, and what to edit (only `result.md` and
   `runs/`).
7. `index.md`: update the drive-sync row (it points at `learn/drive-sync/`) from "planned" to the built tool.
8. Replace this folder's "Status: planned" line in README.md with usage.

### In the master Google Doc (optional, done by Nick or the scheduled task)

9. Add a line to the artifact protocol section: results may also arrive
   through `drive-sync push` into `Daily Lessons/<lesson>/result.md` and
   `runs/`. This lets the scheduled task look for them there when it
   updates the ledger.

## Build order

1. Update rclone and create the remote (Changes 1–3). Check by hand with
   `rclone lsf -R gdrive: | head`.
2. Write `check` and `pull` with `-n`. Dry-run, read the file list, then run
   for real.
3. Look at what Google Docs exported to. Adjust `--drive-export-formats`.
4. Write `push` with the filter file and privacy scan. Test with `-n` and a
   throwaway `result.md` in one lesson folder, then for real. Confirm in the
   Drive web UI that it appeared in the right folder and nothing else
   changed.
5. Add `status`.
6. Install the timer. Run `systemctl --user start drive-sync-pull.service`
   once and read the journal.
7. Repo docs (Changes 5–8). Commit.

## Acceptance checks

- [ ] `drive-sync.sh check` passes on the lab box.
- [ ] `pull` on an empty local root reproduces Drive's folder tree, with the
      master Doc and lesson Docs as readable `.md` (or `.docx`) files.
- [ ] Running `pull` twice in a row copies nothing the second time.
- [ ] Editing a lesson's `result.md` locally, then running `pull`, leaves the
      edit in place.
- [ ] A file changed in Drive that was also changed locally ends up in the
      backup directory, not lost.
- [ ] `push -n` lists only `result.md` and `runs/**` files.
- [ ] `push` refuses a `result.md` containing the word `password` without
      `--force`.
- [ ] Nothing in Drive is deleted or renamed by any command.
- [ ] The timer runs at 19:30 Central, and `journalctl --user -u drive-sync-pull` shows a summary.
- [ ] `git status` after a pull shows only new lesson files, no `.drive-sync/` state.
