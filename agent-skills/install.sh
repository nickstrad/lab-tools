#!/usr/bin/env bash
# Install lab-tools agent skills globally for Claude Code, Codex, OpenCode and
# Antigravity by symlinking each skill directory from this checkout into each
# CLI's skill folder. Symlinks mean a `git pull` updates every CLI at once.
#
# Usage: agent-skills/install.sh [skill-name ...]   (default: every skill here)
#        agent-skills/install.sh --uninstall [skill-name ...]
#
# Skill targets (created if missing; a non-symlink already in place is left alone):
#   Claude Code   ~/.claude/skills/<name>
#   Codex         ~/.codex/skills/<name>
#   OpenCode      ~/.config/opencode/skills/<name>
#   Antigravity   ~/.gemini/config/skills/<name>
#
# A skill may ship Claude Code subagents in <name>/agents/*.md. Each is linked
# to ~/.claude/agents/<file>. The other CLIs read the same file from the skill
# folder, as the skill's SKILL.md tells them to.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd -P)"
uninstall=0
[ "${1:-}" = "--uninstall" ] && { uninstall=1; shift; }

targets=(
  "$HOME/.claude/skills"
  "$HOME/.codex/skills"
  "$HOME/.config/opencode/skills"
  "$HOME/.gemini/config/skills"
)
agent_target="$HOME/.claude/agents"

# Link src to dst, or remove dst when uninstalling. Never replace a real file.
place() {
  local src=$1 dst=$2
  if [ "$uninstall" -eq 1 ]; then
    if [ -L "$dst" ]; then rm "$dst"; echo "remove $dst"; fi
    return
  fi
  mkdir -p "$(dirname "$dst")"
  if [ -L "$dst" ]; then
    ln -sfn "$src" "$dst"; echo "update $dst -> $src"
  elif [ -e "$dst" ]; then
    echo "keep   $dst (exists and is not a symlink; remove it to install)" >&2
  else
    ln -s "$src" "$dst"; echo "link   $dst -> $src"
  fi
}

skills=("$@")
if [ ${#skills[@]} -eq 0 ]; then
  for d in "$here"/*/; do [ -f "$d/SKILL.md" ] && skills+=("$(basename "$d")"); done
fi

for s in "${skills[@]}"; do
  src="$here/$s"
  [ -f "$src/SKILL.md" ] || { echo "skip   $s (no SKILL.md in $src)" >&2; continue; }
  for t in "${targets[@]}"; do
    place "$src" "$t/$s"
  done
  for a in "$src"/agents/*.md; do
    [ -f "$a" ] || continue
    place "$a" "$agent_target/$(basename "$a")"
  done
done
