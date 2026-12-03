---
title: Grafana with SQLite on nickstradlab k3s
summary: Grafana is running with a node-local SQLite PVC and a persistent loopback forward for private Tailscale access.
tags: [grafana, sqlite, k3s, tailscale]
updated: 2026-12-03
---

Grafana 13.2.1 is running in the `grafana` namespace. The PVC holds
`/var/lib/grafana/grafana.db`. The lingering systemd user unit
`grafana-port-forward.service` forwards `127.0.0.1:13000` to the
Grafana ClusterIP service. Local health, bootstrap login and the anonymous
access check passed. The Lab Prometheus data source and heartbeat dashboard are provisioned.
See [the metrics pipeline](observability-prometheus.md).

The phone URL is `https://nickstradlab.tail7037e9.ts.net/`. The Serve route
is active and tailnet-only. An HTTPS health check on nickstradlab returned
`database: ok`. From the lab-tools checkout, run
`platform/grafana/access.sh health` to repeat the checks.

[Install, first login, verification and backup](../writeups/grafana-k3s.md).
