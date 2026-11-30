#!/usr/bin/env bash

set -euo pipefail

usage() {
    printf '%s\n' \
        'Usage: disk-usage.sh [--docker] [--] [DIRECTORY ...]' \
        'Show filesystem usage and the 20 largest entries in each directory.' \
        'With no directories, scan the current directory.' \
        'Use --docker to also report storage from /var/run/docker.sock.'
}

show_docker=false
while (( $# )); do
    case "$1" in
        --docker) show_docker=true ;;
        -h|--help) usage; exit 0 ;;
        --) shift; break ;;
        -*) printf 'Unknown option: %s\n' "$1" >&2; usage >&2; exit 2 ;;
        *) break ;;
    esac
    shift
done

if (( $# == 0 )); then
    set -- .
fi

for directory in "$@"; do
    if [[ ! -d "$directory" ]]; then
        printf 'Not a directory: %s\n' "$directory" >&2
        exit 2
    fi
done

status=0
printf 'Filesystem usage\n'
df -h -- "$@" || status=1

for directory in "$@"; do
    printf '\nLargest entries under %s (up to 20, including the total)\n' "$directory"
    # A trailing slash follows a symlink passed as the starting directory.
    if ! du -axh --max-depth=1 -- "${directory%/}/" | sort -hr | sed -n '1,20p'; then
        printf 'Could not fully measure: %s\n' "$directory" >&2
        status=1
    fi
done

if "$show_docker"; then
    printf '\nLocal Docker storage\n'
    if ! command -v docker >/dev/null || [[ ! -S /var/run/docker.sock ]]; then
        printf 'Docker CLI or local Docker system socket unavailable.\n' >&2
        status=1
    elif ! env -u DOCKER_CONTEXT docker --host unix:///var/run/docker.sock system df; then
        status=1
    fi
fi

exit "$status"
