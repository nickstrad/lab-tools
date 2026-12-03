---
title: labexp experiment runner on nickstradlab
summary: Where the scheduler runs, how to inspect campaign results, and how to verify the telemetry path.
tags: [labexp, experiments, k3s, prometheus, grafana]
updated: 2026-12-03
---

# labexp experiment runner

The labexp user service schedules repository experiments on nickstradlab. The CLI
and daemon share the SQLite database under `~/.local/share/labexp/`. Run
`labexp campaign list --json` to see which campaigns have completed.

[Service checks, evidence, and replay](../writeups/labexp.md)
