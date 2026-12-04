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

install_home=$HOME
if [[ -n ${SUDO_USER:-} && ${SUDO_USER} != root ]]; then
    install_home=$(getent passwd "$SUDO_USER" | cut -d: -f6)
fi

find_command() {
    local executable=$1
    if command -v "$executable"; then
        return
    fi
    if [[ -x $install_home/.local/bin/$executable ]]; then
        printf '%s\n' "$install_home/.local/bin/$executable"
    fi
}

show_version() {
    local executable=$1
    shift
    if [[ -n ${SUDO_USER:-} && ${SUDO_USER} != root && $executable == "$install_home"/* ]]; then
        sudo -u "$SUDO_USER" "$executable" "$@"
    else
        "$executable" "$@"
    fi
}

go_path=$(PATH=$PATH:/usr/local/go/bin find_command go || true)
mosh_path=$(find_command mosh || true)
mosh_server_path=$(find_command mosh-server || true)
duckdb_path=$(find_command duckdb || true)

packages=()
for package in docker.io golang-go postgresql mosh; do
    status=$(dpkg-query -W -f='${Status}' "$package" 2>/dev/null || true)
    [[ $status == *' ok installed' ]] && continue

    case "$package" in
        docker.io)
            if command -v docker >/dev/null &&
                systemctl cat docker.socket docker.service containerd.service >/dev/null 2>&1; then
                continue
            fi
            ;;
        golang-go) [[ -z $go_path ]] || continue ;;
        postgresql)
            if command -v psql >/dev/null && command -v pg_lsclusters >/dev/null &&
                compgen -G '/usr/lib/postgresql/*/bin/postgres' >/dev/null &&
                systemctl cat postgresql.service >/dev/null 2>&1; then
                continue
            fi
            ;;
        mosh) [[ -z $mosh_path || -z $mosh_server_path ]] || continue ;;
    esac
    packages+=("$package")
done
if [[ -z $duckdb_path ]] && ! command -v curl >/dev/null; then
    packages+=(curl)
fi

if [[ ${1:-} == --dry-run ]]; then
    if (( ${#packages[@]} )); then
        apt-get --simulate install "${packages[@]}"
    else
        printf 'No APT packages to install.\n'
    fi
    if [[ -n $duckdb_path ]]; then
        printf 'DuckDB already installed: %s\n' "$duckdb_path"
    else
        printf 'Would install DuckDB to %s/.local/bin/duckdb\n' "$install_home"
    fi
    exit 0
fi
if (( EUID != 0 )); then
    printf 'Run this script with sudo to install packages.\n' >&2
    exit 1
fi

if (( ${#packages[@]} )); then
    apt-get update
    apt-get install "${packages[@]}"
fi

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
show_version "${go_path:-go}" version
psql --version
show_version "${mosh_server_path:-mosh-server}" --version
pg_lsclusters

# Install the DuckDB CLI for the invoking user if it is not already available.
if [[ -n $duckdb_path ]]; then
    printf 'DuckDB already installed: %s\n' "$duckdb_path"
else
    case "$(uname -s):$(uname -m)" in
        Linux:x86_64) duckdb_arch=amd64 ;;
        Linux:aarch64) duckdb_arch=arm64 ;;
        *) printf 'Unsupported DuckDB platform: %s %s\n' "$(uname -s)" "$(uname -m)" >&2; exit 1 ;;
    esac
    duckdb_tmp=$(mktemp -d)
    trap 'rm -rf "$duckdb_tmp"' EXIT
    curl -fsSL "https://github.com/duckdb/duckdb/releases/download/v2.0.1/duckdb-cli-linux-${duckdb_arch}.tar.gz" -o "$duckdb_tmp/duckdb.tar.gz"
    tar -xzf "$duckdb_tmp/duckdb.tar.gz" -C "$duckdb_tmp" duckdb
    "$duckdb_tmp/duckdb" --version
    if [[ -n ${SUDO_USER:-} && ${SUDO_USER} != root ]]; then
        sudo -u "$SUDO_USER" mkdir -p "$install_home/.local/bin"
        install -o "$SUDO_USER" -m 0755 "$duckdb_tmp/duckdb" "$install_home/.local/bin/duckdb"
    else
        mkdir -p "$install_home/.local/bin"
        install -m 0755 "$duckdb_tmp/duckdb" "$install_home/.local/bin/duckdb"
    fi
    printf 'Installed DuckDB to %s/.local/bin/duckdb\n' "$install_home"
fi
