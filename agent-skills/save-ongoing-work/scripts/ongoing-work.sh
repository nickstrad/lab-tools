#!/usr/bin/env bash
# ongoing-work.sh: the mechanical half of the save-ongoing-work skill.
# The agent writes the summary and the handoff; this script creates the folder,
# records how to resume the exact CLI session, and keeps the index current.
#
# Usage:
#   ongoing-work.sh init --cli claude|codex|agy --title "Title" [--slug s] [--cwd DIR] [--session ID]
#       Create (or, for the same session, reuse) <root>/<YYYY-MM-DD>-<slug>/ and print its path.
#       Session ids default to $CLAUDE_CODE_SESSION_ID (claude) or $CODEX_THREAD_ID (codex).
#       Antigravity has no env var: pass --session from `agy conversations list`.
#   ongoing-work.sh status <dir> active|paused|blocked|done
#   ongoing-work.sh reindex          rebuild <root>/INDEX.md from every folder's meta
#   ongoing-work.sh list             print the index
#
# Root: $ONGOING_WORK_DIR or ~/AI/ongoing-work. Works with macOS bash 3.2.
set -euo pipefail

root="${ONGOING_WORK_DIR:-$HOME/AI/ongoing-work}"
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
die() { echo "ongoing-work: $*" >&2; exit 2; }
meta_get() { sed -n "s/^$2: //p" "$1/meta" | head -1; }
meta_set() { # dir key value
  local f="$1/meta" tmp; tmp="$(mktemp)"
  if grep -q "^$2: " "$f" 2>/dev/null; then
    awk -v k="$2" -v v="$3" 'index($0, k": ")==1 {print k": "v; next} {print}' "$f" > "$tmp"
  else
    { [ -f "$f" ] && cat "$f"; echo "$2: $3"; } > "$tmp"
  fi
  mv "$tmp" "$f"
}
slugify() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9]+/-/g; s/^-+|-+$//g' | cut -c1-48; }
q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }

resume_cmd() { # cli cwd session
  local cli="$1" cwd; cwd="$(q "$2")"
  case "$cli" in
    claude) [ -n "$3" ] && echo "cd $cwd && claude --resume $3" || echo "cd $cwd && claude --continue" ;;
    codex)  [ -n "$3" ] && echo "cd $cwd && codex resume $3"    || echo "cd $cwd && codex resume --last" ;;
    agy)    [ -n "$3" ] && echo "cd $cwd && agy --conversation $3" || echo "cd $cwd && agy --continue" ;;
  esac
}

transcript_hint() { # cli session
  case "$1" in
    claude) [ -n "$2" ] && find "$HOME/.claude/projects" -name "$2.jsonl" 2>/dev/null | head -1 ;;
    codex)  [ -n "$2" ] && find "$HOME/.codex/sessions" -name "*$2*.jsonl" 2>/dev/null | head -1 ;;
    agy)    echo "agy conversations list   (Antigravity keeps conversations itself)" ;;
  esac
}

