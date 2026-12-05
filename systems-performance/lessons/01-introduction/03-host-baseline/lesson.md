# Chapter 1, lesson 3 — Host baseline

**Introduction | 5–8 minutes | mini-gateway.** In lesson 2, you measured the CPU time of a checksum separately from its elapsed time. Now add the host's perspective: do machine-wide counters visibly change while one small workload runs?

**Predict:** If one process does a little hashing every second on a multicore host, will CPU idle time drop dramatically, or might the workload be nearly invisible in the host's average?

**Tools introduced:** [vmstat](../../../tools/index.md#vmstat) and [/dev/null](../../../tools/index.md#dev-null). Reused: [Bash](../../../tools/index.md#bash) (background sampler and wait), [time](../../../tools/index.md#time), [timeout](../../../tools/index.md#timeout), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [sleep](../../../tools/index.md#sleep), [/dev/zero](../../../tools/index.md#dev-zero). Optional: [getconf](../../../tools/index.md#getconf).

## 1. Capture two short windows

From the root of your lab-tools checkout on the Ubuntu host (not inside a pod):

```bash
bash systems-performance/lessons/01-introduction/03-host-baseline/run.sh
```

The script checks the tools before doing any work. No sudo, installation, running gateway or database is required. If a prerequisite or option is unavailable, stop; do not modify the host to force the experiment.

It runs two phases:

- **Baseline:** sample ordinary host activity for 15 seconds while the experiment itself sleeps. Your existing services continue running.
- **Checksum:** take the same 15 one-second samples while the script repeats the previous lesson's 8 MiB checksum 15 times, pausing a second after each. It hashes at most 120 MiB of generated zero bytes in total. The workload has a 20-second deadline and a further two-second kill grace period.

The sampler command is `vmstat -y -w 1 15`: `-y` skips the initial since-boot averages, `-w` keeps columns wide, `1` sets the interval in seconds and `15` bounds the sample count. Bash's `time` separately reports CPU seconds for each phase's workload, including its child commands but not the background sampler. The checksum phase may extend slightly beyond the host sampling window. Timing lines may appear before the final sample. Do not treat this as perfectly synchronized accounting.

## 2. Read the numbers in context

Start with these columns, not every metric on screen:

| Column | What it means | What to compare |
| --- | --- | --- |
| `r` | Runnable tasks, including those executing or waiting to execute | Repeated rises relative to CPU capacity |
| `us`, `sy`, `id` | Host-wide CPU percentages: user, kernel, idle | Typical values across both windows, not only the peak |
| `cs` | Context switches per second across the visible system | Changes in task scheduling activity |
| `b`, `wa` | Tasks blocked for I/O; CPU time classified as I/O wait | Signs worth investigating, not proof of disk saturation |

Then compare `workload_user_s + workload_system_s` in the timing lines. These are CPU seconds, not percentages. They describe only the controlled workload and its helpers, not mini-gateway or the entire host.

An illustrative result is 0.02 CPU seconds at baseline versus 0.35 CPU seconds during 15.2 elapsed seconds of checksumming. That is roughly 2.3% of one CPU on average. On a 12-logical-CPU host, it is only about 0.19% of total capacity if all 12 CPUs are online for the interval. Whole-number vmstat percentages may hide it. The values are examples, not measurements of your host.

Find the largest consistent change in the columns you inspected. Context switches may increase even if `id` remains near 100%; each pipeline creates work and passes bytes between processes. Other host activity can also move those counters. If nothing clearly separates the windows, that is a valid observation: the experiment is intentionally small, the sampling window is short, and background work can mask the signal. Avoid increasing load merely to force a visible result.

## 3. Apply the result to mini-gateway

A high client latency with mostly idle host CPU is compatible with time spent waiting for a backend lease, a socket response, or a constrained pod's CPU quota. Host measurements narrow the investigation but cannot identify the exact request phase. Next, measure the request boundary and count successful operations; later we will investigate individual processes and cgroups.

Netflix's [Linux Performance Analysis in 60,000 Milliseconds](https://netflixtechblog.com/linux-performance-analysis-in-60-000-milliseconds-accc10403c55) uses short host-level observations as an initial triage step before looking at finer-grained resource and process evidence. See also the [vmstat manual](https://man7.org/linux/man-pages/man8/vmstat.8.html).

**Cleanup:** The sampler terminates after its sample count. The workload is finite and deadline-bounded; no files, listeners or services are created. If interrupted, stop and allow the bounded processes to finish. Do not terminate unrelated processes.

[Optional follow-up](optional.md)
