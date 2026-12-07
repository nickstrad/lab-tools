#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
for tool in timeout bash sleep head sha256sum; do
  command -v "$tool" >/dev/null || { printf 'Missing %s; no experiment run.\n' "$tool" >&2; exit 2; }
done
if [[ ! -r /dev/zero ]]; then
  printf '%s\n' 'Standard input device unavailable; no experiment run.' >&2
  exit 2
fi
# Verify deadline support before the measured cases.
timeout -k 1s 8s bash -c ':'
TIMEFORMAT='request_elapsed_s=%3R'
run_case() {
  local name=$1 lease_delay=$2 backend_delay=$3
  printf '\nrequest=%s deadline_s=8\n' "$name"
  { time timeout -k 1s 8s bash -euo pipefail -c '
    started=0 success=0
    started=$((started + 1))
    printf "counter before: started=%s success=%s\n" "$started" "$success"
    TIMEFORMAT="span=lease_wait elapsed_s=%3R"
    time sleep "$1"
    TIMEFORMAT="span=backend_response elapsed_s=%3R"
    time { sleep "$2"; head -c 8388608 /dev/zero | sha256sum; }
    success=$((success + 1))
    printf "counter after: started=%s success=%s\n" "$started" "$success"
  ' _ "$lease_delay" "$backend_delay"; } 2>&1 || {
    printf 'Case %s failed; comparison invalid.\n' "$name" >&2
    return 3
  }
}
run_case lease-slow 0.6 0
run_case backend-slow 0 0.6
printf '\nFinished: two successful synthetic requests, 16 MiB hashed, no files or services created.\n'
