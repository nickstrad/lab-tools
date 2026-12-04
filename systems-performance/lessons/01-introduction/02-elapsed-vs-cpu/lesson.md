# Chapter 1, lesson 2 — Elapsed versus CPU time

**Introduction | 5–10 minutes | mini-gateway.** The previous lesson mapped admission, connection leases and backend sockets. Waiting for a lease or response increases elapsed time even when CPU usage stays low.

**Predict:** Each run hashes 8 MiB of zero bytes. One sleeps for two seconds first. Which number should change most: elapsed, user CPU or system CPU?

**Tools introduced:** [time](../../../tools/index.md#time), [timeout](../../../tools/index.md#timeout), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [sleep](../../../tools/index.md#sleep), [/dev/zero](../../../tools/index.md#dev-zero). Optional: [mktemp](../../../tools/index.md#mktemp), [cat](../../../tools/index.md#cat).

From the root of lab-tools on Ubuntu:

```bash
bash systems-performance/lessons/01-introduction/02-elapsed-vs-cpu/run.sh
```

The script takes a fixed amount of input from /dev/zero, hashes it, adds a wait to one run, and gives each run an eight-second deadline. Compare digests first: they should match.

Elapsed is wall-clock duration; user CPU is time executing userspace instructions; system CPU is time the kernel spends on behalf of the timed processes. Expect roughly two more elapsed seconds, similar CPU time, and identical digests. Small differences are normal.

In mini-gateway, timing a client includes its own CPU but not the gateway or database CPU. Measure those separately over the same interval. Multithreaded CPU seconds can exceed elapsed seconds, so subtracting CPU from elapsed is not a general wait-time measurement.

AWS describes useful responses arriving within client deadlines in its [load-shedding engineering article](https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/).

Synthetic workload; no actual gateway measurement. No files or services remain. [Optional follow-up](optional.md).
