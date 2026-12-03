---
title: Antigravity CLI permissions and hands-free approvals
summary: How to avoid repeated Ctrl+K approvals for agy and subagents using Shift+Tab modes, /permissions allowlists, or --dangerously-skip-permissions.
tags: [agy, antigravity, permissions, subagents, cli, nickstradlab]
updated: 2026-12-03
---

In Antigravity CLI (`agy`), leading env vars like `CGO_ENABLED=0 GOOS=... go ...`
bypass narrow rules such as `command(go)` and re-trigger `Ctrl + K` prompts for
parent and subagent runs. Rules evaluate strictly as `Deny > Ask > Allow`.

Three ways to run hands-free on a trusted lab box:
1. Live mode switch: press `Shift + Tab` (`default` → `accept-edits` → `auto`);
   use `Ctrl + K` to fast-approve or `Alt + J` to jump to a waiting subagent.
2. Live allowlist: run `/permissions` → **Project** (or **Global**) → **allow**
   tab → press `A` → add `command(*)` (ensure no `command(*)` exists in **ask**).
3. Zero-prompt CLI flag: launch or resume with
   `agy --dangerously-skip-permissions --conversation <id>` (or `--mode auto`).

See the [full procedure and safety notes](../writeups/agy-permissions.md).
