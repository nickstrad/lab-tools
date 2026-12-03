#!/usr/bin/env bash
# Lists dashboards stored in Grafana (title, UID, panel count, provisioning
# source) without API credentials. Copies grafana.db out of the pod to a
# private temp file, reads it read-only (Grafana 13 keeps dashboards in the
# unified-storage `resource` table), then deletes the copy.
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-$HOME/.kube/lab-platform.yaml}"
export K3S_CONFIG_FILE="${K3S_CONFIG_FILE:-/dev/null}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
chmod 700 "$tmp"
k3s kubectl -n grafana exec deployment/grafana -- cat /var/lib/grafana/grafana.db >"$tmp/grafana.db"

python3 -I - "$tmp/grafana.db" <<'PY'
import json, sqlite3, sys
db = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
rows = db.execute("select name, value from resource where resource = 'dashboards' order by name")
print(f"{'UID':<22} {'PANELS':>6}  {'TITLE':<28} SOURCE")
for name, value in rows:
    doc = json.loads(value)
    spec = doc.get("spec", {})
    src = doc.get("metadata", {}).get("annotations", {}).get("grafana.app/sourcePath", "(UI)")
    print(f"{name:<22} {len(spec.get('panels', [])):>6}  {spec.get('title', ''):<28} {src}")
PY
