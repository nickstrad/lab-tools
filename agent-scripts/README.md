# agent-scripts

System scripts that agents wrote and ran during a session to answer a
question about how this Linux host behaves: memory, swap, CPU, disk, network,
processes, the kernel and services. Scripts are kept so the method can be
studied, rerun and turned into a proper tool later. They are not maintained
tools: each one records what was true when it ran. Finished tools belong in
their own folder or in [learn/](../learn/).

## Layout

One folder per script, named for its topic (`swap/`). Scripts that belong to
the same domain can share a folder, such as several disk checks in `disk/`. Each folder holds its scripts and a `README.md` with:

- a short write-up: the question, how to run it, how to read the output and
  the takeaway;
- a quick text visual of the concept, drawn with the
  [draw-visual](../agent-skills/draw-visual/SKILL.md) skill: a Mermaid source in
  the folder's `diagrams/`, rendered into a ```text embed, at most 72 columns.
  When the idea is a before/after state rather than a flow, a hand-drawn ASCII
  sketch is fine, as the skill itself advises.

Have a lighter model write the README and visual: Sonnet in Claude Code, Sol
in Codex, Carbon in Antigravity. Check it before committing.

## Adding a script

- Save each system script you run to answer a question about the host, in the
  same session, even short ones. Commands typed straight into a shell count;
  save them as a script.
- Leave out git commands, tests of a repo's own code, file and code searches,
  and other one-off project lookups.
- Check the index first. If an existing script already covers the same
  commands, don't add another. Add a script only when it shows something new: a different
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
| [swap](swap/README.md) | [swap-history.sh](swap/swap-history.sh) | 2026-12-12 | Claude (Opus 5.5) | Why swap shows Used when RAM is plentiful: compares swap-out history (pswpout, pswpin) with current si/so. |
