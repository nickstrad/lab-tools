#!/usr/bin/env bash
set -euo pipefail
base=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=infra/k3s/versions.env
source "$base/versions.env"
fail() { printf 'k3s install: %s\n' "$*" >&2; exit 1; }
[[ $# -le 1 ]] || fail 'usage: install.sh [--dry-run]'
case "${1:-}" in
  --dry-run)
    printf 'Install %s (verified SHA256), using embedded containerd.\n' "$K3S_VERSION"
    printf 'Config: %s/config.yaml -> /etc/rancher/k3s/config.yaml\n' "$base"
    printf 'Private API/kubelet: 100.70.66.48; no ingress or ServiceLB.\n'
    printf 'User kubeconfig: /home/nick/.kube/lab-platform.yaml (0600).\n'
    printf 'Root command: sudo %q\n' "$base/install.sh"
    cat "$base/config.yaml"
    exit 0 ;;
  '') [[ $# == 0 ]] || fail 'unexpected arguments' ;;
  *) fail 'usage: install.sh [--dry-run]' ;;
esac
[[ $(uname -m) == x86_64 ]] || fail 'this pin is Linux amd64 only'
if [[ $EUID != 0 ]]; then
  if ! sudo -n true 2>/dev/null; then
    printf 'SUDO REQUIRED; no changes made. Nick must run in his terminal:\n  sudo %q\n' "$base/install.sh" >&2
    exit 3
  fi
  exec sudo -n "$base/install.sh"
fi
for cmd in curl sha256sum ip systemctl getent install cmp; do command -v "$cmd" >/dev/null || fail "missing $cmd"; done
[[ $(hostname) == nickstradlab ]] || fail 'host-specific config: expected nickstradlab'
ip -4 address show dev tailscale0 | grep -Fq '100.70.66.48/32' || fail 'expected tailnet address is absent'
getent passwd nick >/dev/null || fail 'nick user is absent'
[[ -f /etc/os-release ]] || fail 'missing OS metadata'
# Do not adopt an unrelated cluster or silently change cluster configuration.
marker=/var/lib/lab-tools/k3s-managed
if [[ ! -f $marker ]]; then
  [[ ! -e /home/nick/.kube/lab-platform.yaml ]] || fail 'dedicated kubeconfig already exists without ownership marker; inspect manually'
  [[ ! -e /etc/rancher/k3s && ! -e /var/lib/rancher/k3s && ! -e /etc/systemd/system/k3s.service && ! -e /etc/systemd/system/k3s-agent.service ]] || fail 'existing unmanaged k3s state; inspect manually'
fi
shopt -s nullglob
config_overrides=(/etc/rancher/k3s/config.yaml.d/*.yaml)
[[ ${#config_overrides[@]} == 0 ]] || fail 'k3s configuration drop-ins may override private bindings; inspect manually'
if [[ -f /etc/rancher/k3s/config.yaml ]]; then
  cmp -s "$base/config.yaml" /etc/rancher/k3s/config.yaml || fail 'existing config differs; explicit reviewed upgrade required'
fi
if [[ -e /usr/local/bin/k3s ]]; then
  printf '%s  %s\n' "$K3S_SHA256" /usr/local/bin/k3s | sha256sum -c - || fail 'existing k3s binary differs; refusing overwrite'
fi
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl --fail --location --retry 3 --connect-timeout 15 --max-time 300 \
  "https://github.com/k3s-io/k3s/releases/download/${K3S_VERSION//+/%2B}/k3s" -o "$tmp/k3s"
printf '%s  %s\n' "$K3S_SHA256" "$tmp/k3s" | sha256sum -c -
curl --fail --location --retry 3 --connect-timeout 15 --max-time 120 \
  "https://raw.githubusercontent.com/k3s-io/k3s/$K3S_VERSION/install.sh" -o "$tmp/install.sh"
printf '%s  %s\n' "$K3S_INSTALL_SHA256" "$tmp/install.sh" | sha256sum -c -
# Marker precedes owned changes so an interrupted initial install is resumable.
install -d -m 0755 /var/lib/lab-tools /etc/rancher/k3s
printf '%s\n' "$K3S_VERSION" > "$marker"
install -m 0600 "$base/config.yaml" /etc/rancher/k3s/config.yaml
install -m 0755 "$tmp/k3s" /usr/local/bin/k3s
if [[ ! -e /etc/systemd/system/k3s.service ]]; then
  INSTALL_K3S_SKIP_DOWNLOAD=true INSTALL_K3S_SKIP_START=true INSTALL_K3S_SYMLINK=skip \
    INSTALL_K3S_EXEC=server sh "$tmp/install.sh"
  install -d -m 0755 /etc/systemd/system/k3s.service.d
  cat > /etc/systemd/system/k3s.service.d/tailnet.conf <<'UNIT'
[Unit]
Wants=tailscaled.service
After=tailscaled.service
UNIT
  systemctl daemon-reload
fi
systemctl enable k3s
systemctl start k3s
for ((i=0; i<90; i++)); do
  if [[ -s /etc/rancher/k3s/k3s.yaml ]] && /usr/local/bin/k3s kubectl --request-timeout=10s --server=https://100.70.66.48:6443 --kubeconfig /etc/rancher/k3s/k3s.yaml get --raw=/readyz >/dev/null 2>&1; then break; fi
  sleep 2
done
/usr/local/bin/k3s kubectl --request-timeout=10s --server=https://100.70.66.48:6443 --kubeconfig /etc/rancher/k3s/k3s.yaml wait --for=condition=Ready node/nickstradlab --timeout=180s
# Dedicated file; never print credentials or overwrite ~/.kube/config.
install -d -m 0700 -o nick -g "$(id -gn nick)" /home/nick/.kube
install -m 0600 -o nick -g "$(id -gn nick)" /etc/rancher/k3s/k3s.yaml /home/nick/.kube/lab-platform.yaml
/usr/local/bin/k3s kubectl --kubeconfig /home/nick/.kube/lab-platform.yaml config set-cluster default --server=https://100.70.66.48:6443 >/dev/null
chown nick:"$(id -gn nick)" /home/nick/.kube/lab-platform.yaml
chmod 0600 /home/nick/.kube/lab-platform.yaml
printf 'Installed. As nick run: %q\n' "$base/verify.sh"
