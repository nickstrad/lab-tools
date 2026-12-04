# Optional orientation

From the repository root, compare directory allocation with filesystem capacity:

```bash
du -sh -- systems-performance/lessons/00-orientation/01-host-inventory
df -h -- systems-performance/lessons/00-orientation/01-host-inventory
```

[du](../../../tools/index.md#du) totals allocated blocks in the lesson directory; [df](../../../tools/index.md#df) reports capacity of the whole filesystem. Neither proves physical device behavior in a VM.

Go tool idea: Given a PID, report its CPU placement, cgroup quota and throttled periods beside host CPU count. Do not equate missing evidence with zero. [Linux cgroup v2 CPU controller](https://docs.kernel.org/admin-guide/cgroup-v2.html#cpu).

Blog seed: The three CPU numbers to know before debugging a slow pod.
