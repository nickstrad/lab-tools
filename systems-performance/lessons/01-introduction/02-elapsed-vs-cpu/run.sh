#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
for tool in timeout head sha256sum sleep bash; do
  command -v "$tool" >/dev/null || { printf 'Missing %s; no run\n' "$tool" >&2; exit 2; }
done
for delay in 0 2; do
  printf '\nCondition: delay=%s seconds; input=8388608 bytes\n' "$delay"
  if [[ -x /usr/bin/time ]]; then
    /usr/bin/time -f 'elapsed_s=%e user_s=%U system_s=%S exit=%x' timeout 8s bash -o pipefail -c 'sleep "$1" && head -c 8388608 /dev/zero | sha256sum' _ "$delay" || exit 3
  else
    TIMEFORMAT='elapsed_s=%3R user_s=%3U system_s=%3S'
    time timeout 8s bash -o pipefail -c 'sleep "$1" && head -c 8388608 /dev/zero | sha256sum' _ "$delay" || exit 3
  fi
done
