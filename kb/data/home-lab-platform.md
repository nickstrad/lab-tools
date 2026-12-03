---
title: Home lab platform on nickstradlab
summary: K3s runs Grafana, the OTel Collector, and Prometheus for lab metrics.
tags: [k3s, opentelemetry, victoriametrics, prometheus, lab]
updated: 2026-12-03
---

# Home lab platform on nickstradlab

[Grafana with SQLite](grafana-k3s.md) was deployed on 2026-12-03.

Prometheus replaced the planned VictoriaMetrics backend on 2026-12-03.
See [active observability wiring](observability-prometheus.md). The 2026-12-02
inventory below records the platform before Grafana and the metrics pipeline
were deployed.

[December 2 inventory](../../docs/evidence/otel-vm-live-inventory-2026-12-02.txt).
[Operations](../../runbooks/home-lab-platform.md).
[Plan](../../docs/home-lab-platform-plan.md).
[Recovery notes](../writeups/k3s-node-registration.md).
[Mission state](../../STATE.md).
