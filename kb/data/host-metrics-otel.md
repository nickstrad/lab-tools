---
title: Host metrics through the OpenTelemetry Collector
summary: How to collect a Linux node's CPU, memory, load, disk, filesystem, swap and network metrics through an OTel Collector into Prometheus and Grafana. Covers the options, their cost, the network-namespace limitation and the hostNetwork trade-off.
tags: [observability, otel, hostmetrics, prometheus, grafana, k3s, node-metrics]
updated: 2026-12-03
---

The lab collects host metrics with the `host_metrics` receiver in the
existing shared Collector (`platform/observability/collector.yaml`), so no
node_exporter or second agent runs. The Collector uses `hostNetwork` so
network stats are the host's. A read-only hostPath of `/` is mounted at
`/hostfs` with `root_path: /hostfs`, scraped every 30s. The series carry
`job="lab-host"` and `instance="<node>"`. This is the cheapest option because
it adds no process: about 100 series, and the Collector stays near 45 MB
of cgroup memory.

**Network.** Without `hostNetwork`, the network scraper reports the pod's
`eth0`, because `/hostfs/proc/net` resolves through `self` to the reader's
network namespace. The lab chose `hostNetwork` on the shared Collector. Its
listeners bind to `${env:POD_IP}` (the node InternalIP), not `0.0.0.0`, so
OTLP is unauthenticated to whoever can reach the node IP. NetworkPolicy no
longer applies. The cleaner long-term shape is a dedicated host agent; see
the writeup.

Dashboard: `platform/observability/grafana/host.json` (UID `lab-host-metrics`).
Verify: `platform/observability/verify-host.sh`.

[Options compared, resource ranking, metric names and gotchas](../writeups/host-metrics-otel.md).
