# Chapter 1, lesson 6 — Repeat the baseline

**Introduction | 5–8 minutes | mini-gateway.** You have measured host activity, operation outcomes and stage durations. Before changing a system, establish how much the same measurement varies when you change nothing.

**Predict:** If you repeat the identical 8 MiB checksum three times, will its elapsed time be exactly the same each time, and will the deliberate two-second wait stand out from that variation?

**Tools introduced:** No new executable. New use of [Bash script-relative paths and repetition](../../../tools/index.md#bash) and [time for repeated measurements](../../../tools/index.md#time). Reused: [timeout](../../../tools/index.md#timeout), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [sleep](../../../tools/index.md#sleep), [/dev/zero](../../../tools/index.md#dev-zero). Optional: [vmstat](../../../tools/index.md#vmstat), [getconf](../../../tools/index.md#getconf).

## 1. Repeat an unchanged workload

On your Ubuntu host, from the root of lab-tools:

```bash
bash systems-performance/lessons/01-introduction/06-repeat-the-baseline/run.sh
```

Today's [runner](run.sh) directly calls [lesson 2's existing script](../02-elapsed-vs-cpu/run.sh) three times, rather than copying or reimplementing the workload. The original command remains valid. The wrapper finds that script relative to its own location, labels each trial and stops on any failed trial. No new dependencies, database, running gateway, root access or network connection are needed. The original runner checks prerequisites, uses `head -c 8388608 /dev/zero` for a fixed 8 MiB input, and computes its SHA-256 digest. In every trial it tests delay=0 and then delay=2; each command has an eight-second timeout.

GNU `/usr/bin/time -f` formats elapsed, user and system CPU seconds plus exit status. If unavailable, the original script uses Bash's built-in `time`, with three decimal places and command-status checks. The wrapper combines standard output and error with `2>&1` so that timing lines stay with their trial. Expect about six seconds of intentional sleep and a small amount of work, with at most 48 MiB of generated data processed sequentially.

## 2. Compare the same condition across trials

First confirm all six digest strings match. Every operation must succeed; a missing row, timeout, wrong digest or nonzero exit invalidates the comparison. Then compare the three elapsed values **within each delay condition**.

Actual smoke-test measurements from a separate Linux environment (not your lab):

| Trial | Delay 0, elapsed s | Delay 2, elapsed s | Paired difference s |
| --- | ---: | ---: | ---: |
| 1 | 0.02 | 2.02 | 2.00 |
| 2 | 0.01 | 2.02 | 2.01 |
| 3 | 0.01 | 2.01 | 2.00 |

For the unchanged baseline, the median (middle sorted value) is 0.01 s and the observed range is 0.01–0.02 s. For the delayed condition, the median is 2.02 s and the range is 2.01–2.02 s. The paired differences are about two seconds. Add user and system CPU seconds within each row: they remain small because sleeping consumes little CPU.

The answer to the prediction: identical input and code do not guarantee identical elapsed time. Scheduling, background work, CPU frequency, startup and measurement resolution can vary. The added wait is large relative to the observed baseline range. A 0.01-second change, however, would be difficult to interpret from these three short samples alone. If your printed values match exactly, the timer may be rounding away smaller differences. GNU time's two-decimal output is especially coarse for tiny operations.

Three observations and a range are a teaching aid, not a confidence interval or a significance test. The fixed zero-then-two order can introduce order effects. In later chapters, alternate A/B order, increase the number of observations within an explicit budget and control the workload and environment.

## 3. Apply the result to mini-gateway

Suppose a pool change reduces a query's reported latency from 12 ms to 10 ms in one run. Before claiming an improvement, repeat the same query, at the same concurrency, using the same gateway/database revisions, connection reuse policy and timing boundary. Count successful responses, not merely attempts. If unchanged trials vary by several milliseconds, a single 2 ms improvement is inconclusive.

Your next experiment could compare the same baseline across two ordinary host-activity windows (see [lesson 3](../03-host-baseline/lesson.md)), while measuring the actual gateway lease-wait and backend-response stages separately. Host activity might help explain variation, but correlation alone is not causation.

The Go project's [benchstat documentation](https://golang.org/x/perf/cmd/benchstat) recommends repeated benchmark samples and interleaved before/after measurements to address noise. It describes statistical comparisons based on medians and confidence intervals. Today we use simple ranges only, without installing that tool.

**Cleanup:** No files, listeners or services are created. All child commands are finite; the original runner applies a timeout to each checksum condition. If interrupted, allow the bounded child to finish. Do not stop unrelated processes.

[Optional follow-up and Chapter 2 choices](optional.md)
