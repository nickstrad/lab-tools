# Chapter 2, lesson 1 — Test a hypothesis

**Methodologies | 5–8 minutes | mini-gateway (provisional).** Chapter 1 showed that equal request durations can hide different waiting stages, and repeated measurements can vary. Now use a specific competing explanation to decide what to measure before changing anything.

**Predict:** A synthetic query takes about 0.8 seconds. If lease acquisition is the dominant delay rather than the backend response, what should happen to the total and both stage durations when only the lease wait is shortened by 0.5 seconds?

**Tools introduced:** No new executable. New use of [Bash source and local functions](../../../tools/index.md#bash) and the shared [request fixture](../../../tools/index.md#request-fixture). Reused [time](../../../tools/index.md#time), [timeout](../../../tools/index.md#timeout), [sleep](../../../tools/index.md#sleep), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [/dev/zero](../../../tools/index.md#dev-zero), [/dev/null](../../../tools/index.md#dev-null).

## 1. State the test before running it

- Hypothesis H1: Most baseline latency is spent waiting for a lease. The baseline lease span should exceed the backend span, and removing 0.5 seconds of lease wait should reduce total time by about 0.5 seconds without substantially changing the backend span.
- Alternative H2: The backend response dominates baseline latency. The baseline backend span would then exceed the lease span; a shorter lease wait could still improve total time, so improvement alone would not distinguish the two explanations.
- Controls: identical 8 MiB checksum, backend delay, deadline, sequential execution, and same timing boundaries. Repeat the baseline after the intervention.

From the root of lab-tools on Ubuntu:

```bash
bash systems-performance/lessons/02-methodologies/01-test-a-hypothesis/run.sh
```

The [runner](run.sh) sources [shared/request-fixture.sh](../../../shared/request-fixture.sh), extracted from [Chapter 1 lesson 5](../../01-introduction/05-counters-profiles-traces/lesson.md) rather than duplicating its implementation. That lesson's original invocation still works. Bash's `source` loads function definitions into the current shell; the helper does no work until called. The prerequisite function checks the existing commands and deadline support. No installation, database, running gateway or telemetry access is required.

The three requests run sequentially (A/B/A). The helper times each stage and the entire local request. It supplies exactly 8 MiB from /dev/zero via `head -c 8388608` and calculates the same digest. `timeout -k 1s 8s` requests termination at eight seconds and forced termination one second later if necessary. Bash `TIMEFORMAT` labels elapsed seconds to three decimal places. The fixture uses sleeps to represent lease and response delays; the backend span also contains the checksum. It does not implement a real pool or database.

## 2. Compare the predictions to the observations

Actual smoke-test values from a separate Linux environment (seconds, not your lab):

| Case | Lease | Backend | Total | Successful |
| --- | ---: | ---: | ---: | ---: |
| A baseline | 0.602 | 0.225 | 0.832 | 1/1 |
| B shorter lease | 0.103 | 0.219 | 0.328 | 1/1 |
| A repeat | 0.602 | 0.216 | 0.822 | 1/1 |

First confirm the three digests match and each case reports started=1 and success=1 at completion. A failed or incomplete case invalidates the comparison.

The baseline lease span is much larger than the backend span. B lowers lease time by about half a second, while backend time stays around 0.22 seconds. The total falls by 0.504 seconds versus the first baseline; the repeat baseline differs from the first by only 0.010 seconds. This supports H1 and contradicts H2's prediction of a backend-dominated baseline **for this fixture**. Returning to A also helps distinguish the deliberate change from a simple time trend. These three observations are not a statistical test.

If your backend span changes materially, the baseline does not recover, or results differ from the predicted direction, call the test inconclusive and investigate measurement boundaries, scheduling and workload consistency. Do not keep changing settings until the result looks right.

## 3. Apply the method to mini-gateway

For an actual slow query, first measure lease acquisition and backend response for the same operation (same query, concurrency, connection reuse and success criteria). A long lease span would motivate checking pool occupancy, lease-holding transactions and admission behavior; a long backend span would motivate inspecting the database or socket path. Do not increase pool size merely because latency is high: it may add load to an already saturated database. A real intervention requires its own bounded test and successful-response counts.

Brendan Gregg's [performance methodologies](https://www.brendangregg.com/methodology.html) emphasize prediction and targeted tests. Netflix's [first-minute Linux investigation](https://netflixtechblog.com/linux-performance-analysis-in-60-000-milliseconds-accc10403c55) similarly uses evidence to narrow which resource deserves further investigation. Next lesson applies the USE method to a particular resource.

**Cleanup:** No files, listeners or services are created. The three child requests are finite and individually bounded; if interrupted, allow the bounded child to finish. No real gateway configuration was modified.

[Optional follow-up](optional.md)
