# Grafana with SQLite on single-node k3s

Grafana runs as one replica with a Recreate deployment in namespace `grafana`. Its SQLite database is `/var/lib/grafana/grafana.db` on the `grafana` local-path PVC. SQLite stores Grafana users, dashboards, settings, and data-source configuration. Metrics require a separate backend. When VictoriaMetrics is deployed, use its in-cluster query URL with Grafana's Prometheus data source.

```text
Phone on tailnet → Tailscale Serve HTTPS → 127.0.0.1:13000
  → systemd user kubectl port-forward → grafana ClusterIP Service → Grafana pod
  → local-path PVC (grafana.db)
```

## Install on another Linux box

From the repo root, confirm the intended k3s context and that `local-path` is available. Use a dedicated, mode-600 kubeconfig. Adjust the user unit's kubeconfig path and k3s binary path if your host differs. Check that port 13000 is free and inspect Serve and Funnel status before using HTTPS port 443.

```bash
export KUBECONFIG="$HOME/.kube/lab-platform.yaml"
export K3S_CONFIG_FILE=/dev/null
k3s kubectl get nodes
k3s kubectl get storageclass
tailscale serve status
tailscale funnel status
export GRAFANA_ROOT_URL="https://$(tailscale status --json | jq -r '.Self.DNSName | rtrimstr(".")')/"
platform/grafana/deploy.sh
install -Dm 644 platform/grafana/grafana-port-forward.service \
  "$HOME/.config/systemd/user/grafana-port-forward.service"
systemctl --user daemon-reload
systemctl --user enable --now grafana-port-forward.service
loginctl show-user "$USER" -p Linger
curl -fsS http://127.0.0.1:13000/api/health
sudo tailscale serve --bg http://127.0.0.1:13000
curl -fsS "${GRAFANA_ROOT_URL}api/health"
```

For boot-time startup without a desktop or SSH login, enable lingering if needed with `sudo loginctl enable-linger "$USER"`. The user unit restarts the forward after an API outage or pod replacement. It uses the existing account's kubeconfig, which should remain readable only by that account. See [Serve and Funnel](tailscale-serve-funnel.md) for HTTPS approval and tailnet access policy.

## First login and phone access

Connect the phone to the same tailnet and open the HTTPS URL in its browser. Sign in as `admin`. Run this on a trusted terminal to display the generated bootstrap password and save it in a password manager.

```bash
platform/grafana/access.sh bootstrap-password
```

Change the password in Grafana after signing in. The Kubernetes secret holds the initial password and editing it does not rotate the live password stored in SQLite. Create a Grafana Viewer for routine dashboard access or for another person. Anonymous access and self-signup are disabled, and the browser session uses secure cookies. Tailnet access policy and Grafana login are independent checks.

## Verify and recover

```bash
k3s kubectl -n grafana get deploy,pods,pvc,svc
k3s kubectl -n grafana logs deployment/grafana --tail=50
k3s kubectl -n grafana exec deployment/grafana -- ls -l /var/lib/grafana/grafana.db
systemctl --user status grafana-port-forward
journalctl --user -u grafana-port-forward -n 50
tailscale serve status
tailscale funnel status
```

From the lab-tools checkout, run `platform/grafana/access.sh health` to check
the loopback and configured HTTPS endpoints.

Expect one Ready replica, a Bound PVC, a ClusterIP service, and `database: ok` from both health checks. If HTTPS fails while loopback is healthy, check the Serve configuration, MagicDNS, client tailnet connection, and access policy. A failed loopback check calls for checking the user unit, kubeconfig, and pod logs.

The PVC lives on the node and the default reclaim policy is Delete. For backup or migration, scale the Deployment to zero and wait for the pod to exit. Identify the backing directory via `k3s kubectl get pv` and the claim's bound volume name, then use a root shell on the owning node to back up the entire volume directory with ownership preserved. Back up the `grafana-secrets` Secret separately in encrypted storage, including the stable encryption key used for data-source credentials. Restore the secret and volume contents before starting the new pod. Scale back to one after backup and check health. Never delete the claim or namespace as part of a normal restart. The 2 GiB storage request is not a disk quota.

- [Grafana Docker installation and storage](https://grafana.com/docs/grafana/latest/setup-grafana/installation/docker/)
- [Grafana configuration](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/)
