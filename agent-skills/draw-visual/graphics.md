# Graphical outputs

## Native GitHub Markdown

For a one-off reply, issue or PR, use a fenced mermaid block. For a maintained file, write a .mmd source beside the document in diagrams/ and insert this placeholder at column one.

````markdown
<!-- draw-mermaid: diagrams/context.mmd -->
```mermaid
```
````

Run these commands from the skill directory with the actual document paths. The helper builds with Go in the existing snapshot module. Marker paths are relative to the document and cannot contain whitespace.

```bash
scripts/embed.sh --update /path/to/README.md
scripts/embed.sh --check /path/to/README.md
```

Check mode detects stale source copies. It does not parse Mermaid. Render separately before delivery. Use [GitHub-supported syntax](https://docs.github.com/en/get-started/writing-on-github/working-with-advanced-formatting/creating-diagrams) and inspect the target preview when available.

## Graphical files and review

Use a local [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) with a working browser and fonts. For example, with npm available install under a private prefix and add its bin directory to PATH.

```bash
prefix="${DRAW_VISUAL_HOME:-$HOME/.local/share/draw-visual}/graphics"
npm install --prefix "$prefix" @mermaid-js/mermaid-cli@11.12.0
export PATH="$prefix/node_modules/.bin:$PATH"
scripts/export.sh examples/context.mmd /tmp/context.png
```

Choose .svg for scalable documentation, .png for image-only destinations, or .html for a standalone zoom control with an embedded SVG. Supply a local Puppeteer JSON file via DRAW_VISUAL_PUPPETEER_CONFIG when needed. Use trusted sources and local rendering. Keep private diagrams off public render services.

Open the rendered image at reading size. Inspect label visibility, edges, group boundaries, contrast and clipping. For HTML test both zoom settings. Regenerate after fixes. State which renderer you tested and disclose any unavailable target preview. A successful export alone cannot establish legibility.

## Dual delivery

Keep a narrow text embed in the primary document. Link to a sibling Markdown page with the native Mermaid embed so terminal readers avoid raw Mermaid syntax. Use one .mmd source for both when possible. Simple graph TD and sequenceDiagram sources work best. For richer graphics, use a separately named simplified text source and compare actors, order and direction. Run both checkers on their respective documents and review both outputs. Never use a draw-visual marker for a native fence.

For example, both renderers can read this compact request path.

```mermaid
%% draw-visual: -x 4 -y 1 -p 0
graph LR
    Client --> Gateway --> Database
```
