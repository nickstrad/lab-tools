---
title: Home lab platform on nickstradlab
summary: Reviewed k3s and Prometheus scripts; install awaits Nick's sudo password; project integration plans are in lab-tools.
tags: [k3s, prometheus, campaigns, lab]
updated: 2026-12-02
---

# Home lab platform on nickstradlab

Scripts live in `infra/k3s/`, `infra/install-helm.sh` and
`platform/prometheus/`. They pin versions, bind cluster access privately and
preserve existing volumes. Stage 1 passed independent review. Installation
stopped with exit 3 before changes because sudo needs Nick's password:
`sudo /home/nick/Software/lab-tools/infra/k3s/install.sh`.
No live cluster/Prometheus verification or restart proof exists yet.

[Operations and current evidence](../../runbooks/home-lab-platform.md).
[Cross-repository plan](../../docs/home-lab-platform-plan.md).
[Publication and exact resume state](../../STATE.md).
