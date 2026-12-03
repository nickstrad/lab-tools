#!/usr/bin/env bash
# Checks that the Collector's host_metrics receiver is delivering fresh host
# samples (job="lab-host") to Prometheus, queried from the Grafana pod.
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"

k3s kubectl -n observability rollout status deployment/otel-collector --timeout=30s
query='count by (__name__) ({job="lab-host",__name__=~"system_(uptime_seconds|cpu_time_seconds_total|memory_usage_bytes|filesystem_utilization_ratio|disk_io_bytes_total|network_io_bytes_total)"})'
encoded=$(jq -rn --arg q "$query" '$q|@uri')
k3s kubectl -n grafana exec deployment/grafana -- wget -qO- \
  "http://lab-prometheus.observability.svc/api/v1/query?query=$encoded" |
  jq -e '.status == "success" and (.data.result | length) == 6' >/dev/null
printf 'host metrics: all 6 core metric families fresh for job=lab-host\n'
