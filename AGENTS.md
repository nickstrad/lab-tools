# Repository instructions

Follow the global agent protocol in `/root/AGENTS.md`, including fresh worktrees,
independent reviews and state checkpoints. Read `STATE.md` and the relevant
tool's state file before working. Commit and push only when authorized.

Tools in this repo are written in **Go or bash**. New tools default to Go;
bash is for thin wrappers and glue, and bash follows the same conventions as the Go code (naming, structure, strict error handling) so the repo reads as one language family. Other languages require a recorded owner
exception. mstate's existing Python implementation is the known exception:
see [the Go conversion plan](docs/mstate-go-conversion-plan.md). Changes to
that implementation and its Python test harness remain within this exception
until parity is complete. Do not begin conversion without a conversion brief.

For new Go tools, follow [GO-CODING-APPROACH.md](GO-CODING-APPROACH.md).

## Save the system scripts you run

When you investigate how this Linux host behaves (memory, swap, CPU, disk,
network, processes, the kernel or services), save the commands you ran as a
script in [agent-scripts/](agent-scripts/README.md) in the same session, even
a few commands, so they can be studied and reused later. Leave out git
commands, tests of repo code, and file and code searches. Check the index
first and skip a script that would mostly repeat an existing one. Put each
script in its own topic folder (scripts from the same domain may share one)
with a `README.md` holding a short write-up and a text visual drawn with the
`draw-visual` skill (in `agent-skills/`). Have the
lighter model write those: Sonnet in Claude Code, Sol in Codex, Carbon in
Antigravity. Give the script the header the README describes, and add a line
to its index.

## Docker state and disk cleanup

Lab VMs prune Docker automatically with [vm-cleanup](vm-cleanup/README.md):
build cache unused for more than 96h, dangling images, and images no container
references that are older than 7 days. [vm-cleanup/PROTOCOL.md](vm-cleanup/PROTOCOL.md)
is the canonical rule.

- When you create a Docker image, volume or container that must survive cleanup,
  label it `cleanup.keep=true` at creation (`docker build|run|volume create
  --label cleanup.keep=true`, or `labels:` in compose). A labeled container also
  protects its image and the volumes it mounts. Unlabeled means prunable. Build
  cache cannot be labeled; age is its only rule.
- Err on the side of remaking or reloading to keep disk usage low. Prefer
  artifacts that can be rebuilt or re-pulled from source (a Dockerfile or
  compose file committed in a repo) over local-only state. Do not treat local
  Docker state as precious. If something would hurt to lose, label it or make
  it reproducible; never exempt the whole disk from cleanup.
