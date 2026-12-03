# Home lab platform operations

For the standalone Grafana instance and private phone access, see
[Grafana on k3s](../kb/writeups/grafana-k3s.md) and
[Tailscale Serve and Funnel](../kb/writeups/tailscale-serve-funnel.md).

The configuration is specific to `nickstradlab` (Linux amd64), a single
physical failure domain. Read `STATE.md` for **actual** installation status:
these commands describe intended operations and are not evidence of a live
cluster. The inventory is in `docs/evidence/host-inventory-2026-12-01.txt`.

## Current direction and live baseline (2026-12-02)

Nick's ruling changes the planned path to **OTel SDK → shared OTel Collector →
VictoriaMetrics**. Collector is the application ingestion/fan-out point, with
OTLP gRPC/HTTP and remote write to VM; applications never target backends.
See [the implementation design](../docs/home-lab-platform-plan.md#collector-and-victoriametrics-implementation-design-not-deployed)
for exact endpoints, resource/retention reasoning and acceptance tests.
`platform/prometheus/` is preserved unchanged as a kept alternative, not
deprecated. All Prometheus-specific operations below apply only if that
alternative is later selected; they are not the next primary rollout steps.

Read-only checks at 02:08:23 UTC confirm k3s v1.37.2+k3s1 is active, node Ready
at 100.70.66.48, embedded containerd 2.3.7-k3s1, CoreDNS/local-path Running,
and nick's dedicated kubeconfig mode 600. Default `local-path` has Delete
reclaim policy; the planned Retain class is not installed. No observability
namespace or Collector/VM/Prometheus workload exists. The earlier sudo stop
was resolved; see [recovery notes](../kb/writeups/k3s-node-registration.md).
[Live evidence](../docs/evidence/otel-vm-live-inventory-2026-12-02.txt) supersedes
old not-installed notes. This pass performs no installs, restart or mutations.

Future authorized VM deployment must create its own reviewed namespace/quota/
Retain-class configuration; do not run Prometheus prerequisites for it. Plan
30d VM time retention, a 12Gi VM storage envelope plus 2Gi future Collector
spool allowance and 1Gi alert state, within 15Gi total. PVC requests are not
hard quotas, and VM has no Prometheus-style 10GB block-retention equivalent.
VM free-space rejection protects the shared host floor, not a per-PVC byte cap.
Measure index/merge growth, partition retention boundaries and queue drops.
The common plan specifies the 2 CPU/2Gi aggregate component budget.

Proposed private VM query UI after a later deployment (not available now):

```sh
K3S_CONFIG_FILE=/dev/null KUBECONFIG=/home/nick/.kube/lab-platform.yaml \
  /usr/local/bin/k3s kubectl -n observability port-forward \
  --address 127.0.0.1 service/victoria-metrics 8428:8428
# From the laptop, in another terminal:
ssh -N -L 8428:127.0.0.1:8428 nick@nickstradlab
```

Open `http://127.0.0.1:8428/vmui/`; query `/api/v1/query` through that same
localhost tunnel. Collector writes to the private VM `/api/v1/write` endpoint.
Future verification must send known OTLP metrics through Collector and query
expected values/labels in VM, demonstrate persisted data after restart, test
backpressure/rejection/freshness, and verify private networking. Readiness or
an empty successful API response alone is not pipeline proof. No migration,
Prometheus removal, service restart or deployment is part of this docs update.

## Existing packaging and kept Prometheus alternative pins

K3s `v1.37.2+k3s1` uses its embedded containerd, separate from Docker's
containerd. Both the binary and upstream installer are SHA256 pinned in
`infra/k3s/versions.env`. The installer does not select a moving release
channel. Helm `v3.22.1` installs without sudo into
`~/.local/lib/lab-platform/v3.22.1/helm`, with its archive checksum checked.
Prometheus community chart `31.0.1` packages Prometheus `v3.16.0`; its archive
checksum is checked before rendering or installing. This maintained standalone
chart avoids a custom operator and does not install Grafana. Pins were checked
against upstream on 2026-12-01. Version pins are reproducible inputs, not a
promise that future versions or mutable image tags cannot change: verification
prints the resolved container image IDs for the evidence record.

Upstream references:
- <https://github.com/k3s-io/k3s/releases/tag/v1.37.2%2Bk3s1>
- <https://docs.k3s.io/cli/server>
- <https://docs.k3s.io/cli/agent>
- <https://docs.k3s.io/networking/basic-network-options>
- <https://github.com/helm/helm/releases/tag/v3.22.1>
- <https://github.com/prometheus-community/helm-charts/releases/tag/prometheus-31.0.1>
- <https://prometheus.io/docs/prometheus/latest/storage/>

## Existing bootstrap and kept Prometheus alternative: preview/install

From the repository root, as nick:

```sh
./infra/k3s/install.sh --dry-run
./infra/install-helm.sh --dry-run
./infra/install-helm.sh
./platform/prometheus/deploy.sh --dry-run > /tmp/prometheus-rendered.yaml
./infra/k3s/install.sh
./infra/k3s/verify.sh
./platform/prometheus/deploy.sh
./platform/prometheus/verify.sh
```

The k3s script checks `sudo -n` and exits 3 without changing anything if a
password is needed. It prints the exact command Nick must run interactively;
no password is read, saved or guessed by automation. In tmux
`lab-platform-orch`, Nick can run:

```sh
cd /home/nick/Software/lab-tools
sudo ./infra/k3s/install.sh
./infra/k3s/verify.sh
./infra/install-helm.sh
./platform/prometheus/deploy.sh
```

The script refuses an unmanaged existing cluster, a changed binary, or a
changed configuration. An unchanged installation can be run again to start
its service and refresh nick's dedicated kubeconfig. It does not restart a
healthy service just to repeat installation. Partial initial installs retain
an ownership marker and are resumable. Investigate failures before retrying;
there is no automatic destructive rollback.

Kubeconfig lives at `/home/nick/.kube/lab-platform.yaml`, mode 0600. It holds
cluster-admin credentials and must stay outside Git; existing `~/.kube/config`
is untouched. Refresh the dedicated copy by rerunning installation after k3s
rotates its embedded client credentials. Use the bundled kubectl explicitly:

```sh
export K3S_CONFIG_FILE=/dev/null
export KUBECONFIG=/home/nick/.kube/lab-platform.yaml
/usr/local/bin/k3s kubectl get nodes -o wide
/usr/local/bin/k3s kubectl -n observability get pods,pvc
```

## Private access and network scope

K3s API and kubelet bind only the host's Tailscale IPv4 `100.70.66.48`; the
kubeconfig explicitly targets that API address. Kubernetes service routing can
reach the advertised API address from pods. The kept Prometheus manifests define ClusterIP services,
no host port, ingress or NodePort. A namespace ingress policy limits pod-to-pod
access to the observability namespace; local port forwarding remains available.
Traefik, ServiceLB, metrics-server and Prometheus host-network exporters are
disabled. Flannel `host-gw` avoids a UDP VXLAN listener and is suitable only for
this initial single-host topology. Revisit routing deliberately before joining
another machine; do not assume host-gw works across tailnet peers.

Installing Kubernetes necessarily creates its own CNI interfaces, pod routes,
forwarding and kube-proxy/network-policy rules. It does not edit SSH, Tailscale,
LAN interface configuration, Docker configuration or existing volumes. Default
pod/service CIDRs `10.42.0.0/16` and `10.43.0.0/16` do not overlap the inventoried
host routes. Recheck routes before running on a changed host. `verify.sh` fails
on wildcard/public listeners for the known k3s API/kubelet/proxy ports. Also
inspect `ss -lntup` and verify SSH/Tailscale remain healthy after first install.
The host has globally routed IPv6, so wildcard host listeners are unacceptable.

Start the native query UI on the lab:

```sh
KUBECONFIG=/home/nick/.kube/lab-platform.yaml /usr/local/bin/k3s kubectl \
  -n observability port-forward --address 127.0.0.1 service/lab-prometheus 9090:80
```

From Nick's laptop:

```sh
ssh -N -L 9090:127.0.0.1:9090 nick@nickstradlab
```

Open `http://127.0.0.1:9090` locally. Both forwarders bind localhost. Do not use
`--address 0.0.0.0`, publish ports, or commit kubeconfig/token material.

## Kept Prometheus alternative: capacity and persistence

The host has 12 logical CPUs (6 physical), about 12 GiB RAM and 83 GiB free on
its 98 GiB root filesystem. Kubelet reserves 1 CPU/1 GiB for system services
and 0.5 CPU/512 MiB for Kubernetes and evicts at 500 MiB available memory or
15% free node/image filesystem. These are scheduling/eviction safeguards,
not a guarantee against host exhaustion by non-Kubernetes processes.

Prometheus requests 250m CPU/512 MiB and is limited to 1 CPU/1536 MiB; its
reloader requests 10m/32 MiB and is limited to 100m/64 MiB. Its proposed namespace quotas
bound aggregate requests, limits, PVC count and requested storage. Its initial
collection would be **self-scrape only**, every 15 seconds, with 15-second rule
intervals. OTel infrastructure collection, app scrape jobs, Alertmanager,
notification delivery and campaign metrics are future work in the cross-repo
plan. Do not mistake self-scrape verification for complete host observability.

A single StatefulSet retains its PVC on deletion/scale-down and uses the
`lab-local-retain` StorageClass (local-path provisioner, `Retain` policy).
The PVC requests 15 GiB; Prometheus retention is 30 days **or** 10 GB of TSDB
blocks, whichever expires first. WAL/head/compaction need additional space.
Local-path storage **does not enforce the PVC request as a disk quota**.
Keep at least 20 GiB host free; inspect `df -h /`, TSDB size, WAL size and
container images routinely. Stop new campaigns before reaching this floor;
never delete application data as automatic space recovery. A host-wide disk
quota and external notification are not delivered by this initial setup.
PVC retention does not protect against physical disk failure; backups must
leave this host. Do not place experiment evidence only in an app under test.

## Existing verifiers and future restart check (not run in this pass)

`infra/k3s/verify.sh` checks systemd active/enabled, the pinned version, API
readiness, node Ready, storage class visibility, private listener bindings and
kubeconfig permissions. `platform/prometheus/verify.sh` checks StatefulSet
rollout, Ready pods, Bound PVC and ClusterIP, then opens an ephemeral localhost
port-forward and requires `up{job="prometheus"}` to return a sample of `1`.
It prints JSON query evidence and resolved image IDs, and always cleans up its
own forwarder. Save output in `docs/evidence/` only after checking it contains
no secrets. Failed readiness requires investigation, not a PASS based on a
script's launch or Helm's exit code.

After initial Ready/query verification, while only this new platform is
running and with administrative SSH still working, a service restart check is:

```sh
sudo systemctl restart k3s
./infra/k3s/verify.sh
./platform/prometheus/verify.sh
systemctl is-active ssh tailscaled
```

If sudo needs a password, stop and record this exact pending command in
`STATE.md`; Nick executes it in his terminal. A restart interrupts cluster
management briefly; do not perform it during unrelated campaigns. No reboot
is authorized. Successful service restart does not prove reboot recovery;
record reboot recovery as deferred until Nick authorizes a reboot.

## Kept Prometheus alternative stop and general recovery

Ordinary Prometheus stop keeps data:

```sh
KUBECONFIG=/home/nick/.kube/lab-platform.yaml /usr/local/bin/k3s kubectl \
  -n observability scale statefulset/lab-prometheus --replicas=0
```

Run deployment again to restore its declared single replica. Before any
upgrade, capture versions, values, resolved images, PVC/PV identities and a
restorable backup. Use pinned chart history only after checking Prometheus
TSDB compatibility; Helm rollback is not proof that old software can safely
read newly written state. The install script deliberately refuses automatic
k3s binary/config upgrades; design and review those separately.

For a broken initial installation, inspect `systemctl status k3s` and
`sudo journalctl -u k3s --since '-15 minutes'` locally (logs may be sensitive).
Preserve `/var/lib/rancher/k3s`, `/etc/rancher/k3s`, token material, and all PV
paths before recovery. `sudo systemctl stop k3s` stops the control plane but
may leave containerd workloads alive; it is not a data-removal procedure.

**Do not run `/usr/local/bin/k3s-uninstall.sh` or `k3s-killall.sh` as rollback.**
The upstream installer creates these scripts, but uninstall removes local
cluster state/storage and killall changes cluster networking. Uninstall,
PVC/PV deletion, namespace deletion, and destructive disk cleanup require an
explicit separately approved recovery procedure with verified backups. Never
remove Docker volumes or change administrative networking to repair k3s.

## Historical first installation attempt

The earlier mission stopped at sudo with exit 3; its original evidence remains
in `docs/evidence/stage2-attempt.txt`. Nick subsequently completed installation
and recovered the initial node-registration race. Current live state is recorded
above and in the December 2 inventory. Do not rerun bootstrap or deploy the kept
Prometheus alternative merely because the historical transcript names them.
Runtime proof for the future Collector/VM path and service-restart/reboot
recovery are still separate work; none was performed in this docs-only pass.
