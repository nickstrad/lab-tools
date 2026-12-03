#!/usr/bin/env bash
# Install lab-tools agent skills globally for Claude Code, Codex and Antigravity
# by symlinking each skill directory from this checkout into each CLI's skill
# folder. Symlinks mean a `git pull` updates every CLI at once.
#
# Usage: agent-skills/install.sh [skill-name ...]   (default: every skill here)
#        agent-skills/install.sh --uninstall [skill-name ...]
#
# Targets (created if missing; a non-symlink already in place is left alone):
#   Claude Code   ~/.claude/skills/<name>
#   Codex         ~/.codex/skills/<name>
#   Antigravity   ~/.gemini/config/skills/<name>   (~/.gemini/antigravity/skills links there)
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd -P)"
uninstall=0
[ "${1:-}" = "--uninstall" ] && { uninstall=1; shift; }

targets=("$HOME/.claude/skills" "$HOME/.codex/skills" "$HOME/.gemini/config/skills")

skills=("$@")
if [ ${#skills[@]} -eq 0 ]; then
  for d in "$here"/*/; do [ -f "$d/SKILL.md" ] && skills+=("$(basename "$d")"); done
fi

for s in "${skills[@]}"; do
  src="$here/$s"
  [ -f "$src/SKILL.md" ] || { echo "skip   $s (no SKILL.md in $src)" >&2; continue; }
  for t in "${targets[@]}"; do
    dst="$t/$s"
    if [ "$uninstall" -eq 1 ]; then
      if [ -L "$dst" ]; then rm "$dst"; echo "remove $dst"; fi
      continue
    fi
    mkdir -p "$t"
    if [ -L "$dst" ]; then
      ln -sfn "$src" "$dst"; echo "update $dst -> $src"
    elif [ -e "$dst" ]; then
      echo "keep   $dst (exists and is not a symlink; remove it to install)" >&2
    else
      ln -s "$src" "$dst"; echo "link   $dst -> $src"
    fi
  done
done
