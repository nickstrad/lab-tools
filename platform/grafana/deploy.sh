#!/usr/bin/env bash
set -euo pipefail

: "${KUBECONFIG:?Set KUBECONFIG to the intended k3s cluster kubeconfig}"
: "${GRAFANA_ROOT_URL:?Set GRAFANA_ROOT_URL to the Grafana HTTPS URL}"
if [[ $GRAFANA_ROOT_URL != https://* ]]; then
  echo 'GRAFANA_ROOT_URL must use https://' >&2
  exit 1
fi
export K3S_CONFIG_FILE=${K3S_CONFIG_FILE:-/dev/null}
manifest="$(dirname -- "${BASH_SOURCE[0]}")/resources.yaml"
kubectl=(k3s kubectl)
grafana=(k3s kubectl -n grafana)

"${kubectl[@]}" create namespace grafana --dry-run=client -o yaml | "${kubectl[@]}" apply -f -
if [[ -z $("${grafana[@]}" get secret grafana-secrets --ignore-not-found -o name) ]]; then
  # Send generated values through stdin. Preserve the existing secret on reruns.
  admin_password=$(openssl rand -hex 24)
  secret_key=$(openssl rand -hex 32)
  {
    printf 'admin-password=%s\n' "$admin_password"
    printf 'secret-key=%s\n' "$secret_key"
  } | "${grafana[@]}" create secret generic grafana-secrets --from-env-file=/dev/stdin
fi
root_url="${GRAFANA_ROOT_URL%/}/"
previous_url=$("${grafana[@]}" get configmap grafana-url --ignore-not-found -o jsonpath='{.data.root-url}')
"${grafana[@]}" create configmap grafana-url --from-literal="root-url=$root_url" --dry-run=client -o yaml |
  "${grafana[@]}" apply -f -
"${grafana[@]}" apply -f "$manifest"
if [[ -n $previous_url && $previous_url != "$root_url" ]]; then
  "${grafana[@]}" rollout restart deployment/grafana
fi
"${grafana[@]}" rollout status deployment/grafana --timeout=240s
