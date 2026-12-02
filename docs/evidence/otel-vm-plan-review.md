# Independent OTel / VictoriaMetrics plan review

Reviewer: fresh `/root/otel_review` agent, 2026-12-02 UTC.
Reviewed plan diff: `361712f..d88db32cc646b7ee7102141c817842d2e4868168`,
including `5015c15`, `59511d0` and the consistency repair `d88db32`.
**PASS for docs-only landing.** This review does not authorize deployment or
claim that the new telemetry path has been exercised.

The complete `home-lab-platform-otel-vm-ruling-2026-12-01.md` was read.
The shared plan, both app plan changes, runbook, README, STATE, repository KB
entry and recorded read-only cluster inventory were reviewed. No cluster
mutation, restart, application execution or source change was performed.

## Finding resolved

The initial common label allowlist named only generic platform dimensions,
while the application plans require additional bounded catalogue dimensions.
The repaired plan explicitly preserves Object Store node_id, Gateway bounded
tenant/component/reason, and histogram bucket boundaries. It retains the ban
on seeds, object keys, run UUIDs and unrestricted metadata labels. Dropping
these bounded dimensions could otherwise collapse unrelated metric series.

## Independent checks

- The diff contains documentation/evidence only. `git diff --exit-code
  361712f..HEAD -- infra platform` is empty: Prometheus scripts and manifests
  are preserved, not deprecated or removed. Application checkouts remain clean.
- `git diff --check` passed and changed Markdown local file targets resolve.
- Collector v0.166.0 upstream metadata names the exporter
  `prometheus_remote_write`, with `prometheusremotewrite` as deprecated alias.
  Its versioned README/config source supports the illustrated `http.endpoint`,
  TLS setting, translation strategy, resource allowlist and remote-write queue.
- VictoriaMetrics v1.157.0 source confirms default single-server port 8428 and
  `/api/v1/write` remote-write route. The plan distinguishes this protocol from
  operating a Prometheus server and from the optional VM native OTLP route.
- Application source confirms current custom OTLP/HTTP JSON encoders rather
  than SDK dependencies: Object Store cumulative sums/gauges; Gateway cumulative
  sums/histograms/gauges. Future SDK work is explicit, remains outside deterministic
  cores, and retains CSV evidence. Neither app is configured to target a backend.
- Limits sum to 2 CPU / 2048 MiB; requests sum to 550m / 1024 MiB. Observability
  storage totals 15 GiB and host allocation 55 GiB, leaving approximately 27 GiB
  against the recorded 82 GiB free. These are proposed envelopes, not measurements.
- VM time retention, partition cleanup and free-space write rejection are
  distinguished from hard byte quotas. Local-path PVC requests and Collector
  WAL settings are not presented as enforced disk caps. Initial bounded memory
  queue loss is explicit; durable campaign results remain independent.
- The timestamped live inventory supports Ready k3s v1.37.2+k3s1 with containerd
  2.3.7-k3s1, private API, nick-owned mode-600 kubeconfig, Running CoreDNS/local-path,
  default Delete storage class and no observability namespace/backend. Historical
  sudo notes are superseded without claiming restart/reboot verification.

Upstream source checks:
[Collector metadata](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.166.0/exporter/prometheusremotewriteexporter/metadata.yaml),
[Collector exporter configuration](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.166.0/exporter/prometheusremotewriteexporter/config.go),
[VictoriaMetrics ingestion routes](https://github.com/VictoriaMetrics/VictoriaMetrics/blob/v1.157.0/app/vminsert/main.go).

Implementation must still pin chart versions and image digests, render/validate
actual manifests, and prove SDK/OTLP → Collector → VM queries, label/temporality
parity, retention growth, outage behavior, private access and alerts. No such
runtime success is implied by this plan review. The subsequent concurrent-chunk
breakdown/shared-state protocol is outside this review's scope.
