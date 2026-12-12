---
name: draw-visual
description: Draw and maintain technical diagrams for terminals, GitHub Markdown, SVG, PNG or zoomable HTML. Use for CSV, JSON or DuckDB charts, timing diagrams, queue behavior, flame graphs, C4 architecture, system context, containers, components, code, deployment, topology, flows, sequences and regenerable ASCII or Unicode diagrams.
argument-hint: "[subject, audience, destination and optional output format]"
context: fork
agent: visual-drawer
---

# Draw a visual

Request: $ARGUMENTS

Read the destination and relevant implementation first. Match its vocabulary and distinguish observed, illustrative and planned behavior. Keep sources beside the document under `diagrams/` and edit sources to regenerate outputs.

## Choose the view and medium

For measurements, profiles, queueing or timing, read [measurements and behavior](measurements.md) first. Use `scripts/chart.sh` for text or SVG from data. Skip the Mermaid steps for these charts. For measured charts in a DuckDB report, prefer a final SQL projection so readers can run the report with DuckDB alone.

For software architecture, read [C4 guidance](architecture.md) and use the [worked example](gallery.md) at the appropriate level. For an interaction, prefer a sequence diagram. For lifecycle, data relationships or schedules, use Mermaid state, ER or Gantt diagrams when supported. Use a table for precise measurements.

Honor explicit format requests and existing embeds. Otherwise choose by reader.

- Terminal, plain Markdown, bat or glow — follow the text steps below. Use ASCII for restricted character sets.
- GitHub README, issue or PR — use native Mermaid. For images or a zoomable page, choose SVG, PNG or HTML. Read [graphical outputs](graphics.md) and follow that workflow.
- Both audiences — use the dual workflow in [graphical outputs](graphics.md) and the text checks below.

Ask only when missing information materially changes the result.

Resolve helper and reference paths relative to this skill's directory: `${CLAUDE_SKILL_DIR}` in Claude Code, otherwise the folder holding this `SKILL.md`. Use its scripts for rendering and snapshots.

In Claude Code this skill runs in the `visual-drawer` subagent (`agents/visual-drawer.md`). In Codex, OpenCode and Antigravity, which do not fork it, read `agents/visual-drawer.md` first and follow it yourself. If the Request line above is empty or shows a placeholder, the request is the user's message.

## Text workflow

1. Read the target Markdown file and any document the request names, so labels match its actor names.
2. Make sure the renderer exists: `scripts/setup.sh` (idempotent; add `--with-plantuml` only when you need PlantUML).
3. Choose the diagram type using the table below, then read `reference.md` for syntax that renders cleanly and for known failures.
4. Write the source beside the document, in a `diagrams/` folder unless the request says otherwise. Name it `<document-stem>-<purpose>.mmd`, or use a shared prefix when several documents embed one source.
5. Render it: `scripts/render.py path/to/source.mmd`. Fit the reader's available content width, accounting for margins. If unknown, start with 70 columns and check 80 too. Set `DRAW_VISUAL_MAX_WIDTH` for `--check`; the historical 110-column default is a renderer ceiling, not evidence that the diagram fits the reader's terminal.
6. Iterate on the source until it is clean: shorten labels, change direction, tune padding options, or split one picture into two. A wrong-looking diagram is worse than none; if it cannot be made clean, say so and propose a table or list instead.
7. Embed it. Put this marker and an empty fenced block where the diagram belongs, then run `render.py --update FILE.md`:

   ````markdown
   <!-- draw-visual: diagrams/3-topology.mmd -->
   ```text
   ```
   ````

8. Run `DRAW_VISUAL_MAX_WIDTH=70 scripts/render.py --check FILE.md` (adjust to the actual target). Capture the final reader-facing plain output when available, then run `bash scripts/snapshot.sh --input OUTPUT.md --out SNAPSHOT_DIR --columns 70,80`. See [snapshot-review.md](snapshot-review.md) for prerequisites, raw-text input, manifests, and limitations.
9. Open and visually inspect every generated PNG at readable scale. Check complete labels, spacing, connected arrows, wrapping, clipping, and reading order. Fix sources and regenerate both embeds and snapshots after changes. Generation and width checks alone do not finish validation. If images cannot be opened, report inspection as pending. Report source/embed paths, widths, reviewed viewport sizes, and limitations; clean temporary images after review when requested.

## Choosing a text diagram type

| The visual shows | Use | Notes |
| --- | --- | --- |
| Actors exchanging messages over time | Mermaid `sequenceDiagram` | Best-looking output. Supports `autonumber`, notes, lost messages, `alt`, `loop`. |
| Components fanning out from a hub | Mermaid `graph LR` | At most about ten nodes. No subgraphs. Short edge labels or arrow numbers with a key below. |
| A chain or fan-out that exceeds the reader's width | Mermaid `graph TD` | Keeps labels intact in narrow terminals; inspect the longer vertical layout. |
| Anything containing a cycle or feedback loop | Mermaid `graph TD` | The back-edge returns up the side as a closed rectangle. `graph LR` cycles garble labels or crash the renderer. |
| Sequence needing PlantUML-only features | PlantUML sequence | Text mode supports sequences only, and crashes on `== divider ==`. |
| Tables of state, cut-point maps | Prefer a table for text | Hand-written text or a Markdown table communicates better. |

## Conventions

- Follow the target project's instructions and diagram conventions.
- Use the actor names the document already uses; introduce human actors only when they belong in the requested diagram.
- Preserve the document's distinction between planned and implemented behavior.
- Keep render options in the source's first line (`%% draw-visual: -x 4 -y 1 -p 0`) so re-renders match.
- Change prose outside the embed or commit only when the user requests it.

## Renderer installation

The scripts install tools beneath `${DRAW_VISUAL_HOME:-$HOME/.local/share/draw-visual}` and do not change system packages. Mermaid rendering needs Go for initial installation; optional PlantUML setup downloads a private Linux x64 JRE and jar (about 200 MB). Initial installation needs network access. Python 3 runs `render.py`. Every CLI uses the same renderer installation.

`scripts/snapshot.sh` builds its pinned Go helper in the same private bin directory. It uses an installed monospaced font and produces PNG inspection artifacts from delivered text; the document's diagram remains text. The first build may download Go modules. These previews are not screenshots of the user's actual app.
