#!/usr/bin/env bash
set -euo pipefail
[[ $# == 0 ]] || { echo 'usage: verify.sh' >&2; exit 2; }
export KUBECONFIG=${KUBECONFIG:-/home/nick/.kube/lab-platform.yaml}
kube() { /usr/local/bin/k3s kubectl --request-timeout=30s -n observability "$@"; }
[[ $(kube config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://100.70.66.48:6443 ]] || {
  echo 'Refusing kubeconfig for another API endpoint; expected https://100.70.66.48:6443' >&2; exit 1;
}
kube rollout status statefulset/lab-prometheus --timeout=180s
kube wait --for=condition=Ready pod -l app.kubernetes.io/instance=lab-prometheus --timeout=180s
kube get pods,pvc,service -o wide
[[ $(kube get service lab-prometheus -o jsonpath='{.spec.type}') == ClusterIP ]]
[[ $(kube get pvc storage-volume-lab-prometheus-0 -o jsonpath='{.status.phase}') == Bound ]]
tmp=$(mktemp -d)
pid=''
# Called by EXIT trap.
# shellcheck disable=SC2329
cleanup() { if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi; rm -rf -- "$tmp"; }
trap cleanup EXIT
# Let kubectl choose a free local port; never bind to LAN/public addresses.
kube port-forward --address 127.0.0.1 service/lab-prometheus :80 > "$tmp/forward.log" 2>&1 &
pid=$!
port=''
for ((i=0; i<50; i++)); do
  kill -0 "$pid" 2>/dev/null || { cat "$tmp/forward.log" >&2; exit 1; }
  port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> .*/\1/p' "$tmp/forward.log" | head -1)
  [[ -z $port ]] || break
  sleep 0.2
done
[[ -n $port ]] || { cat "$tmp/forward.log" >&2; exit 1; }
curl -fsS --max-time 15 "http://127.0.0.1:$port/-/ready"
# A successful HTTP status alone is insufficient: prove scraped self-metrics exist.
for ((i=0; i<12; i++)); do
  curl -fsS --max-time 15 --get --data-urlencode 'query=up{job="prometheus"}' \
    "http://127.0.0.1:$port/api/v1/query" > "$tmp/query.json"
  if python3 - "$tmp/query.json" <<'PY'
import json,sys
x=json.load(open(sys.argv[1]))
assert x['status']=='success', x
assert x['data']['resultType']=='vector', x
assert any(r['value'][1]=='1' for r in x['data']['result']), x
print(json.dumps(x,sort_keys=True))
PY
  then
    kube get pods -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{range .status.containerStatuses[*]}{.name}{" "}{.imageID}{"\n"}{end}{end}'
    echo 'Prometheus Ready and self-scrape API query verified.'
    exit 0
  fi
  sleep 5
done
echo 'Prometheus self-scrape query failed' >&2
exit 1
