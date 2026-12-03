# Lab metrics on k3s

The active path is **OpenTelemetry SDK → Collector → Prometheus remote write → Grafana**. Prometheus is the selected backend as of 2026-12-03. The earlier VictoriaMetrics design was never deployed and remains historical planning context.

## Deploy on a Linux box

Deploy [Grafana with SQLite](../../kb/writeups/grafana-k3s.md) first. On an amd64 Linux box with a ready k3s cluster, export the intended kubeconfig. From the repository root:

```bash
export KUBECONFIG="$HOME/.kube/lab-platform.yaml"
platform/observability/deploy.sh
platform/observability/verify.sh
```

The deploy script installs the checksum-pinned Helm binary and chart, configures Prometheus, applies the Collector, host agent and single-pod probe, and provisions the Grafana data source and dashboard. The Prometheus and Collector Services stay ClusterIP. The Collector OTLP ports accept in-cluster workloads only, and no OTel port listens on host addresses. Restrict allowed workload namespaces before treating the cluster as multi-tenant. Grafana reaches Prometheus via its server-side data source proxy; browser clients use Grafana's existing private HTTPS route.

| Component | Location and wiring |
| --- | --- |
| Prometheus | `observability/lab-prometheus`, Service port 80; Collector writes to `http://lab-prometheus.observability.svc/api/v1/write`. |
| Collector | `observability/otel-collector`, OTLP HTTP `http://otel-collector.observability.svc:4318` or OTLP gRPC `otel-collector.observability.svc:4317`. Only the metrics pipeline is configured. |
| Heartbeat | `lab-probes/otel-heartbeat`, a single-pod Deployment emitting every 15 seconds by default. |
| Host metrics | `observability/otel-host-agent` DaemonSet. It reads the node through a read-only `/hostfs` hostPath and the host network namespace every 30 seconds, opens no ports, and sends OTLP to the Collector. Series carry `job="lab-host"` and `instance="<node name>"`. |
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

Host metrics come from a dedicated per-node agent, kept separate from the
shared Collector:

```
otel-host-agent (DaemonSet, hostNetwork, /hostfs, no listening ports)
  └─ OTLP gRPC ─▶ otel-collector Service (pod network, NetworkPolicy)
                    └─ remote write ─▶ lab-prometheus ─▶ Grafana
```

[`host-agent.yaml`](host-agent.yaml) runs the contrib Collector as a
DaemonSet. Its pipeline is `host_metrics` → `memory_limiter` → `resource/host`
→ `transform/host` → `batch` → `otlp_grpc` to
`otel-collector.observability.svc:4317`. `resource/host` sets
`service.name=lab-host` and `service.instance.id` from the downward-API
`NODE_NAME`, which Prometheus turns into `job="lab-host"` and
`instance="<node>"`. `transform/host` strips the `/hostfs` prefix from
filesystem device labels.

The agent needs `hostNetwork`. Without it, `/hostfs/proc/net` resolves
through `self` to the pod's network namespace and the network scraper
reports the pod's `eth0`. It **binds no ports**: there are no receivers that
listen, no health_check extension, and internal telemetry is set to
`level: none`, so nothing opens on host addresses. It runs as UID 10001 with
a read-only root filesystem, no capabilities, and the host `/` mounted
read-only. It tolerates every taint, so it runs on every node.

| Scraper | Prometheus metrics |
| --- | --- |
| cpu | `system_cpu_time_seconds_total{state}` (aggregate, not per core), `system_cpu_logical_count` |
| load | `system_cpu_load_average_{1m,5m,15m}` |
| memory | `system_memory_usage_bytes{state}`, `system_memory_utilization_ratio{state}` |
| disk | `system_disk_{io_bytes,operations,io_time_seconds,operation_time_seconds,merged}_total{device,direction}` for whole disks only. Loop, dm-* and partition devices are excluded. |
| filesystem | `system_filesystem_{usage_bytes,utilization_ratio,inodes_usage}{device,mountpoint,type}` for ext4, xfs, btrfs and vfat. Kubelet, k3s, /run and /snap mounts are excluded. |
| paging | `system_paging_{usage_bytes,operations_total,faults_total}` |
| system | `system_uptime_seconds` |
| network | `system_network_{io_bytes,packets,errors,dropped}_total{device,direction}` and `system_network_connections{protocol,state}`. `lo`, `veth*`, `flannel.*` and `docker0` are excluded. |

