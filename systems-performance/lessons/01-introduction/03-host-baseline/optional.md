# Optional — Understand the baseline better

## Account for CPU capacity

On the same host, run:

```bash
getconf _NPROCESSORS_ONLN
```

[Tool explanation](../../../tools/index.md#getconf). Divide the checksum workload's summed CPU seconds by its elapsed seconds, then divide again by online logical CPU count and multiply by 100. This estimates its average share of host CPU capacity, not its cgroup quota. The calculation assumes capacity stays stable and the host and workload share the same CPU accounting scope; a container or VM can expose different views.

## Check repeatability

Repeat the lesson unchanged once if the host is quiet enough. Compare the ordinary range of each column between the two baseline windows before comparing with workload windows. No required log file or upload.

**Go tool idea:** A small parser could read a finite vmstat capture, identify fields by their headers rather than fixed column positions, and report each phase's sample count, median CPU idle percentage and context-switch rate. Test against fixture rows containing repeated headers, missing fields and a failed workload. Keep timestamps and scope explicit; do not infer a bottleneck automatically.

**Blog seed:** "Why the host CPU graph missed my workload." Contrast the workload's CPU seconds with whole-host averages and explain why a proxy queue wait needs different evidence.
