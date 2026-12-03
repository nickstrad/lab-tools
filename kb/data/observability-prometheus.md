---
title: Lab OpenTelemetry Collector and Prometheus
summary: The Go heartbeat emits OTLP metrics to the Collector every 15 seconds by default; Prometheus stores them and Grafana displays them.
tags: [observability, otel, prometheus, grafana, k3s]
updated: 2026-12-03
---

The selected path is OpenTelemetry SDK → shared Collector → Prometheus →
Grafana. The Collector serves in-cluster OTLP HTTP on port 4318 and gRPC on
4317. Prometheus receives remote write at
`http://lab-prometheus.observability.svc/api/v1/write`. The VictoriaMetrics
plan is superseded and there was no VictoriaMetrics data to migrate.

The single-pod Go Deployment `lab-probes/otel-heartbeat` sends
`lab_heartbeat=1` every 15 seconds by default. Change the cadence with
`platform/observability/heartbeat.sh interval 30s`. In Grafana, open **Lab / Lab OTLP Heartbeat** (UID
`lab-otel-heartbeat`). From the checkout, use
`platform/observability/verify.sh` to check fresh data from the Grafana pod.

[Deployment, endpoints, dashboard, and probe control](../../platform/observability/README.md).
