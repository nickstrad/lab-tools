---
title: Home lab platform on nickstradlab
summary: K3s is Ready; SDK to Collector to VictoriaMetrics is the planned observability path; Prometheus scripts remain an alternative.
tags: [k3s, opentelemetry, victoriametrics, prometheus, lab]
updated: 2026-12-03
---

# Home lab platform on nickstradlab

[Grafana with SQLite](grafana-k3s.md) was deployed on 2026-12-03.

Read-only check 2026-12-02 02:08:23 UTC: node nickstradlab Ready on k3s
v1.37.2+k3s1 with containerd 2.3.7-k3s1, API 100.70.66.48:6443, nick's
`~/.kube/lab-platform.yaml` mode 600. CoreDNS/local-path Running; default
StorageClass local-path has Delete reclaim policy. Observability namespace
and Collector/VictoriaMetrics/Prometheus are absent. The installation sudo
checkpoint is resolved; no installation rerun is needed for this plan update.

Nick's ruling selects OTel SDK → Collector → VictoriaMetrics, with Collector
the sole application ingestion/fan-out endpoint. Existing Prometheus scripts
remain unchanged as a kept alternative. This update is docs-only; no backend
was deployed or migrated. CSV evidence paths and project code are unchanged.

[Current live evidence](../../docs/evidence/otel-vm-live-inventory-2026-12-02.txt).
[Operations](../../runbooks/home-lab-platform.md).
[Plan](../../docs/home-lab-platform-plan.md).
[Recovery notes](../writeups/k3s-node-registration.md).
[Mission state](../../STATE.md).
