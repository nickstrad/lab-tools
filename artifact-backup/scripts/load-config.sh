#!/usr/bin/env bash
set +x
set -euo pipefail

if (( $# == 0 )); then
  printf 'Usage: %s COMMAND [ARG ...]\n' "$0" >&2
  exit 2
fi

config=${ARTIFACT_BACKUP_CONFIG:-${XDG_CONFIG_HOME:-$HOME/.config}/artifact-backup/backup.env}
private_file() {
  if [[ ! -f "$1" || ! -O "$1" || -L "$1" || $(stat -c '%a' -- "$1") != 600 ]]; then
    printf 'artifact-backup: expected a user-owned mode-600 file at %s\n' "$1" >&2
    exit 1
  fi
}

# This is a trusted, locally maintained Bash configuration file.
private_file "$config"
set -a
source "$config"
if [[ ${BACKUP_DESTINATION:-} == labbackup:* && ${RCLONE_CONFIG_LABBACKUP_PROVIDER:-} == Cloudflare ]]; then
  secret_source=${ARTIFACT_BACKUP_SECRET_SOURCE:-environment}
  if [[ $secret_source == file ]]; then
    credentials=${ARTIFACT_BACKUP_R2_SECRETS:-.secrets/cloudflare_r2.txt}
    private_file "$credentials"
    unset RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY
    assignment='^(RCLONE_CONFIG_LABBACKUP_(ACCESS_KEY_ID|SECRET_ACCESS_KEY))=(.*)$'
    line_number=0
    while IFS= read -r line || [[ -n "$line" ]]; do
      ((line_number+=1))
      if [[ $line =~ ^[[:space:]]*(#|$) ]]; then
        continue
      fi
      if [[ $line =~ $assignment ]]; then
        key=${BASH_REMATCH[1]}
        value=${BASH_REMATCH[3]}
        case $value in
          \'*\') value=${value:1:-1} ;;
          \"*\") value=${value:1:-1} ;;
        esac
        if [[ $value =~ ^[A-Za-z0-9/+=_.-]+$ ]]; then
          printf -v "$key" '%s' "$value"
          continue
        fi
      fi
      printf 'artifact-backup: invalid R2 credential assignment on line %d\n' "$line_number" >&2
      exit 1
    done < "$credentials"
  elif [[ $secret_source != environment ]]; then
    printf 'artifact-backup: ARTIFACT_BACKUP_SECRET_SOURCE must be environment or file\n' >&2
    exit 1
  fi
  : "${RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID:?Provide the R2 S3 Access Key ID through lab-secrets}"
  : "${RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY:?Provide the R2 S3 Secret Access Key through lab-secrets}"
fi
set +a
exec "$@"
