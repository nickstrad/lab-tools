#!/usr/bin/env bash
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"
kubectl=(k3s kubectl -n grafana)

case "${1:-}" in
  health)
    url=$("${kubectl[@]}" get configmap grafana-url -o jsonpath='{.data.root-url}')
    printf 'Loopback health\n'
    curl -fsS --max-time 10 http://127.0.0.1:13000/api/health
    printf '\nHTTPS health at %s\n' "$url"
    curl -fsS --max-time 15 "${url%/}/api/health"
    printf '\n'
    ;;
  bootstrap-password)
    if [[ ! -t 1 ]]; then
      printf 'Display the bootstrap password in a trusted terminal.\n' >&2
      exit 1
    fi
    "${kubectl[@]}" get secret grafana-secrets -o jsonpath='{.data.admin-password}' | base64 -d
    printf '\n'
    ;;
  *)
    printf 'Usage: %s {health|bootstrap-password}\n' "$0" >&2
    exit 2
    ;;
esac
