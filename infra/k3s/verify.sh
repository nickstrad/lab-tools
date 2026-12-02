#!/usr/bin/env bash
set -euo pipefail
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=infra/k3s/versions.env
source "$base/versions.env"
[[ $# == 0 ]] || { echo 'usage: verify.sh' >&2; exit 2; }
export KUBECONFIG=${KUBECONFIG:-/home/nick/.kube/lab-platform.yaml}
[[ -r $KUBECONFIG ]] || { echo "Missing readable kubeconfig: $KUBECONFIG" >&2; exit 1; }
kube() { /usr/local/bin/k3s kubectl --request-timeout=30s "$@"; }
[[ $(kube config view --minify -o jsonpath='{.clusters[0].cluster.server}') == https://100.70.66.48:6443 ]] || {
  echo 'Refusing kubeconfig for another API endpoint; expected https://100.70.66.48:6443' >&2; exit 1;
}
systemctl is-active k3s
systemctl is-enabled k3s
/usr/local/bin/k3s --version
[[ $(/usr/local/bin/k3s --version | head -1) == "k3s version $K3S_VERSION "* ]]
kube get --raw=/readyz
kube wait --for=condition=Ready node/nickstradlab --timeout=180s
kube get nodes -o wide
kube get pods -A -o wide
kube get storageclass
# Bind checks catch accidental wildcard/public listeners on known platform ports.
python3 - <<'PY'
import subprocess
lines=subprocess.check_output(['ss','-H','-lnt'],text=True).splitlines()
ports={'6443','6444','10250','10249','10256'}
seen=set()
for line in lines:
    endpoint=line.split()[3]
    address,_,port=endpoint.rpartition(':')
    if port in ports:
        if address not in {'100.70.66.48','127.0.0.1','[::1]'}:
            raise SystemExit('Unsafe platform listener: '+endpoint)
        seen.add(port)
        print('Private listener:', endpoint)
if not {'6443','10250'} <= seen:
    raise SystemExit('Expected API/kubelet listener missing')
PY
printf 'k3s verification passed; kubeconfig mode: '
stat -c '%a' "$KUBECONFIG"
[[ $(stat -c '%a' "$KUBECONFIG") == 600 ]]
