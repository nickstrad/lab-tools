# Lab metrics on k3s

The active path is **OpenTelemetry SDK → Collector → Prometheus remote write → Grafana**. Prometheus is the selected backend as of 2026-12-03. The earlier VictoriaMetrics design was never deployed and remains historical planning context.

## Deploy on a Linux box

Deploy [Grafana with SQLite](../../kb/writeups/grafana-k3s.md) first. On an amd64 Linux box with a ready k3s cluster, export the intended kubeconfig. From the repository root:

```bash
export KUBECONFIG="$HOME/.kube/lab-platform.yaml"
platform/observability/deploy.sh
platform/observability/verify.sh
```

The deploy script installs the checksum-pinned Helm binary and chart, configures Prometheus, applies the Collector and single-pod probe, and provisions the Grafana data source and dashboard. The Prometheus and Collector Services stay ClusterIP. The Collector OTLP ports accept in-cluster workloads. Restrict allowed workload namespaces before treating the cluster as multi-tenant. Grafana reaches Prometheus via its server-side data source proxy; browser clients use Grafana's existing private HTTPS route.

| Component | Location and wiring |
| --- | --- |
| Prometheus | `observability/lab-prometheus`, Service port 80; Collector writes to `http://lab-prometheus.observability.svc/api/v1/write`. |
| Collector | `observability/otel-collector`, OTLP HTTP `http://otel-collector.observability.svc:4318` or OTLP gRPC `otel-collector.observability.svc:4317`. Only the metrics pipeline is configured. |
| Heartbeat | `lab-probes/otel-heartbeat`, a single-pod Deployment emitting every 15 seconds by default. |
| Grafana | Data source UID `lab-prometheus`. Dashboard **Lab / Lab OTLP Heartbeat**, UID `lab-otel-heartbeat`. Open `/d/lab-otel-heartbeat/lab-otlp-heartbeat` on the Grafana HTTPS host. |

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

## Instrument your own loads

Use the same in-cluster Collector endpoint for your application's OTLP exporter. For OTLP/HTTP set `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.observability.svc:4318` and `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`. Use a stable service name and bounded metric label values. Keep request IDs, pod UIDs, and per-run UUIDs out of metric labels. For short batch loads, flush the SDK before the process exits. Use cumulative counters and histograms with the current remote-write pipeline. Check the actual metric names and labels in Grafana Explore before adding dashboard queries.

Prometheus stores data in a 15 GiB requested retained local-path volume with 30-day or 10 GB TSDB retention. Keep free node disk space for the WAL and compactions. The local-path request does not enforce a disk quota. The Collector's bounded queue is in memory. Treat heartbeat gaps after reboots, restarts, or backpressure as observable failures. Prometheus self-scrape and the heartbeat are the initial collection scope. Host and k3s resource exporters, alert delivery and application load instrumentation are follow-on work.

- [Prometheus write receiver](https://prometheus.io/docs/prometheus/latest/querying/api/#remote-write-receiver)
- [Collector remote-write exporter](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/exporter/prometheusremotewriteexporter)
