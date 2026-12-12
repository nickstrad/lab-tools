#!/usr/bin/env bash
# Answers: free shows swap in use while RAM is plentiful. Is memory short now,
#          or is that swap left over from earlier?
# Context: section 7 of learn/linux-perf-60s.sh showed 43 MiB swap used with
#          75% of RAM available.
# Reading: pswpout pages x 4 KiB matching swap Used, with pswpin near 0, means
#          cold pages were swapped out once and never needed again. si/so of 0
#          in the vmstat samples means there is no swap pressure now.
# Date: 2026-12-12. Author: Claude (Opus 5.5). Read-only.

set -euo pipefail

printf 'vm.swappiness: %s\n' "$(</proc/sys/vm/swappiness)"
printf 'uptime: %s\n' "$(uptime -p)"
grep -E '^pswp(in|out) ' /proc/vmstat
printf 'pages swapped out since boot, in MiB: %s\n' \
    "$(awk '$1 == "pswpout" { printf "%.1f", $2 * 4 / 1024 }' /proc/vmstat)"
printf 'swap in use now:\n'
free -m | awk 'NR == 1 || $1 == "Swap:"'
printf 'vmstat, 3 samples (si/so are the swap columns; the first line averages since boot):\n'
vmstat 1 3
