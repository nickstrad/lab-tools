#!/usr/bin/env bash
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"
kube=(k3s kubectl -n lab-probes)
case "${1:-}" in
  status) "${kube[@]}" get deployment/otel-heartbeat ;;
  interval)
    if [[ $# != 2 || ! $2 =~ ^[1-9][0-9]*[smh]$ ]]; then
      printf 'Usage: %s interval DURATION (for example, 30s or 2m)\n' "$0" >&2
      exit 2
    fi
    "${kube[@]}" set env deployment/otel-heartbeat "HEARTBEAT_INTERVAL=$2"
    "${kube[@]}" rollout status deployment/otel-heartbeat --timeout=300s
    ;;
  stop) "${kube[@]}" scale deployment/otel-heartbeat --replicas=0 ;;
  start) "${kube[@]}" scale deployment/otel-heartbeat --replicas=1 ;;
  *) printf 'Usage: %s {status|interval|stop|start}\n' "$0" >&2; exit 2 ;;
esac
