---
title: K3s node missing immediately after installation
summary: The installer can reach the API before the node registers. Verify the node, then resume kubeconfig setup if needed.
tags: [k3s, kubernetes, troubleshooting, lab]
updated: 2026-12-02
---

# K3s node missing immediately after installation

The installer reported `nodes "nickstradlab" not found`. A later query with the
server kubeconfig showed the node as `Ready`. The installer checks `/readyz`
before looking up the named node, so the first lookup can happen before node
registration. An interrupted run can leave the regular user's kubeconfig absent.

[Recovery steps and Kubernetes commands](../writeups/k3s-node-registration.md).