cmd_init() {
  local cli="" title="" slug="" cwd="$PWD" session=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --cli) cli="$2"; shift 2 ;;
      --title) title="$2"; shift 2 ;;
      --slug) slug="$2"; shift 2 ;;
      --cwd) cwd="$2"; shift 2 ;;
      --session) session="$2"; shift 2 ;;
      *) die "init: unknown argument $1" ;;
    esac
  done
  case "$cli" in claude|codex|agy) ;; *) die "init: --cli must be claude, codex or agy" ;; esac
  [ -n "$title" ] || die "init: --title is required"
  if [ -z "$session" ]; then
    case "$cli" in
      claude) session="${CLAUDE_CODE_SESSION_ID:-}" ;;
      codex)  session="${CODEX_THREAD_ID:-${CODEX_SESSION_ID:-}}" ;;
    esac
  fi
  slug="$(slugify "${slug:-$title}")"; [ -n "$slug" ] || die "init: empty slug"
  mkdir -p "$root"

  # Re-saving the same session updates its folder instead of making a new one.
  local dir="" d
  if [ -n "$session" ]; then
    for d in "$root"/*/; do
      [ -f "$d/meta" ] && [ "$(meta_get "$d" session)" = "$session" ] && { dir="${d%/}"; break; }
    done
  fi
  if [ -z "$dir" ]; then
    dir="$root/$(date +%Y-%m-%d)-$slug"
    [ -e "$dir" ] && dir="$dir-$(date +%H%M%S)"
    mkdir -p "$dir/artifacts"
    meta_set "$dir" created "$(now)"
    meta_set "$dir" status active
  fi
  meta_set "$dir" title "$title"
  meta_set "$dir" cli "$cli"
  meta_set "$dir" cwd "$cwd"
  meta_set "$dir" session "${session:-unknown}"
  meta_set "$dir" updated "$(now)"

  local rc; rc="$(resume_cmd "$cli" "$cwd" "$session")"
  meta_set "$dir" resume "$rc"
  {
    echo "#!/usr/bin/env bash"
    echo "# Resume the $cli session this work was saved from."
    [ -z "$session" ] && echo "# No session id was recorded: this resumes the most recent $cli session in that directory."
    echo "set -e"
    echo "exec bash -c $(q "$rc")"
  } > "$dir/resume.sh"
  chmod +x "$dir/resume.sh"
  local th; th="$(transcript_hint "$cli" "$session")"
  [ -n "$th" ] && meta_set "$dir" transcript "$th"

  if [ ! -f "$dir/HANDOFF.md" ]; then
    cat > "$dir/HANDOFF.md" <<HANDOFF
# $title

- **Status:** active
- **Saved:** $(now) from \`$cli\` in \`$cwd\`
- **Resume:** \`$rc\` (or \`./resume.sh\`)

## Goal
<!-- What this work is for, in two or three sentences. -->

## Where things stand
<!-- One paragraph: done, in progress, not started. -->

## Decisions made (and why)

## What exists now
<!-- Repos, branches, commits, files, services, artifacts. Paths and SHAs. -->

## In flight
<!-- Background jobs, running servers, other agents' runs: how to check each one. -->

## Next steps
1.

## Open questions

## Gotchas

## Artifacts in this folder
HANDOFF
  fi
  cmd_reindex >/dev/null
  echo "$dir"
}

cmd_status() {
  local dir="${1:?status <dir> <state>}" st="${2:?status <dir> <state>}"
  case "$st" in active|paused|blocked|done) ;; *) die "status must be active|paused|blocked|done" ;; esac
  [ -f "$dir/meta" ] || die "not an ongoing-work folder: $dir"
  meta_set "$dir" status "$st"; meta_set "$dir" updated "$(now)"
  cmd_reindex >/dev/null
}

cmd_reindex() {
  mkdir -p "$root"
  local tmp; tmp="$(mktemp)"
  {
    echo "# Ongoing work"
    echo
    echo "One folder per piece of work: \`HANDOFF.md\` (start here), \`artifacts/\`, and \`resume.sh\`, which reopens the exact CLI session."
    echo "Maintained by the \`save-ongoing-work\` skill; regenerate with \`ongoing-work.sh reindex\`."
    echo
    echo "| Updated (UTC) | Work | Status | CLI | Directory | Resume |"
    echo "|---|---|---|---|---|---|"
    local d
    for d in "$root"/*/; do
      [ -f "$d/meta" ] || continue
      d="${d%/}"
      printf '%s\t| %s | [%s](%s/HANDOFF.md) | %s | %s | `%s` | `%s` |\n' \
        "$(meta_get "$d" updated)" "$(meta_get "$d" updated)" "$(meta_get "$d" title)" "$(basename "$d")" \
        "$(meta_get "$d" status)" "$(meta_get "$d" cli)" "$(meta_get "$d" cwd)" "$(meta_get "$d" resume)"
    done | sort -r | cut -f2-
  } > "$tmp"
  mv "$tmp" "$root/INDEX.md"
  echo "$root/INDEX.md"
}

case "${1:-}" in
  init) shift; cmd_init "$@" ;;
  status) shift; cmd_status "$@" ;;
  reindex) cmd_reindex ;;
  list) cmd_reindex >/dev/null; cat "$root/INDEX.md" ;;
  *) sed -n '2,16p' "$0"; exit 2 ;;
esac
