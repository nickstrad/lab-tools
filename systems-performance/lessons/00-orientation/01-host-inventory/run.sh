#!/usr/bin/env bash
set -eu
if [[ ! -r /proc/meminfo || ! -r /proc/self/status ]]; then
  printf '%s\n' 'Run this helper on Linux with procfs available.' >&2
  exit 1
fi
printf 'Running kernel: '
uname -sr
printf 'Online logical CPUs: '
getconf _NPROCESSORS_ONLN
awk '/^Cpus_allowed_list:/ {print "CPUs allowed to this process: " $2}' /proc/self/status
awk '/^(MemTotal|MemAvailable):/ {printf "%s %.0f MiB\n", $1, $2 / 1024}' /proc/meminfo
