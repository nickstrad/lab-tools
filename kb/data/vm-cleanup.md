---
title: Docker cleanup on lab VMs and the cleanup.keep=true label
summary: vm-cleanup/cleanup.sh prunes Docker build cache (>96h unused), dangling images and unreferenced images older than 7 days, and clears the Go build cache. The vm-1 disk guard runs it at 93%. Docker items labeled cleanup.keep=true are never removed; unlabeled means prunable. Prefer rebuildable artifacts over precious local Docker state.
tags: [docker, disk, cleanup, vm-1, labels, operations]
updated: 2026-12-25
---

# Docker cleanup and the `cleanup.keep=true` label

[`vm-cleanup/cleanup.sh`](../../vm-cleanup/cleanup.sh) removes Docker items
based on runtime evidence:
- build cache unused for more than 96 hours;
- dangling images;
- images that no container references and that are older than 7 days;
- volumes only when a flag asks for them.

It also clears the Go build cache. It runs as a dry-run unless you pass
`--apply`. On vm-1, `/root/bin/disk-guard.sh` runs an installed copy when the
root disk reaches 93%.

Label anything that must survive with `cleanup.keep=true` when you create it.
That works for images, volumes and containers; a labeled container also protects
its image and volumes. Build cache cannot be labeled. Err toward remaking:
prefer artifacts that rebuild from a committed Dockerfile or compose file, or
that can be re-pulled.

Full rule, CLI and compose snippets, and guarantees:
[vm-cleanup/PROTOCOL.md](../../vm-cleanup/PROTOCOL.md). Operating loop:
[vm-cleanup/SKILL.md](../../vm-cleanup/SKILL.md).
