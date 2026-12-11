#!/usr/bin/env bash
# Run a trusted local standalone Go fixture. No work until called.
run_go_fixture() {
  local file=$1 tool
  for tool in go timeout; do
    command -v "$tool" >/dev/null || { printf 'Missing %s; no experiment run. See lesson.md prerequisites.\n' "$tool" >&2; return 2; }
  done
  LC_ALL=C GOTOOLCHAIN=local GO111MODULE=off GOPROXY=off GOSUMDB=off GOWORK=off GOFLAGS='' GOMAXPROCS=2 \
    timeout -k 2s 90s go run -p=2 "$file"
}
