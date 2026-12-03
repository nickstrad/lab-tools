# `labexp` K3s Experiment Namespace Manifests

Offline-packaged, pinned Kubernetes manifests for running `labexp` `batch/v1` experiment Jobs on `nickstradlab` inside the isolated `lab-experiments` namespace.

## Resource & Security Budget

Aligned with [docs/home-lab-platform-plan.md](../../docs/home-lab-platform-plan.md) (6 physical cores / 12 logical CPUs, 12 GiB RAM):

| Control | Value | Rationale |
| --- | --- | --- |
| **Namespace** | `lab-experiments` | Dedicated isolation with `pod-security.kubernetes.io/enforce: restricted` (no privileged pods, non-root UID `10001`, `RuntimeDefault` seccomp, drop `ALL` capabilities). |
| **CPU Quota** | `requests.cpu: 2`, `limits.cpu: 2` | Caps aggregate background campaign CPU to 2 cores. |
| **Memory Quota** | `requests.memory: 2Gi`, `limits.memory: 2Gi` | Caps aggregate background campaign memory to 2 GiB so host/k3s, observability, and live apps keep headroom. |
| **Object & Scratch Caps** | `pods: 4`, `count/jobs.batch: 8`, `ephemeral-storage: 4Gi`, `persistentvolumeclaims: 1` | Prevents Job/pod or scratch-disk sprawl. |
| **Retained Evidence PVC** | `labexp-results` (`10Gi`, `lab-local-retain`, `ReadWriteOnce`) | Mounted at `/results` by `labexp` Jobs; uses `reclaimPolicy: Retain` (`WaitForFirstConsumer`) and is never deleted on Job cancellation. |
| **NetworkPolicy** | `lab-experiments-default` | Default-deny all ingress; egress restricted strictly to CoreDNS (`kube-system`, UDP/TCP `53`) and the shared OTel Collector (`observability/otel-collector`, TCP `4317` / `4318`). |

## Prerequisites

1. Ready k3s cluster with dedicated non-root kubeconfig (`~/.kube/lab-platform.yaml`).
2. `lab-local-retain` StorageClass already present (created by `platform/prometheus/prerequisites.yaml` using `rancher.io/local-path` with `reclaimPolicy: Retain`).
3. Shared OTel Collector running at `http://otel-collector.observability.svc:4318` (see [platform/observability/README.md](../observability/README.md)).

## Apply & Verify

Always use `K3S_CONFIG_FILE=/dev/null` with non-root `k3s kubectl` to avoid warnings reading root-owned k3s server configuration.

```bash
export KUBECONFIG="$HOME/.kube/lab-platform.yaml"
export K3S_CONFIG_FILE=/dev/null

# Client-side dry-run validation
platform/labexp/apply.sh --dry-run

# Idempotent apply
platform/labexp/apply.sh

# Read-only verification
k3s kubectl get ns lab-experiments --show-labels
k3s kubectl -n lab-experiments describe resourcequota lab-experiments-budget
k3s kubectl -n lab-experiments get limitrange,pvc,networkpolicy
```

## Operational Notes

- `labexp` Jobs always set `backoffLimit: 0`, explicit `activeDeadlineSeconds`, `ttlSecondsAfterFinished: 3600`, non-root hardened `securityContext`, and direct OTLP export (`OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.observability.svc:4318`, `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`).
- Local-path PVC requests (`10Gi`) do not enforce a hard filesystem quota on the node; keep aggregate retained evidence within 10 GiB and preserve at least 20 GiB free on the host root filesystem.
- Canceling a `labexp` run deletes only the owned `batch/v1` Job (`--cascade=background --ignore-not-found`) and never deletes `pvc/labexp-results`.
