# agent-skills: global skills for Claude Code, Codex, OpenCode and Antigravity

Skills that should be available in every session of every agent CLI, kept in one place. All four CLIs read the same `SKILL.md` format: YAML front matter with `name` and `description`, then Markdown instructions, plus optional `scripts/`.

| Skill | What it does |
|---|---|
| [draw-visual](draw-visual/SKILL.md) | Charts CSV, JSON and DuckDB measurements. Draws C4 architecture and other technical diagrams as terminal text, native Mermaid, SVG, PNG or zoomable HTML. Ships the `visual-drawer` Claude Code subagent in `agents/`. Renderers install under `~/.local/share/draw-visual` (first run needs Go and network). Imported from `nickstrad/personal-config`. |
| [save-ongoing-work](save-ongoing-work/SKILL.md) | Saves the current thread to `~/AI/ongoing-work/<date>-<slug>/`: a self-contained `HANDOFF.md`, copies of artifacts that would otherwise be lost, and `resume.sh`, which reopens the exact CLI session. Keeps `~/AI/ongoing-work/INDEX.md` current. |

## How they are configured

`install.sh` symlinks each skill directory from this checkout into each CLI's global skill folder:

| CLI | Global skill folder | Session id the skill reads | Resume |
|---|---|---|---|
| Claude Code | `~/.claude/skills/<name>` | `$CLAUDE_CODE_SESSION_ID` | `claude --resume <id>` |
| Codex | `~/.codex/skills/<name>` | `$CODEX_THREAD_ID` | `codex resume <id>` |
| OpenCode | `~/.config/opencode/skills/<name>` | not supported by save-ongoing-work yet | |
| Antigravity (`agy`) | `~/.gemini/config/skills/<name>` | none: the agent passes the id from `agy conversations list` | `agy --conversation <id>` |

Because they are symlinks, `git pull` in this repo updates every CLI. Nothing is copied, so there is no drift.

```sh
~/Software/lab-tools/agent-skills/install.sh                       # install or refresh all skills
~/Software/lab-tools/agent-skills/install.sh save-ongoing-work      # just one
~/Software/lab-tools/agent-skills/install.sh --uninstall save-ongoing-work
```

A real (non-symlink) directory already at a target is left alone and reported, so hand-made skills are never overwritten.

A skill can ship Claude Code subagents as `<name>/agents/*.md`; `install.sh` links each into `~/.claude/agents/`. The other CLIs have no compatible subagent format, so the skill's `SKILL.md` tells them to read that file and follow it themselves.

## Adding a skill

1. Create `agent-skills/<name>/SKILL.md` with front matter `name: <name>` and a `description` that says **when** to use it (the CLIs match on it).
2. Put helpers in `<name>/scripts/`, written for macOS bash 3.2 as well as Linux.
3. Run `install.sh <name>`, then check that each CLI sees it (for example, ask it to list its skills).

Use the same `SKILL.md` for every CLI. Where behaviour differs (for example, how to find the session id), say so in the instructions rather than forking the file.
