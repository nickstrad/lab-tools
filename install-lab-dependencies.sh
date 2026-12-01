#!/usr/bin/env bash
set -euo pipefail

case "${1:-}" in
    -h|--help)
        printf '%s\n' 'Usage: install-lab-dependencies.sh [--dry-run]'
        exit 0
        ;;
    ''|--dry-run) ;;
    *) printf 'Unknown argument: %s\n' "$1" >&2; exit 2 ;;
esac
if (( $# > 1 )); then
    printf 'Pass at most one argument.\n' >&2
    exit 2
fi

source /etc/os-release
if [[ ${ID:-} != ubuntu || ${VERSION_ID:-} != 26.04 || ! -d /run/systemd/system ]]; then
    printf 'This script requires Ubuntu 26.04 LTS with systemd.\n' >&2
    exit 1
fi

packages=(docker.io golang-go postgresql mosh)
if [[ ${1:-} == --dry-run ]]; then
    apt-get --simulate install "${packages[@]}"
    exit 0
fi
if (( EUID != 0 )); then
    printf 'Run this script with sudo to install packages.\n' >&2
    exit 1
fi

apt-get update
apt-get install "${packages[@]}"

systemctl disable --now docker.socket docker.service containerd.service postgresql.service

clusters=$(pg_lsclusters --no-header)
while read -r version name port status rest; do
    [[ -n $version ]] || continue
    unit="postgresql@$version-$name.service"
    if systemctl is-active --quiet "$unit"; then
        systemctl stop "$unit"
    elif [[ $status == online* ]] && pg_ctlcluster "$version" "$name" status >/dev/null; then
        pg_ctlcluster --skip-systemctl-redirect "$version" "$name" stop
    fi

    config="/etc/postgresql/$version/$name/start.conf"
    if test -f "$config"; then
        sed -i -E 's/^([[:space:]]*)auto([[:space:]]*(#.*)?)$/\1manual\2/' "$config"
    else
        printf 'manual\n' | tee "$config" >/dev/null
    fi
done <<< "$clusters"
systemctl daemon-reload

docker --version
go version
psql --version
mosh-server --version
pg_lsclusters
