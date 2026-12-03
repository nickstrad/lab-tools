---
title: Tailscale Serve and Funnel on Linux
summary: Serve provides private tailnet HTTPS. Funnel provides public internet HTTPS to deliberately public endpoints.
tags: [tailscale, serve, funnel, https, linux]
updated: 2026-12-03
---

Use Serve for Grafana phone access. Keep its backend on loopback and require
Grafana login. Check both modes with `infra/tailscale/lab-access.sh status`.
Funnel requires a tailnet policy node attribute and makes its configured port
public. Each port has a single visibility mode.

- [Setup, verification, and removal](../writeups/tailscale-serve-funnel.md)
- [Repository helper](../../infra/tailscale/README.md)
