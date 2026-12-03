#!/usr/bin/env bash
# Apply individual parts of the observability stack without touching the
# heartbeat probe (deploy.sh does everything, including starting the probe).
#   apply.sh collector   shared OTLP Collector (pod network, ClusterIP)
#   apply.sh host-agent  per-node host_metrics DaemonSet (hostNetwork, no ports)
#   apply.sh grafana     data source + provisioned dashboards
#   apply.sh all         the three above, in order
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
obs=(k3s kubectl -n observability)
grafana=(k3s kubectl -n grafana)

collector() {
  "${obs[@]}" apply -f "$base/collector.yaml"
  "${obs[@]}" set env deployment/otel-collector \
    "LAB_COLLECTOR_CONFIG_SHA=$(sha256sum "$base/collector.yaml" | cut -d ' ' -f1)"
  "${obs[@]}" rollout status deployment/otel-collector --timeout=240s
}

host_agent() {
  "${obs[@]}" apply -f "$base/host-agent.yaml"
  "${obs[@]}" set env daemonset/otel-host-agent \
    "LAB_AGENT_CONFIG_SHA=$(sha256sum "$base/host-agent.yaml" | cut -d ' ' -f1)"
  "${obs[@]}" rollout status daemonset/otel-host-agent --timeout=240s
}

grafana_dashboards() {
  local files=(datasource.yaml provider.yaml heartbeat.json host.json artifact-backup.json lab-experiments-overview.json lab-experiment-detail.json) args=() f
  for f in "${files[@]}"; do args+=(--from-file="$base/grafana/$f"); done
  "${grafana[@]}" create configmap lab-observability "${args[@]}" --dry-run=client -o yaml |
    "${grafana[@]}" apply -f -
  local hash
  hash=$(cd "$base/grafana" && cat "${files[@]}" | sha256sum | cut -d ' ' -f1)
  "${grafana[@]}" patch deployment grafana --type=strategic \
    --patch "$(sed "s/CONFIG_HASH/$hash/" "$base/grafana/deployment-patch.yaml")"
  "${grafana[@]}" rollout status deployment/grafana --timeout=240s
}

case "${1:-}" in
  collector) collector ;;
  host-agent) host_agent ;;
  grafana) grafana_dashboards ;;
  all) collector; host_agent; grafana_dashboards ;;
  *) printf 'Usage: %s {collector|host-agent|grafana|all}\n' "$0" >&2; exit 2 ;;
esac
