#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
script=${BASH_SOURCE[0]}
case "$script" in */*) here=${script%/*};; *) here=.;; esac
source "$here/../../../shared/request-fixture.sh"
request_fixture_check
request_fixture_run lease-slow 0.6 0
request_fixture_run backend-slow 0 0.6
printf '\nFinished: two successful synthetic requests, 16 MiB hashed, no files or services created.\n'
