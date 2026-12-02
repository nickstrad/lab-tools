#!/usr/bin/env bash
set -euo pipefail
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=platform/prometheus/versions.env
source "$base/../platform/prometheus/versions.env"
target="$HOME/.local/lib/lab-platform/$HELM_VERSION/helm"
[[ $# -le 1 ]] || { echo 'usage: install-helm.sh [--dry-run]' >&2; exit 2; }
case "${1:-}" in
  --dry-run) printf 'Download/check Helm %s for Linux amd64 -> %s (no sudo)\n' "$HELM_VERSION" "$target"; exit 0 ;;
  '') [[ $# == 0 ]] || exit 2 ;;
  *) echo 'usage: install-helm.sh [--dry-run]' >&2; exit 2 ;;
esac
[[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || { echo 'Linux amd64 required' >&2; exit 1; }
if [[ -x $target ]] && [[ $("$target" version --template '{{.Version}}') == "$HELM_VERSION" ]]; then printf '%s\n' "$target"; exit 0; fi
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl --fail --location --retry 3 --connect-timeout 15 --max-time 180 \
  "https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz" -o "$tmp/helm.tar.gz"
printf '%s  %s\n' "$HELM_SHA256" "$tmp/helm.tar.gz" | sha256sum -c -
tar -xzf "$tmp/helm.tar.gz" -C "$tmp" linux-amd64/helm
install -d -m 0755 "$(dirname "$target")"
install -m 0755 "$tmp/linux-amd64/helm" "$target"
"$target" version --short
