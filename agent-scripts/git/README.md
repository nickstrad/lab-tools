# commit-and-push

Answers: how does one file get from an edit to `origin/main`, and which git command shows each step? Run without arguments, the script only inspects. Never pass `--commit` unless you mean to commit and push.

## Run

```sh
bash agent-scripts/git/commit-and-push.sh
```

## Visual

```text
 working tree --git add--> staging area --git commit--> local main
 (files on disk)            (the index:                  (commits)
                             next commit)                    |
      |                          |                        git push
      |                          |                           v
      |                          |                      origin/main
      |                          |                      (GitHub copy)
      v                          v                           v
 git diff               git diff --cached        git status -sb
 (edits not yet         (what the next           (ahead/behind)
  staged)                commit will hold)       git log --decorate
                                                 (HEAD, main, origin)
```

## Reading the output

- `git status -sb` prints `## main...origin/main`. With nothing after it, local main and origin/main are at the same commit. `[ahead 1]` would mean one unpushed commit.
- ` M AGENTS.md` and ` M index.md` are tracked files edited but not staged. `?? agent-scripts/` is untracked: git ignores it until `git add`.
- `git diff --stat` summarises only unstaged edits to tracked files: 2 files, 13 insertions. Untracked files do not appear.
- `git log --oneline --decorate -5` shows `(HEAD -> main, origin/main, origin/HEAD)` on `c5725cf`. All three names on one commit confirms nothing is waiting to push.
- With `--commit`, the script also stages only the named paths, prints `git diff --cached --stat`, commits, and pushes.

## Takeaway

Each git command looks at one gap between stages. Check all of them before a commit so only the files you meant to ship go out.
