#!/usr/bin/env bash
set -euo pipefail

: "${KUBECONFIG:?Set KUBECONFIG to the intended cluster kubeconfig}"
export KUBECONFIG
export K3S_CONFIG_FILE=${K3S_CONFIG_FILE:-/dev/null}
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
kube=(k3s kubectl)
obs=(k3s kubectl -n observability)
probe=(k3s kubectl -n lab-probes)
grafana=(k3s kubectl -n grafana)

"${grafana[@]}" get deployment grafana -o name
"$base/../../infra/install-helm.sh"
"$base/../prometheus/deploy.sh"

"${obs[@]}" apply -f "$base/collector.yaml"
collector_hash=$(sha256sum "$base/collector.yaml" | cut -d ' ' -f1)
"${obs[@]}" set env deployment/otel-collector "LAB_COLLECTOR_CONFIG_SHA=$collector_hash"
"${obs[@]}" rollout status deployment/otel-collector --timeout=240s

"${kube[@]}" create namespace lab-probes --dry-run=client -o yaml | "${kube[@]}" apply -f -
"${probe[@]}" create configmap otel-heartbeat-server-source \
  --from-file="$base/heartbeat/main.go" --from-file="$base/heartbeat/go.mod" --from-file="$base/heartbeat/go.sum" \
  --dry-run=client -o yaml | "${probe[@]}" apply -f -
heartbeat_hash=$(cat "$base"/heartbeat/{main.go,go.mod,go.sum} | sha256sum | cut -d ' ' -f1)
sed "s/HEARTBEAT_SOURCE_HASH/$heartbeat_hash/" "$base/heartbeat/deployment.yaml" | "${probe[@]}" apply -f -
"${probe[@]}" rollout status deployment/otel-heartbeat --timeout=300s
"${probe[@]}" delete cronjob otel-heartbeat --ignore-not-found --cascade=foreground --timeout=90s
"${probe[@]}" delete configmap otel-heartbeat-source --ignore-not-found

"${grafana[@]}" create configmap lab-observability \
  --from-file="$base/grafana/datasource.yaml" --from-file="$base/grafana/provider.yaml" \
  --from-file="$base/grafana/heartbeat.json" --from-file="$base/grafana/host.json" --dry-run=client -o yaml | "${grafana[@]}" apply -f -
grafana_hash=$(cat "$base"/grafana/{datasource.yaml,provider.yaml,heartbeat.json,host.json} | sha256sum | cut -d ' ' -f1)
"${grafana[@]}" patch deployment grafana --type=strategic \
  --patch "$(sed "s/CONFIG_HASH/$grafana_hash/" "$base/grafana/deployment-patch.yaml")"
"${grafana[@]}" rollout status deployment/grafana --timeout=240s
