#!/usr/bin/env bash
set -eu
if [[ $# != 1 || ! -d "$1" ]]; then
  printf '%s\n' 'Usage: bash run.sh PATH_TO_MINI_GATEWAY_CHECKOUT' >&2
  exit 2
fi
if ! command -v git >/dev/null; then
  printf '%s\n' 'Git unavailable; use the source links in lesson.md.' >&2
  exit 1
fi
export GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL=''
repo=$(git -C "$1" rev-parse --show-toplevel) || exit 1
revision=$(git -C "$repo" rev-parse --verify HEAD) || exit 1
printf 'Reading committed source at %s\n' "$revision"
show_boundary() {
  local label=$1 path=$2 pattern=$3
  printf '\n%s — %s\n' "$label" "$path"
  if ! git --no-pager -C "$repo" grep --no-color --no-textconv -n -m 3 -E -e "$pattern" "$revision" -- "$path"; then
    printf '%s\n' 'No readable matching source at this revision; see the pinned source link.'
  fi
}
show_boundary '1. Pool and queue' internal/proxy/lease.go '^func .* (enqueue|dispatch|lend)\('
show_boundary '2. Decision to send' internal/shell/engine.go 'case .*ActDBWrite'
show_boundary '3. Socket write' internal/shell/io.go '^func .*writeOut\(|\.Write\('
