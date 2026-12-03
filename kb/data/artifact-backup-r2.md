---
title: GitHub artifact backups to R2 on nickstradlab
summary: Poll GitHub Releases, keep deployable artifacts in R2, and view run results in Grafana.
tags: [artifact-backup, r2, github, linux, grafana, nickstradlab]
updated: 2026-12-03
---

The `lab-tools/artifact-backup` Go CLI polls published GitHub Release assets
and copies new files to a named rclone destination. R2 is the lab default.
On nickstradlab `lab-secrets` injects the R2 S3 key pair from Infisical
`prod:/shared`. The smoke file uploaded to `lab-artifacts/artifacts/v1`
and restored byte-for-byte. Prometheus recorded the smoke runs. The
Artifact Backups dashboard is provisioned under **Lab** in Grafana.
The daily systemd user timer is enabled. A service run using Infisical
Universal Auth succeeded.

See the [Linux setup, metrics and restore procedure](../writeups/artifact-backup-r2.md).
