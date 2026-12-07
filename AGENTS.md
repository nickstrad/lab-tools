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
