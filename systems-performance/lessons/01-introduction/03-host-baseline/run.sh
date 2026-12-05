#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
for tool in vmstat timeout bash sleep head sha256sum; do
  command -v "$tool" >/dev/null || { printf 'Missing %s; no experiment run.\n' "$tool" >&2; exit 2; }
done
if [[ ! -r /proc/stat || ! -r /dev/zero || ! -w /dev/null ]]; then
  printf '%s\n' 'Run on Linux with procfs and standard devices available.' >&2
  exit 2
fi
# Check the exact vmstat options before launching any workload.
vmstat -y -w 1 1 >/dev/null
TIMEFORMAT='workload_elapsed_s=%3R workload_user_s=%3U workload_system_s=%3S'
measure() {
  local phase=$1 monitor status=0
  shift
  printf '\n=== %s: 15 one-second host samples ===\n' "$phase"
  vmstat -y -w 1 15 &
  monitor=$!
  time "$@" || status=$?
  wait "$monitor" || { printf '%s\n' 'vmstat failed; comparison invalid.' >&2; return 3; }
  if (( status != 0 )); then
    printf 'Workload failed (status %s); comparison invalid.\n' "$status" >&2
    return 3
  fi
}
measure baseline sleep 15
measure checksum timeout -k 2s 20s bash -euo pipefail -c '
  for ((i=0; i<15; i++)); do
    head -c 8388608 /dev/zero | sha256sum >/dev/null
    sleep 1
  done
'
printf '\nFinished: 15 checksums of 8 MiB (120 MiB total), no files or services created.\n'
