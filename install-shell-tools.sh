#!/usr/bin/env bash

set -euo pipefail

usage() {
    printf '%s\n' \
        'Usage: install-shell-tools.sh [--dry-run]' \
        'Install common terminal tools from the configured Ubuntu APT repositories.' \
        'Use --dry-run to preview packages using the current APT indexes.'
}

dry_run=false
for arg in "$@"; do
    case "$arg" in
        --dry-run) dry_run=true ;;
        -h|--help) usage; exit 0 ;;
        *) printf 'Unknown argument: %s\n' "$arg" >&2; usage >&2; exit 2 ;;
    esac
done

# shellcheck source=/dev/null
if [[ ! -r /etc/os-release ]] || ! ( . /etc/os-release; [[ "${ID:-}" == ubuntu ]] ); then
    printf 'This installer requires Ubuntu.\n' >&2
    exit 1
fi

# Each entry pairs an APT package with the command it provides.
tools=(
    fzf:fzf ripgrep:rg fd-find:fdfind zoxide:zoxide git-delta:delta gh:gh
    bat:batcat eza:eza btop:btop tmux:tmux direnv:direnv hyperfine:hyperfine
    jq:jq unzip:unzip starship:starship lazygit:lazygit glow:glow
    sysstat:iostat
)

missing=()
for entry in "${tools[@]}"; do
    if ! command -v "${entry#*:}" >/dev/null 2>&1; then
        missing+=("${entry%%:*}")
    fi
done

if (( ${#missing[@]} == 0 )); then
    printf 'All requested commands are already on PATH.\n'
    exit 0
fi

if ! "$dry_run"; then
    if (( EUID != 0 )); then
        printf 'Run this script with sudo to install packages.\n' >&2
        exit 1
    fi
    apt-get update
fi

available=()
unavailable=()
for package in "${missing[@]}"; do
    policy=$(LC_ALL=C apt-cache policy "$package")
    candidate=$(awk '$1 == "Candidate:" { print $2 }' <<< "$policy")
    if [[ -n "$candidate" && "$candidate" != '(none)' ]]; then
        available+=("$package")
    else
        unavailable+=("$package")
    fi
done

if (( ${#unavailable[@]} > 0 )); then
    printf 'Unavailable in the configured APT repositories: %s\n' "${unavailable[*]}"
fi

if (( ${#available[@]} == 0 )); then
    printf 'No available packages to install.\n'
elif "$dry_run"; then
    printf 'Would install: %s\n' "${available[*]}"
else
    apt-get install "${available[@]}"
fi
