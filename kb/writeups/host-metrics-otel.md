# Host metrics through the OpenTelemetry Collector

Decided and deployed 2026-12-03 on the single-node k3s lab. The stack is a
per-node host agent → OTLP → shared Collector (contrib 0.166.0) → Prometheus
remote write → Grafana.
See [the observability README](../../platform/observability/README.md) for
the exact pipeline and the metric table.

## Options considered, least resource cost first

Typical figures, except the two measured rows. The lab ended on the second Collector DaemonSet, after trying the first row; see Current design.

| Option | Extra footprint | Notes |
| --- | --- | --- |
| `host_metrics` in the existing Collector (tried, reverted) | No new process, a few MB | Needs host mounts on the shared pod, plus `hostNetwork` for host network stats, which exposes OTLP on the node IP. One Deployment covers one node only. |
| node_exporter, scraped by Prometheus or the Collector's `prometheus` receiver | ~15–25 MB RSS | `node_*` names work with community dashboards (e.g. Grafana 1860). Broader coverage: hwmon, systemd, conntrack. |
| **Second Collector as a `host_metrics` DaemonSet (chosen)** | Measured ~44 MB cgroup (RSS ~200 MB is mostly the file-mapped binary) | The standard multi-node pattern. Uses `hostNetwork` with no listeners, so the shared OTLP endpoint is not exposed. |
| kubeletstats / kube-prometheus-stack | Highest | Covers pods and containers. kube-prometheus-stack duplicates the Prometheus and Grafana already deployed. |
| Grafana Alloy or Telegraf on the host | An extra agent | Only worth it to standardize on one of them. |

The scrape interval and the enabled scrapers matter more than the option you
pick. Keep the `process` scraper off, because per-process series dominate the
cost. Leave CPU per-core off; it is the default.

## Current design (2026-12-03)

```
otel-host-agent  DaemonSet · hostNetwork · /hostfs ro · no listeners
  host_metrics → memory_limiter → resource/host → transform/host → batch → otlp_grpc
        │  otel-collector.observability.svc:4317
        ▼
otel-collector   Deployment · pod network · ClusterIP · NetworkPolicy
  otlp → memory_limiter → batch → prometheus_remote_write → lab-prometheus
```

### How it got here (same day)

1. `host_metrics` was added to the shared Collector with a `/hostfs` mount.
   Everything worked except network, which showed the pod's `eth0`.
2. `hostNetwork` was added to the shared Collector, with listeners bound to
   `${env:POD_IP}` (the node IP, the tailnet address). Network worked, but
   OTLP 4317/4318 and health 13133 became unauthenticated to every tailnet
   peer. NetworkPolicy no longer applied, the exposure depended on the k3s
   `node-ip`, one Deployment covered one node only, and the Collector held
   host ports 4317, 4318, 13133 and 8888.
3. The roles were split into the agent above. The shared Collector went back
   to its original manifest. That fixed all of the step 2 smells for about
   45 MB more memory.

### Agent configuration choices

- `root_path: /hostfs`, read-only hostPath `/`, and
  `mountPropagation: HostToContainer`. UID 10001, read-only root
  filesystem, all capabilities dropped. Reading `/proc` and `/sys` and
  running `statfs` on the included mounts works as non-root.
- `hostNetwork: true` with `dnsPolicy: ClusterFirstWithHostNet`, so the
  agent can resolve the Collector Service from the host network namespace.
- **No listeners.** The agent has no receivers that listen, no
  `health_check`, and `service.telemetry.metrics.level: none` (otherwise it
  would bind 8888 on the host). Its health signal is fresh `lab-host`
  series, which the verifier checks. It has no readiness probe.
- `tolerations: [{operator: Exists}]` so it runs on every node, including
  tainted control-plane nodes.
- In contrib 0.166 the component names are `host_metrics` and `otlp_grpc`.
  The `hostmetrics` and `otlp` aliases still work but log deprecation
  warnings.
- A separate `resource/host` processor in the agent upserts
  `service.name=lab-host` and `service.instance.id=$NODE_NAME`. The shared
  Collector's remote-write exporter maps these to `job` and `instance`, and
  application OTLP data is untouched.
- `transform/host`: `replace_pattern(attributes["device"], "^/hostfs", "")`.
- Disk excludes `loop*`, `ram*`, `sr*`, `dm-*` and partitions.
  Filesystem includes only ext4, xfs, btrfs and vfat, and excludes kubelet,
  k3s, `/run`, `/snap`, `/proc`, `/sys` and `/dev` mounts. Network excludes
  `lo`, `veth*`, `flannel.*` and `docker0`. `cni0` carries pod traffic that
  also appears on the uplinks, so do not sum interfaces.
- Optional metrics enabled: `system.cpu.logical.count`,
  `system.memory.utilization` and `system.filesystem.utilization`.
- Rollout order on a migration: apply the Collector change first, then the
  agent. Two writers of the same `lab-host` series would interleave samples.

### Gotcha: network namespace

`/hostfs/proc/net` is a symlink to `self/net`. In the host's procfs, `self`
is the reading process, so a pod-network process gets its own namespace's
interfaces even with `root_path`. Only `hostNetwork` (or node_exporter on
the host) gives the host's view.

### Remaining hardening

In-cluster pods can still send any OTLP to the shared Collector, because the
NetworkPolicy allows all sources on 4317/4318. That is acceptable for a
single-tenant lab. Add `from` namespace selectors or receiver auth before
multi-tenant use.

## Prometheus names (remote write, suffixes on)

`system.cpu.time` → `system_cpu_time_seconds_total`; `system.memory.usage`
→ `system_memory_usage_bytes`; utilization metrics → `*_ratio`; load →
`system_cpu_load_average_1m`. Memory states are `used`, `free`, `buffered`,
`cached`, `slab_reclaimable` and `slab_unreclaimable`. `used` excludes cache
and buffers.

## Dashboard queries

Network panels use `rate(system_network_io_bytes_total[2m]) * 8` (bits per second), errors and drops per interface, and `system_network_connections{protocol="tcp"}` by state.


The dashboard has one `$instance` variable, from
`label_values(system_uptime_seconds{job="lab-host"}, instance)`. Main queries:

- CPU busy: `1 - sum(rate(system_cpu_time_seconds_total{state="idle"}[2m])) / sum(rate(system_cpu_time_seconds_total[2m]))`
- Load per core: `max(system_cpu_load_average_1m) / max(system_cpu_logical_count)`
- Memory used: `system_memory_utilization_ratio{state="used"}`
- Disk busy: `rate(system_disk_io_time_seconds_total[2m])`
- Swap activity: `rate(system_paging_operations_total{type="major"}[2m])`

Use a `[2m]` rate window, which covers four samples at 30s.

## Verifying and scripts

- `platform/observability/verify-host.sh` checks that the DaemonSet is
  rolled out and that six metric families (uptime, CPU, memory, filesystem,
  disk, network) are fresh. It also checks that the shared Collector is not
  hostNetwork and its NetworkPolicy exists, and, when run on a node, that no
  OTel port listens in the host network namespace.
- `platform/observability/apply.sh {collector|host-agent|grafana|all}`
  applies parts without starting the heartbeat. `deploy.sh` uses it.
- `platform/grafana/provisioned-dashboards.sh` lists the dashboards Grafana
  stored, with UID, panel count and source file. It reads a temporary copy
  of `grafana.db` read-only, because Grafana 13 keeps dashboards in the
  unified-storage `resource` table, not the legacy `dashboard` table. Use it
  when API credentials are not at hand.
