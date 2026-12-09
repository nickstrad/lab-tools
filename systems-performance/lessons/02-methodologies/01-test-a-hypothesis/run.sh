#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
script=${BASH_SOURCE[0]}
case "$script" in */*) here=${script%/*};; *) here=.;; esac
source "$here/../../../shared/request-fixture.sh"
request_fixture_check
request_fixture_run A-baseline 0.6 0.2
request_fixture_run B-shorter-lease 0.1 0.2
request_fixture_run A-repeat 0.6 0.2
printf '\nFinished: three successful synthetic requests, 24 MiB hashed. Compare all digests and stage times.\n'
