---
name: save-ongoing-work
description: Save the work in the current thread so it can be picked up later. Writes a folder under ~/AI/ongoing-work with a self-contained HANDOFF.md, copies of the artifacts that would otherwise be lost, and resume.sh, which reopens this exact CLI session (Claude Code, Codex or Antigravity). Also keeps ~/AI/ongoing-work/INDEX.md current. Use when the user says "save ongoing work", "save this thread", "write a handoff", "park this", "I'll come back to this later", or types /save-ongoing-work.
---

# save-ongoing-work

Leave a folder that lets someone with **no memory of this thread** (the user later, or a fresh agent) understand the work and continue it, and that can reopen this exact session.

```
~/AI/ongoing-work/
  INDEX.md                     every saved piece of work, newest first, with its resume command
  <YYYY-MM-DD>-<slug>/
    HANDOFF.md                 start here
    artifacts/                 copies of things that exist nowhere durable
    resume.sh                  reopens this CLI session in the right directory
    meta                       key: value metadata (title, cli, cwd, session, status, transcript)
```

The helper script lives next to this file: `scripts/ongoing-work.sh` (in Claude Code, `${CLAUDE_SKILL_DIR}/scripts/ongoing-work.sh`; otherwise resolve this skill's directory, e.g. `~/.codex/skills/save-ongoing-work/` or `~/.gemini/config/skills/save-ongoing-work/`).

## Steps

1. **Know which CLI you are**, from your own identity, not the environment: Claude Code → `claude`, Codex → `codex`, Antigravity → `agy`. Nested agents inherit their parent's variables (a Codex run started by Claude still sees `CLAUDE_CODE_SESSION_ID`), so never infer the CLI from env vars alone.

2. **Create or update the folder.** Pick a short title for the work, not the last message.
   ```sh
   ongoing-work.sh init --cli <claude|codex|agy> --title "<title>" --cwd "<main working dir>"
   ```
   It prints the folder path. The session id comes from `$CLAUDE_CODE_SESSION_ID` (claude) or `$CODEX_THREAD_ID` (codex). **Antigravity** has no env var: run `agy conversations list`, find this conversation, and pass `--session <id>`. If there is no id, `resume.sh` falls back to "continue the most recent session in that directory", and says so. Saving the same session again reuses its folder, so you can re-run the skill to refresh a handoff.

3. **Gather the state. Check it, don't recall it.** Run commands rather than trusting memory:
   - every repo touched: `git -C <repo> status -sb`, `git log --oneline -5`, unpushed commits, uncommitted files;
   - anything still running: background jobs, servers, containers, other agents' runs, with the command that checks each one;
   - decisions made and why; what was ruled out;
   - the next steps, in order, specific enough to start without asking.

4. **Write `HANDOFF.md`** by filling the template sections. Rules:
   - Self-contained: absolute paths, commit SHAs, exact commands. No "as discussed above".
   - Lead with goal and status. Put next steps where a returning reader will find them.
   - Separate facts you verified from things you assume, and mark assumptions.
   - Name what is **in flight** and how to check it. Name anything only the user can do (logins, approvals, credentials) as a blocker.
   - Record the session transcript path from `meta` (`transcript:`) as a pointer. Do not copy the transcript.

5. **Save artifacts into `artifacts/`:** only things that would otherwise be lost or hard to find. That means files in temp or scratch directories, generated reports, key logs, uncommitted plans, screenshots, research notes. For files already in git, reference the path and commit instead of copying them. **Never copy secrets** (`.env`, tokens, `auth.json`, keys, cookies) or big binaries; for logs, prefer an excerpt. List every artifact under "Artifacts in this folder" with one line on why it matters.

6. **Set the status and refresh the index:** `ongoing-work.sh status <dir> active|paused|blocked|done` (`init` already refreshes it). Run `ongoing-work.sh reindex` after any manual edit to `meta`.

7. **Report back** with the folder path, a one-line summary, and the resume command, e.g. `~/AI/ongoing-work/2026-12-02-kernel-agent/resume.sh`.

## Resume commands, for reference

| CLI | Exact session | Most recent in this directory |
|---|---|---|
| Claude Code | `claude --resume <session-id>` | `claude --continue` |
| Codex | `codex resume <session-id>` | `codex resume --last` |
| Antigravity | `agy --conversation <id>` | `agy --continue` |

The folder root can be overridden with `ONGOING_WORK_DIR`.
