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

## Save the system and git scripts you run

When you investigate how this Linux host behaves (memory, swap, CPU, disk,
network, processes, the kernel or services), or run a git sequence, save the
commands you ran as a script in [agent-scripts/](agent-scripts/README.md) in
the same session, even a few commands, so they can be studied and reused
later. Comment each git command so the owner can learn from it. Leave out
tests of repo code and file and code searches. Check the index first and skip
a script that would mostly repeat an existing one, which is common for routine
git such as commit and push. Put each script in its own topic folder (scripts
from the same domain may share one) with a `README.md` holding a short
write-up and an ASCII art visual. Have the lighter model write those: Sonnet
in Claude Code, Sol in Codex, Carbon in Antigravity. Give the script the
header the README describes, and add a line to its index.
