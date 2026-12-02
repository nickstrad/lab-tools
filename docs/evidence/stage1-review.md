# Independent Stage 1 review

Reviewer: fresh `/root/review` agent, 2026-12-02 UTC.
Reviewed implementation: `a7a9f4f8f061bc44364348994c2450624b25ddf4`
(including original implementation `3744f82`). **PASS for landing and a controlled
installation attempt.** Live cluster behavior has not been tested by this review.

The full mission brief and design document were read. Scope: `infra/`,
`platform/prometheus/`, the operations runbook and README pointers. The prior
history merge is preserved. No root command, cluster mutation, service restart,
volume deletion or administrative network change was performed by the reviewer.

## Findings resolved before PASS

1. The initial verifier accepted arbitrary `KUBECONFIG` targets, allowing local
   service/listener checks to accompany a different cluster's API results.
   Both verifiers now require the current API endpoint to be exactly
   `https://100.70.66.48:6443` before API checks; deployment invokes the k3s
   verifier before applying resources.
2. K3s configuration drop-ins could override the private base configuration.
   Installation now refuses `config.yaml.d/*.yaml` and initially refuses an
   existing configuration directory or k3s-agent service, as well as existing
   cluster data/server service. Matching owned config/binary are required on rerun.
3. Prometheus verification formerly inspected the first arbitrary PVC in the
   namespace. It now checks `storage-volume-lab-prometheus-0` explicitly.

## Independent checks and evidence

- `shellcheck -x` (Ubuntu ShellCheck 0.11.0) and `bash -n` passed all five
  shell scripts. `git diff --check` passed.
- k3s/Helm preview commands passed. All three install/deploy commands reject
  extra arguments. A temporary mock `sudo` that always denies authentication
  produced installer exit 3 and the explicit pending root command; no real
  sudo was invoked for this test.
- Prometheus deployment preview fetched chart 31.0.1, verified its pinned
  SHA256 and rendered successfully with Helm v3.22.1. Independent YAML checks
  confirmed one StatefulSet replica, retained PVC on deletion/scale-down,
  retained local-path StorageClass, no host networking/host ports/Ingress,
  ClusterIP services only, and 15-second self-scrape configuration.
- Both rendered containers have CPU/memory requests and limits that fit the
  namespace quota. The chart renders no init container, so no unbudgeted
  init-chown container prevents quota admission.
- K3s installer download independently matched its recorded SHA256. The
  binary pin matched the upstream release checksum. The script checks the
  actual downloaded binary before installation; the reviewer did not install it.
- Inspected the pinned k3s server source: its generated kubeconfig uses the
  configured bind address. The install script additionally forces the dedicated
  user kubeconfig to the tailnet endpoint, mode 0600, without printing credentials.
- Prometheus verifier requires StatefulSet rollout and pod Ready, the exact
  Bound PVC, ClusterIP service, HTTP readiness and a successful vector API
  result for `up{job="prometheus"}` with value 1, through its own ephemeral
  localhost-only forwarder. It prints resolved image IDs and cleans up its process.

## Practical limits for Stage 2

This is static/render/refusal validation, not proof of a running cluster.
Stage 2 must establish node Ready, pod Ready, resolved images, actual Prometheus
query JSON and listener checks, then a safe service restart if sudo permits.
Public IPv6 makes the listener check important. Pod access to the tailnet-bound
API and the single-host host-gw network must be verified on the real cluster.
Do not interpret a successful Helm invocation or this review as that evidence.

Prometheus starts with self metrics only; OTel, application telemetry and alert
notification delivery remain planned work. The 15 GiB local-path PVC request
is not a filesystem quota; 30-day/10-GB retention leaves WAL/head/compaction
headroom but does not enforce a host-wide disk cap. These limits are correctly
stated in the runbook. No automatic destructive rollback/uninstall is provided.
A service restart does not demonstrate reboot recovery, which remains deferred
until separately authorized.
