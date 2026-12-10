#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
for tool in go timeout; do
  command -v "$tool" >/dev/null || { printf 'Missing %s; no experiment run. See lesson.md prerequisites.\n' "$tool" >&2; exit 2; }
done
script=${BASH_SOURCE[0]}
case "$script" in */*) here=${script%/*};; *) here=.;; esac
export GOTOOLCHAIN=local GO111MODULE=off GOPROXY=off GOSUMDB=off GOWORK=off GOFLAGS='' GOMAXPROCS=2
# A cold Go build can take longer than the three-second experiment.
timeout -k 2s 90s go run -p=2 "$here/main.go"
