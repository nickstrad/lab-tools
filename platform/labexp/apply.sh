#!/usr/bin/env bash
# Idempotently apply the labexp Kubernetes namespace, ResourceQuota, LimitRange,
# retained evidence PVC, and default NetworkPolicy to nickstradlab's k3s cluster.
#
# Usage:
#   KUBECONFIG="$HOME/.kube/lab-platform.yaml" platform/labexp/apply.sh [--dry-run]
set -euo pipefail

dry_run=false
case "${1:-}" in
  --dry-run) dry_run=true ;;
  '') [[ $# -eq 0 ]] || { printf 'Usage: %s [--dry-run]\n' "$0" >&2; exit 2; } ;;
  *) printf 'Usage: %s [--dry-run]\n' "$0" >&2; exit 2 ;;
esac

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"

base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
kubectl=(k3s kubectl)
manifests=(
  "$base/namespace.yaml"
  "$base/quota.yaml"
  "$base/pvc.yaml"
  "$base/networkpolicy.yaml"
)

if $dry_run; then
  for f in "${manifests[@]}"; do
    "${kubectl[@]}" apply --dry-run=client -f "$f"
  done
  exit 0
fi

if ! "${kubectl[@]}" get storageclass lab-local-retain >/dev/null 2>&1; then
  printf 'labexp: StorageClass "lab-local-retain" not found; apply platform/prometheus/prerequisites.yaml first\n' >&2
  exit 1
fi

for f in "${manifests[@]}"; do
  "${kubectl[@]}" apply -f "$f"
done

"${kubectl[@]}" -n lab-experiments get resourcequota,limitrange,pvc,networkpolicy
