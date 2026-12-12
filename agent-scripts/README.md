# agent-scripts

System scripts that agents wrote and ran during a session to answer a
question about how this Linux host behaves: memory, swap, CPU, disk, network,
processes, the kernel and services. Git command sequences are kept here too,
with comments explaining each command, for learning git. Scripts are kept so
the method can be studied, rerun and turned into a proper tool later. They are
not maintained tools: each one records what was true when it ran. Finished
tools belong in their own folder or in [learn/](../learn/).

## Layout

One folder per script, named for its topic (`swap/`, `git/`). Scripts that
belong to the same domain can share a folder, such as several git sequences in
`git/`. Each folder holds its scripts and a `README.md` with:

- a short write-up: the question, how to run it, how to read the output and
  the takeaway;
- a quick ASCII art visual of the concept, in a ```text block, plain ASCII, at
  most 72 columns.

Have a lighter model write the README and visual: Sonnet in Claude Code, Sol
in Codex, Carbon in Antigravity. Check it before committing.

## Adding a script

- Save each system script you run to answer a question about the host, and
  each git sequence you run, in the same session, even short ones. Commands
  typed straight into a shell count; save them as a script.
- In git scripts, put a comment above each command saying what it does and
  how to read its output. Keep state-changing steps (commit, push, reset)
  behind an explicit flag so a rerun only inspects.
- Leave out tests of a repo's own code, file and code searches, and other
  one-off project lookups.
- Check the index first. If an existing script already covers the same
  commands (routine git such as commit and push often repeats), don't add
  another. Add a script only when it shows something new: a different
  command, flag or way to read the output. A small variation can go into the
  existing script as an extra commented step instead.
- Give the script a descriptive name (`swap-history.sh`) and start it with a
  header comment: what it answers, the context that prompted it, how to read
  its output, the date, the author (agent and model) and whether it changes
  anything. Follow the repo's bash conventions (`set -euo pipefail`).
- Prefer read-only scripts. If one changes state, say so in its header and in
  its index line.
- Add one line to the index below, newest first. Keep secrets out.

## Index

| Folder | Script | Date | Author | Answers |
| --- | --- | --- | --- | --- |
| [git](git/README.md) | [commit-and-push.sh](git/commit-and-push.sh) | 2026-12-12 | Claude (Opus 5.5) | How to inspect, stage named paths, commit and push to main, with each git command explained. Commits and pushes only with `--commit`. |
| [swap](swap/README.md) | [swap-history.sh](swap/swap-history.sh) | 2026-12-12 | Claude (Opus 5.5) | Why swap shows Used when RAM is plentiful: compares swap-out history (pswpout, pswpin) with current si/so. |
