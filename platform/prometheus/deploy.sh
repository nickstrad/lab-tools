#!/usr/bin/env bash
set -euo pipefail
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=platform/prometheus/versions.env
source "$base/versions.env"
dry_run=false
case "${1:-}" in
  --dry-run) dry_run=true ;;
  '') [[ $# == 0 ]] || exit 2 ;;
  *) echo 'usage: deploy.sh [--dry-run]' >&2; exit 2 ;;
esac
[[ $# -le 1 ]] || exit 2
: "${KUBECONFIG:?Set KUBECONFIG to the intended cluster kubeconfig}"
export KUBECONFIG
export K3S_CONFIG_FILE=${K3S_CONFIG_FILE:-/dev/null}
helm="$HOME/.local/lib/lab-platform/$HELM_VERSION/helm"
[[ -x $helm ]] || { echo "Run $base/../../infra/install-helm.sh first" >&2; exit 1; }
[[ $("$helm" version --template '{{.Version}}') == "$HELM_VERSION" ]] || { echo 'unexpected Helm version' >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl --fail --location --retry 3 --connect-timeout 15 --max-time 180 \
  "https://github.com/prometheus-community/helm-charts/releases/download/prometheus-$PROMETHEUS_CHART_VERSION/prometheus-$PROMETHEUS_CHART_VERSION.tgz" -o "$tmp/chart.tgz"
printf '%s  %s\n' "$PROMETHEUS_CHART_SHA256" "$tmp/chart.tgz" | sha256sum -c - >&2
if $dry_run; then
  cat "$base/prerequisites.yaml"
  printf '\n---\n'
  "$helm" template lab-prometheus "$tmp/chart.tgz" --namespace observability --values "$base/values.yaml"
  exit 0
fi
k3s kubectl get --raw=/readyz
k3s kubectl wait --for=condition=Ready node --all --timeout=90s
k3s kubectl apply -f "$base/prerequisites.yaml"
# Do not use --atomic: failed installations must not automatically remove PVCs.
"$helm" upgrade --install lab-prometheus "$tmp/chart.tgz" --namespace observability \
  --values "$base/values.yaml" --wait --timeout 10m --history-max 5
"$base/verify.sh"
