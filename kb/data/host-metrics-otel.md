---
title: Host metrics through the OpenTelemetry Collector
summary: Linux node CPU, memory, load, disk, filesystem, swap and network metrics come from a per-node otel-host-agent DaemonSet (host_metrics, hostNetwork, no listening ports) that forwards OTLP to the shared Collector → Prometheus → Grafana. Covers options, cost, the network-namespace gotcha and why the agent is split out.
tags: [observability, otel, hostmetrics, host_metrics, hostNetwork, daemonset, prometheus, grafana, k3s, node-metrics]
updated: 2026-12-03
---

Host metrics come from `observability/otel-host-agent`
(`platform/observability/host-agent.yaml`). It is a contrib-Collector
DaemonSet with the `host_metrics` receiver, a read-only hostPath `/` →
`/hostfs` (`root_path: /hostfs`) and `hostNetwork`, scraping every 30s. It
**opens no ports** and sends OTLP gRPC to the shared `otel-collector`
Service, which stays on the pod network behind its NetworkPolicy. Series
carry `job="lab-host"` and `instance="<node>"`, about 100 per node. Each
Collector uses about 40–45 MB.

`hostNetwork` is required for host network stats: otherwise
`/hostfs/proc/net` resolves through `self` to the pod's network namespace.
Putting `hostNetwork` on the *shared* Collector was tried and reverted on
2026-12-03, because it exposed unauthenticated OTLP on the node IP and
bypassed the NetworkPolicy.

- Dashboard: `platform/observability/grafana/host.json` (UID `lab-host-metrics`).
- Apply one part: `platform/observability/apply.sh {collector|host-agent|grafana}`.
- Verify metrics and exposure: `platform/observability/verify-host.sh`.
- List loaded dashboards without credentials: `platform/grafana/provisioned-dashboards.sh`.

[Options compared, design history, metric names and gotchas](../writeups/host-metrics-otel.md).
