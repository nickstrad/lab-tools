#!/usr/bin/env bash
set -euo pipefail
script=${BASH_SOURCE[0]}
case "$script" in */*) here=${script%/*};; *) here=.;; esac
source "$here/../../../shared/run-go-fixture.sh"
run_go_fixture "$here/main.go"