That is about 100 series per node. The process scraper stays off. Measured
on nickstradlab on 2026-12-03, the agent's cgroup used about 44 MB and the
shared Collector about 41 MB, each at about 0.2% CPU.

The shared Collector stays on the pod network with ClusterIP, `0.0.0.0`
binds and the `otel-metrics-ingress` NetworkPolicy. A 2026-12-03
intermediate step ran host metrics inside it with `hostNetwork`. That exposed
unauthenticated OTLP on the node IP and bypassed the NetworkPolicy, and it
was replaced by this split the same day.

```bash
platform/observability/apply.sh host-agent   # apply or update the agent only
platform/observability/verify-host.sh
```

The verifier checks four things. The DaemonSet is rolled out. Six core
`job="lab-host"` metric families are fresh, queried from the Grafana pod.
The shared Collector is not hostNetwork and its NetworkPolicy exists. When
run on a node, no OTel port (4317, 4318, 13133, 8888, 55679, 1777) listens
in the host network namespace.

## Applying parts without the heartbeat

`deploy.sh` does everything and starts the heartbeat. To change one part:

```bash
platform/observability/apply.sh collector    # shared Collector
platform/observability/apply.sh host-agent   # host metrics DaemonSet
platform/observability/apply.sh grafana      # data source and dashboards
```

`apply.sh grafana` builds the `lab-observability` ConfigMap from
`grafana/datasource.yaml`, `grafana/provider.yaml` and the listed dashboard
JSON files. Every dashboard must also be mounted in
`grafana/deployment-patch.yaml`. To list what Grafana actually loaded
without API credentials, run `platform/grafana/provisioned-dashboards.sh`.

## Lab experiment dashboards

The Lab folder contains **Lab / Experiments Overview** and
**Lab / Experiment Detail & Soak**. The overview tracks scheduler activity
and experiment status. Use the Repo and Experiment filters on the detail
dashboard to compare run latency, memory, and seed throughput with host
utilization. Scheduler panels populate when the daemon exports metrics.

To verify that a completed experiment reached Prometheus from Grafana's
network, query the latest run timestamp for its repo and experiment:

```bash
K3S_CONFIG_FILE=/dev/null KUBECONFIG="$HOME/.kube/lab-platform.yaml" \
  k3s kubectl -n grafana exec deployment/grafana -- wget -qO- \
  'http://lab-prometheus.observability.svc/api/v1/query?query=labexp_experiment_last_run_timestamp_seconds'
```

## Instrument your own loads

Use the same in-cluster Collector endpoint for your application's OTLP exporter. For OTLP/HTTP set `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.observability.svc:4318` and `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`. Use a stable service name and bounded metric label values. Keep request IDs, pod UIDs, and per-run UUIDs out of metric labels. For short batch loads, flush the SDK before the process exits. Use cumulative counters and histograms with the current remote-write pipeline. Check the actual metric names and labels in Grafana Explore before adding dashboard queries.

Prometheus stores data in a 15 GiB requested retained local-path volume with 30-day or 10 GB TSDB retention. Keep free node disk space for the WAL and compactions. The local-path request does not enforce a disk quota. The Collector's bounded queue is in memory. Treat heartbeat gaps after reboots, restarts, or backpressure as observable failures. Prometheus self-scrape, the heartbeat and host metrics (including host network) are the current collection scope. k3s pod resource metrics, alert delivery and application load instrumentation are follow-on work.

- [Prometheus write receiver](https://prometheus.io/docs/prometheus/latest/querying/api/#remote-write-receiver)
- [Collector remote-write exporter](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/prometheusremotewriteexporter)
