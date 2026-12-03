#!/usr/bin/env bash
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)

k3s kubectl -n observability rollout status deployment/otel-collector --timeout=30s
k3s kubectl -n lab-probes rollout status deployment/otel-heartbeat --timeout=30s
k3s kubectl -n grafana exec deployment/grafana -- wget -qO- \
  'http://lab-prometheus.observability.svc/api/v1/query?query=lab_heartbeat%5B3m%5D' |
  jq -e 'select(.status == "success") | .data.result[] | select(.metric.job == "lab-heartbeat") | select(any(.values[]; .[1] == "1"))'
"$base/../grafana/access.sh" health
