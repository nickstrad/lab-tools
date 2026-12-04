# drive-sync: open questions

As of 2026-12-03. Each one says what the plan assumes until it is decided.

1. **Drive access scope.** `drive.readonly` is enough for `pull` only;
   `push` needs `drive` (full access to the account's Drive), because
   `drive.file` only sees files rclone created itself and would not see the
   lesson folders. The `root_folder_id` setting narrows what rclone touches,
   but it is not a permission boundary.
   *Assumed:* full `drive` scope, since push is planned. Start read-only if
   push is deferred.

2. **Pull only, or pull and push from day one?** Push needs the wider scope
   and the privacy scan.
   *Assumed:* build pull first, push second (see PLAN.md, Build order).

3. **When a Drive file changed and the local copy also changed**, should
   pull keep a backup of the local copy and take Drive's (`--backup-dir`), or
   keep the local copy and report it (`--ignore-existing`)?
   *Assumed:* `--backup-dir`, since Drive owns lesson files.

4. **Google Docs export format.** Markdown needs a recent rclone and loses
   some formatting such as tables. DOCX keeps formatting but isn't readable
   in a terminal or easy to diff.
   *Assumed:* `md`, falling back to `docx`.

5. **Where the Drive token lives.** It's in `~/.config/rclone/rclone.conf`
   by default. artifact-backup instead loads rclone config from Infisical
   through `lab-secrets run`. An OAuth token can be supplied as
   `RCLONE_CONFIG_GDRIVE_TOKEN`, but rclone then can't save refreshed
   access tokens, so it refreshes on every run (that works, since the
   refresh token is long-lived).
   *Assumed:* local `rclone.conf` first; move to Infisical later if wanted.

6. **Which Google account.** The folder is opened as account `/u/4/` in the
   browser. Confirm which account owns it and whether the scheduled task
   writes as that same account. If it writes as another account, the folder
   must be shared with the one rclone uses.

7. **Commit lesson files to git?** `learn/systems-performance/` would grow
   by a few small files a day (96 lessons). That's fine for scripts and
   Markdown. Raw output in `runs/` could be large or sensitive.
   *Assumed:* commit lesson files and `result.md`; add `runs/` to
   `.gitignore` unless the files are small and reviewed. Decide before the
   first commit.

8. **Where pull runs.** The plan runs it on the lab box, where lessons are
   executed. Should the Mac also pull (for reading on the go), or only get
   files through git?
   *Assumed:* lab box only. The Mac gets them through git.

9. **Run a Doc-aware check?** Should `status` also compare the ledger in the
   exported master Doc with the local lesson folders, and flag a delivered
   lesson that has no folder locally (a missed pull) or a result that hasn't
   been pushed?
   *Assumed:* not in the first version.

10. **Duplicate names in Drive.** Drive allows two items with the same name
    in one folder (for example after a retried delivery), and rclone then
    warns and picks one. Should the script fail, or warn and continue?
    *Assumed:* warn and continue, and list the duplicates in the summary.
