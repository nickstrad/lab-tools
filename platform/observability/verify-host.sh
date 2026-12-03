#!/usr/bin/env bash
# Verifies host metrics and the observability exposure model:
#  1. the otel-host-agent DaemonSet is rolled out on every node;
#  2. fresh core metric families for job="lab-host" reach Prometheus
#     (queried from the Grafana pod, like Grafana itself);
#  3. the shared Collector is on the pod network (not hostNetwork) and its
#     NetworkPolicy exists;
#  4. when run on a node: no OTel Collector port listens in the host network
#     namespace (the agent must open none, the Collector must not be hostNetwork).
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"
obs=(k3s kubectl -n observability)
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

"${obs[@]}" rollout status daemonset/otel-host-agent --timeout=30s
"${obs[@]}" rollout status deployment/otel-collector --timeout=30s

families='uptime_seconds|cpu_time_seconds_total|memory_usage_bytes|filesystem_utilization_ratio|disk_io_bytes_total|network_io_bytes_total'
query="count by (__name__) ({job=\"lab-host\",__name__=~\"system_($families)\"})"
encoded=$(jq -rn --arg q "$query" '$q|@uri')
k3s kubectl -n grafana exec deployment/grafana -- wget -qO- \
  "http://lab-prometheus.observability.svc/api/v1/query?query=$encoded" |
  jq -e '.status == "success" and (.data.result | length) == 6' >/dev/null ||
  fail 'not all 6 host metric families are fresh for job=lab-host'
printf 'ok: all 6 host metric families fresh for job=lab-host\n'

[[ "$("${obs[@]}" get deployment otel-collector -o jsonpath='{.spec.template.spec.hostNetwork}')" != true ]] ||
  fail 'shared otel-collector runs with hostNetwork; OTLP would be exposed on host addresses'
"${obs[@]}" get networkpolicy otel-metrics-ingress -o name >/dev/null ||
  fail 'NetworkPolicy otel-metrics-ingress is missing'
printf 'ok: shared Collector on pod network with NetworkPolicy\n'

nodes=$(k3s kubectl get nodes -o jsonpath='{.items[*].metadata.name}')
if [[ " $nodes " == *" $(hostname) "* ]]; then
  # 4317/4318 OTLP, 13133 health, 8888 telemetry, 55679 zpages, 1777 pprof.
  listeners=$(ss -ltnH | awk '{print $4}' | grep -E ':(4317|4318|13133|8888|55679|1777)$' || true)
  [[ -z "$listeners" ]] || fail "OTel ports listening in the host network namespace: $listeners"
  printf 'ok: no OTel ports listening on host addresses of %s\n' "$(hostname)"
else
  printf 'skip: host listener check (run on a cluster node)\n'
fi
