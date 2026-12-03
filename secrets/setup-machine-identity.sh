#!/usr/bin/env bash
set +x
set -euo pipefail
umask 077

if [[ ${1:-} == --help ]]; then
    printf 'Usage: %s [credential-directory]\n' "${0##*/}"
    exit 0
fi
if (( $# > 1 )) || [[ $# == 1 && -z $1 ]]; then
    printf 'Usage: %s [credential-directory]\n' "${0##*/}" >&2
    exit 2
fi
config_dir=${1:-${LAB_SECRETS_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/lab-secrets}}
if [[ -e "$config_dir/client-id" || -L "$config_dir/client-id" ||
      -e "$config_dir/client-secret" || -L "$config_dir/client-secret" ]]; then
    printf 'Credential files already exist in %s. Existing files were kept.\n' "$config_dir" >&2
    exit 1
fi

if ! exec 3<>/dev/tty; then
    printf 'Run this script from an interactive terminal.\n' >&2
    exit 1
fi
prompt() {
    printf '%s' "$1" >&3
    local status=0
    IFS= read -r -s "$2" <&3 || status=$?
    printf '\n' >&3
    return "$status"
}
if ! prompt 'Infisical Client ID: ' client_id ||
   ! prompt 'Infisical Client Secret: ' client_secret ||
   [[ -z "$client_id" || -z "$client_secret" ]]; then
    printf 'Both values are required. No files were written.\n' >&2
    exit 1
fi
exec 3>&-

mkdir -p -- "$config_dir"
staging=$(mktemp -d "$config_dir/.setup.XXXXXXXX")
trap 'rm -f -- "$staging/client-id" "$staging/client-secret"; rmdir -- "$staging"' EXIT
printf '%s\n' "$client_id" > "$staging/client-id"
printf '%s\n' "$client_secret" > "$staging/client-secret"
ln -- "$staging/client-secret" "$config_dir/"
if ! ln -- "$staging/client-id" "$config_dir/"; then
    rm -f -- "$config_dir/client-secret"
    exit 1
fi
printf 'Saved the machine credentials in %s. Run lab-secrets paths to verify login.\n' "$config_dir"
