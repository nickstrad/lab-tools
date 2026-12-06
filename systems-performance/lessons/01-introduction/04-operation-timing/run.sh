#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
for tool in timeout bash sleep head sha256sum; do
  command -v "$tool" >/dev/null || { printf 'Missing %s; no experiment run.\n' "$tool" >&2; exit 2; }
done
if [[ ! -r /dev/zero || ! -w /dev/null ]]; then
  printf '%s\n' 'Standard devices unavailable; no experiment run.' >&2
  exit 2
fi
# Check deadline support before the measured operations.
timeout -k 1s 2s bash -c ':' >/dev/null
TIMEFORMAT='elapsed_s=%3R user_s=%3U system_s=%3S'
started=0 success=0 failure=0 timed_out=0 unexpected=0
run_operation() {
  local name=$1 expected=$2 status=0 outcome
  shift 2
  started=$((started + 1))
  printf '\noperation=%s deadline_s=2\n' "$name"
  { time timeout -k 1s 2s "$@"; } 2>&1 || status=$?
  case "$status" in
    0) outcome=success; success=$((success + 1));;
    124) outcome=timeout; timed_out=$((timed_out + 1));;
    *) outcome=failure; failure=$((failure + 1));;
  esac
  printf 'outcome=%s exit=%s expected_exit=%s\n' "$outcome" "$status" "$expected"
  if [[ "$status" != "$expected" ]]; then
    unexpected=$((unexpected + 1))
  fi
}
run_operation fast 0 bash -o pipefail -c 'head -c 8388608 /dev/zero | sha256sum'
run_operation delayed 0 bash -o pipefail -c 'sleep 0.3 && head -c 8388608 /dev/zero | sha256sum'
run_operation rejected 7 bash -c 'exit 7'
run_operation deadline 124 sleep 4
printf '\nstarted=%s success=%s failure=%s timeout=%s unexpected=%s\n' \
  "$started" "$success" "$failure" "$timed_out" "$unexpected"
if (( started != success + failure + timed_out || unexpected != 0 )); then
  printf '%s\n' 'Unexpected outcome; comparison invalid. Do not increase load to fix it.' >&2
  exit 3
fi
