# Orientation — Which machine are you measuring?

**5 minutes.** Before investigating a service, distinguish host resource totals from what its process can use.

**Think about this:** Can a pod be out of CPU time while the host has idle CPUs?

**Tools introduced:** [Bash](../../../tools/index.md#bash), [uname](../../../tools/index.md#uname), [getconf](../../../tools/index.md#getconf), [awk](../../../tools/index.md#awk), [procfs](../../../tools/index.md#procfs). Optional: [du](../../../tools/index.md#du) and [df](../../../tools/index.md#df).

On the Ubuntu host, from the root of lab-tools:

```bash
bash systems-performance/lessons/00-orientation/01-host-inventory/run.sh
```

Read the running kernel name/release from `uname -sr`. Compare the online logical CPUs with the allowed CPU list from procfs. An example list of 0-3 means this process can run on four logical CPUs; a quota can restrict its CPU time separately.

Compare MemTotal with MemAvailable. The latter estimates memory available for new work without swapping; some cache is reclaimable.

A slow mini-gateway pod can hit its cgroup CPU quota even while host CPUs are idle. Later, inspect its throttling counters during the slow interval. Netflix's [first-minute Linux investigation](https://netflixtechblog.com/linux-performance-analysis-in-60-000-milliseconds-accc10403c55) starts with a host overview before narrowing the scope.

Read-only; no cleanup. [Optional follow-up](optional.md).
