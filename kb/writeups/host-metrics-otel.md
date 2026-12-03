# Host metrics through the OpenTelemetry Collector

Decided and deployed 2026-12-03 on the single-node k3s lab. The stack is
OTLP → shared Collector (contrib 0.166.0) → Prometheus remote write → Grafana.
See [the observability README](../../platform/observability/README.md) for
the exact pipeline and the metric table.

## Options considered, least resource cost first

Typical figures; only the chosen option was measured.

| Option | Extra footprint | Notes |
| --- | --- | --- |
| **`host_metrics` in the existing Collector (chosen)** | No new process, a few MB | OTel-native names (`system_*`). Needs host mounts on the shared pod, plus `hostNetwork` for host network stats. One Deployment covers one node only. |
| node_exporter, scraped by Prometheus or the Collector's `prometheus` receiver | ~15–25 MB RSS | `node_*` names work with community dashboards (e.g. Grafana 1860). Broader coverage: hwmon, systemd, conntrack. |
| Second Collector as a `host_metrics` DaemonSet | ~50–150 MB RSS (contrib build) | The standard multi-node pattern. Can use `hostNetwork` without exposing the shared OTLP endpoint. |
| kubeletstats / kube-prometheus-stack | Highest | Covers pods and containers. kube-prometheus-stack duplicates the Prometheus and Grafana already deployed. |
| Grafana Alloy or Telegraf on the host | An extra agent | Only worth it to standardize on one of them. |

The scrape interval and the enabled scrapers matter more than the option you
pick. Keep the `process` scraper off, because per-process series dominate the
cost. Leave CPU per-core off; it is the default.

## Configuration choices

- `root_path: /hostfs` with a read-only hostPath `/` mount and
  `mountPropagation: HostToContainer`. The pod stays non-root (UID 10001)
  with all capabilities dropped. Reading `/proc`, `/sys` and running `statfs`
  on the included mounts works as non-root.
- In contrib 0.166 the receiver is named `host_metrics`. The `hostmetrics`
  alias still works but logs a deprecation warning.
- The pipeline is separate (`metrics/host`), so the identifying resource
  attributes never touch application OTLP data. `resource/host` upserts
  `service.name=lab-host` and `service.instance.id=$NODE_NAME` (downward
  API). The remote-write exporter maps these to `job` and `instance`, which
  avoids `resource_to_telemetry_conversion`.
- `transform/host` uses `replace_pattern(attributes["device"], "^/hostfs", "")`.
  The root LV otherwise shows as `/hostfs/dev/dm-0`.
- Disk excludes `loop*`, `ram*`, `sr*`, `dm-*` and partitions, to avoid
  double-counting the whole-disk I/O. Filesystem includes only ext4, xfs,
  btrfs and vfat, and excludes kubelet, k3s, `/run`, `/snap`, `/proc`, `/sys`
  and `/dev` mounts.
- Optional metrics enabled: `system.cpu.logical.count` (for load per core),
  `system.memory.utilization` and `system.filesystem.utilization`.

## Gotcha: network namespace, and the hostNetwork choice

`/hostfs/proc/net` is a symlink to `self/net`. In the host's procfs, `self`
is the reading Collector process, which lives in the pod's network namespace.
Even with `root_path`, the network scraper (and `system.network.connections`)
reports the pod's `eth0`. This was confirmed on 2026-12-03, when only `eth0`
appeared and the host's `enp2s0`, `tailscale0` and `cni0` were missing.

**Chosen on 2026-12-03:** `hostNetwork: true` plus
`dnsPolicy: ClusterFirstWithHostNet` on the shared Collector. It is the
simplest change and adds no process.

- Bind every listener to `${env:POD_IP}` (downward API `status.podIP`). With
  hostNetwork that is the node InternalIP, so the ports do not open on every
  host interface. Where the node IP is the tailnet address, the LAN cannot
  reach OTLP.
- The Service endpoint becomes the node IP, so in-cluster clients are
  unchanged. Readiness probes hit the pod IP and still work.
- NetworkPolicy does not apply to hostNetwork pods. Remove any policy rather
  than keep one that looks like protection.
- The Collector's internal telemetry defaults to `127.0.0.1:8888` on the
  host. Host ports 4317, 4318, 13133 and 8888 are taken, so any other OTel
  agent on the host will collide, and the Deployment must use `Recreate`.
- Exclude `lo`, `veth*`, `flannel.*` and `docker0`. `cni0` carries pod
  traffic, which also appears on the uplinks, so do not sum interfaces.

**Smells and the better fix**, in priority order:

1. *Unauthenticated OTLP on the node IP.* Any peer that can reach it can
   write arbitrary series into Prometheus: spoofed metrics, or a cardinality
   flood that fills the TSDB. Fix: split the roles (item 2). Short of that,
   add receiver auth (`bearertokenauth` or mTLS) or restrict 4317/4318/13133
   to this host in the network ACLs (Tailscale ACL grants).
2. *One pod does two jobs* (shared ingest gateway, and a privileged-ish host
   agent with `/` mounted plus hostNetwork). Fix: a dedicated host-agent
   DaemonSet with hostNetwork and `/hostfs`, **no listening ports**
   (telemetry off or on loopback), exporting OTLP to the shared Collector
   Service. Return the shared Collector to pod networking, `0.0.0.0` binds
   and its NetworkPolicy. Costs one more collector, about 40–50 MB, or
   node_exporter at about 20 MB with a scrape. This also fixes multi-node
   coverage (item 4).
3. *Exposure depends on the k3s `node-ip`.* If the node IP changed to the
   LAN address, the ports would silently move to the LAN. Fix: keep
   `node-ip` pinned in the k3s config, and have the verifier assert the
   listener address. Item 2 removes the dependency.
4. *Deployment, not DaemonSet.* It only measures the node it lands on. Fix:
   the DaemonSet in item 2.

## Prometheus names (remote write, suffixes on)

`system.cpu.time` → `system_cpu_time_seconds_total`; `system.memory.usage`
→ `system_memory_usage_bytes`; utilization metrics → `*_ratio`; load →
`system_cpu_load_average_1m`. Memory states are `used`, `free`, `buffered`,
`cached`, `slab_reclaimable` and `slab_unreclaimable`. `used` excludes cache
and buffers.

## Dashboard queries

The dashboard has one `$instance` variable, from
`label_values(system_uptime_seconds{job="lab-host"}, instance)`. Main queries:

- CPU busy: `1 - sum(rate(system_cpu_time_seconds_total{state="idle"}[2m])) / sum(rate(system_cpu_time_seconds_total[2m]))`
- Load per core: `max(system_cpu_load_average_1m) / max(system_cpu_logical_count)`
- Memory used: `system_memory_utilization_ratio{state="used"}`
- Disk busy: `rate(system_disk_io_time_seconds_total[2m])`
- Swap activity: `rate(system_paging_operations_total{type="major"}[2m])`

Use a `[2m]` rate window, which covers four samples at 30s.

## Verifying

`platform/observability/verify-host.sh` checks six core metric families (now including network)
from the Grafana pod. Grafana 13 keeps provisioned dashboards in unified
storage: the `resource` table in `grafana.db`, not the legacy `dashboard`
table. Look for `name='lab-host-metrics'` there if you need to confirm
provisioning without API credentials.
