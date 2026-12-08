#!/usr/bin/env bash
set -euo pipefail
# Resolve the existing lesson relative to this script, not the caller's directory.
script=${BASH_SOURCE[0]}
case "$script" in */*) here=${script%/*};; *) here=.;; esac
baseline="$here/../02-elapsed-vs-cpu/run.sh"
if [[ ! -r "$baseline" ]]; then
  printf '%s\n' 'Lesson 2 script missing; pull the complete lab-tools checkout.' >&2
  exit 2
fi
for trial in 1 2 3; do
  printf '\n=== trial %s of 3 ===\n' "$trial"
  if ! bash "$baseline" 2>&1; then
    printf 'Trial %s failed; comparison incomplete.\n' "$trial" >&2
    exit 3
  fi
done
printf '\nFinished: 6 successful checksum commands (48 MiB of input). Compare all 6 digests and timing rows.\n'
