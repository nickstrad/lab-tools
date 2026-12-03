# Lab metrics on k3s

The active path is **OpenTelemetry SDK → Collector → Prometheus remote write → Grafana**. Prometheus is the selected backend as of 2026-12-03. The earlier VictoriaMetrics design was never deployed and remains historical planning context.

## Deploy on a Linux box

Deploy [Grafana with SQLite](../../kb/writeups/grafana-k3s.md) first. On an amd64 Linux box with a ready k3s cluster, export the intended kubeconfig. From the repository root:

```bash
export KUBECONFIG="$HOME/.kube/lab-platform.yaml"
platform/observability/deploy.sh
platform/observability/verify.sh
```

The deploy script installs the checksum-pinned Helm binary and chart, configures Prometheus, applies the Collector and single-pod probe, and provisions the Grafana data source and dashboard. The Prometheus and Collector Services stay ClusterIP. The Collector runs with `hostNetwork` for host network metrics, so its OTLP ports are also reachable, unauthenticated, from tailnet peers on the node address. See [Host metrics](#host-metrics). Add authentication or split out a host agent before treating the cluster or tailnet as multi-tenant. Grafana reaches Prometheus via its server-side data source proxy; browser clients use Grafana's existing private HTTPS route.

| Component | Location and wiring |
| --- | --- |
| Prometheus | `observability/lab-prometheus`, Service port 80; Collector writes to `http://lab-prometheus.observability.svc/api/v1/write`. |
| Collector | `observability/otel-collector`, OTLP HTTP `http://otel-collector.observability.svc:4318` or OTLP gRPC `otel-collector.observability.svc:4317`. Only the metrics pipeline is configured. |
| Heartbeat | `lab-probes/otel-heartbeat`, a single-pod Deployment emitting every 15 seconds by default. |
| Host metrics | The Collector's `host_metrics` receiver reads the node's `/proc`, `/sys` and mounts through a read-only hostPath at `/hostfs` every 30 seconds. Series carry `job="lab-host"` and `instance="<node name>"`. |
| Grafana | Data source UID `lab-prometheus`. Dashboards **Lab / Lab OTLP Heartbeat** (UID `lab-otel-heartbeat`, `/d/lab-otel-heartbeat/lab-otlp-heartbeat`) and **Lab / Lab Host Metrics** (UID `lab-host-metrics`, `/d/lab-host-metrics/lab-host-metrics`) on the Grafana HTTPS host. |

The Go server emits `lab.heartbeat=1` on startup and at each configured interval.
Prometheus receives it as `lab_heartbeat{job="lab-heartbeat"}`. The pod builds
from source and pinned module checksums mounted from a ConfigMap, and caches
Go artifacts on a node-local PVC. The first build needs registry and Go module
proxy access. Readiness requires a recent successful OTLP export. The verifier
queries fresh samples **from the Grafana pod**, so it exercises the network
access Grafana needs. On upgrades from the original CronJob deployment, the
deploy script removes the old CronJob and its dependent Jobs after the
replacement Deployment reports Ready.

Use the helper from the repo root to change the running cadence or stop the
probe. Duration examples are `15s`, `30s`, and `1m`. Set
`HEARTBEAT_INTERVAL` in [the manifest](heartbeat/deployment.yaml) for a lasting
default across deployments. Increase the dashboard's three-minute window if
you configure intervals of three minutes or more.

```bash
platform/observability/heartbeat.sh status
platform/observability/heartbeat.sh interval 30s
platform/observability/heartbeat.sh stop
platform/observability/heartbeat.sh start
```

Stopping the probe scales it to zero. Prometheus keeps historical samples
according to its retention policy. Expect the dashboard to show **Missing**
when the three-minute freshness window expires. Start the probe before
running `platform/observability/verify.sh` for fresh test data.

## Host metrics

The shared Collector also collects host metrics, so no node_exporter or
second agent runs. The `metrics/host` pipeline runs `host_metrics` →
`memory_limiter` → `resource/host` → `transform/host` → `batch` → remote write.
`resource/host` sets `service.name=lab-host` and `service.instance.id` from
the downward-API `NODE_NAME`. Prometheus turns these into `job="lab-host"`
and `instance="<node>"`. `transform/host` strips the `/hostfs` prefix from
filesystem device labels.

| Scraper | Prometheus metrics |
| --- | --- |
| cpu | `system_cpu_time_seconds_total{state}` (aggregate, not per core), `system_cpu_logical_count` |
| load | `system_cpu_load_average_{1m,5m,15m}` |
| memory | `system_memory_usage_bytes{state}`, `system_memory_utilization_ratio{state}` |
| disk | `system_disk_{io_bytes,operations,io_time_seconds,operation_time_seconds,merged}_total{device,direction}` for whole disks only. Loop, dm-* and partition devices are excluded. |
| filesystem | `system_filesystem_{usage_bytes,utilization_ratio,inodes_usage}{device,mountpoint,type}` for ext4, xfs, btrfs and vfat. Kubelet, k3s, /run and /snap mounts are excluded. |
| paging | `system_paging_{usage_bytes,operations_total,faults_total}` |
| system | `system_uptime_seconds` |
| network | `system_network_{io_bytes,packets,errors,dropped}_total{device,direction}`, `system_network_connections{protocol,state}` |

That is about 100 active series per host. The process scraper stays off
because per-process series are the expensive part. Measured on nickstradlab
on 2026-12-03 after the change, the Collector cgroup used about 45 MB and
about 0.2% CPU. Process RSS reads about 210 MB, but most of that is the
memory-mapped contrib binary, which is file-backed and reclaimable.

Host network metrics **are collected** because the Collector runs with
`hostNetwork: true` (since 2026-12-03). Without it, `/hostfs/proc/net`
resolves through `self` to the pod's network namespace, so the scraper would
report the pod's `eth0`. Interfaces `lo`, `veth*`, `flannel.*` and
`docker0` are excluded. `enp2s0`, `tailscale0` and `cni0` remain.
`system_network_connections{protocol,state}` reflects the host.

**Network exposure.** With `hostNetwork`, every listener binds to
`${env:POD_IP}`, which is the node InternalIP, instead of `0.0.0.0`. On
nickstradlab that is the tailnet address `100.70.66.48`, pinned by `node-ip`
in [the k3s config](../../infra/k3s/config.yaml). OTLP gRPC 4317, OTLP HTTP
4318 and health 13133 are therefore reachable, **unauthenticated**, from
tailnet peers. They are not reachable from the LAN (`192.168.1.245`). The
Collector's own telemetry listens on `127.0.0.1:8888`. Kubernetes
NetworkPolicy does not apply to hostNetwork pods, so the old
`otel-metrics-ingress` policy was removed. In-cluster clients still use the
`otel-collector` Service, whose endpoint is now the node IP. Rollouts stay
`Recreate`, because two pods cannot hold the same host ports.

The pod still runs as non-root UID 10001 with all capabilities dropped. The
host root is mounted read-only with `HostToContainer` propagation. On a
multi-node cluster, the single Deployment covers only the node it is
scheduled on. Move the `host_metrics` receiver to a DaemonSet that forwards
OTLP to this Collector at that point.

```bash
platform/observability/verify-host.sh
```

The verifier queries Prometheus from the Grafana pod. It fails unless the
uptime, CPU, memory, filesystem, disk and network metric families for
`job="lab-host"` are all fresh.

## Instrument your own loads

Use the same in-cluster Collector endpoint for your application's OTLP exporter. For OTLP/HTTP set `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.observability.svc:4318` and `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`. Use a stable service name and bounded metric label values. Keep request IDs, pod UIDs, and per-run UUIDs out of metric labels. For short batch loads, flush the SDK before the process exits. Use cumulative counters and histograms with the current remote-write pipeline. Check the actual metric names and labels in Grafana Explore before adding dashboard queries.

Prometheus stores data in a 15 GiB requested retained local-path volume with 30-day or 10 GB TSDB retention. Keep free node disk space for the WAL and compactions. The local-path request does not enforce a disk quota. The Collector's bounded queue is in memory. Treat heartbeat gaps after reboots, restarts, or backpressure as observable failures. Prometheus self-scrape, the heartbeat and host metrics (including host network) are the current collection scope. k3s pod resource metrics, alert delivery and application load instrumentation are follow-on work.

- [Prometheus write receiver](https://prometheus.io/docs/prometheus/latest/querying/api/#remote-write-receiver)
- [Collector remote-write exporter](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/prometheusremotewriteexporter)
