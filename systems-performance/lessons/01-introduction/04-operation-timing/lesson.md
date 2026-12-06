# Chapter 1, lesson 4 — Operation timing

**Introduction | 5–8 minutes | mini-gateway.** Last lesson, you sampled host activity and compared it with the CPU cost of a small workload. Host averages cannot tell you whether individual requests completed successfully or exceeded their deadlines.

**Predict:** If four operations all return control to the caller, but only two return successful results, how many should count toward useful throughput?

**Tools introduced:** No new external executable today. New uses of [Bash exit status, functions and case](../../../tools/index.md#bash) and [timeout exit codes](../../../tools/index.md#timeout). Reused: [time](../../../tools/index.md#time), [head](../../../tools/index.md#head), [sha256sum](../../../tools/index.md#sha256sum), [sleep](../../../tools/index.md#sleep), [/dev/zero](../../../tools/index.md#dev-zero), [/dev/null](../../../tools/index.md#dev-null).

## 1. Time four operations

From the root of your lab-tools checkout on Ubuntu:

```bash
bash systems-performance/lessons/01-introduction/04-operation-timing/run.sh
```

No gateway, database, sudo or installation is required. The script checks its commands and deadline support before starting. It runs four operations **sequentially**, each with the same two-second deadline. Only the first two hash 8 MiB each; the others are intentionally simulated failure and waiting.

| Operation | Work | Expected outcome |
| --- | --- | --- |
| fast | Hash 8 MiB of zero bytes | Success (0) |
| delayed | Wait 0.3 seconds, then hash the same bytes | Success (0) |
| rejected | Child shell exits immediately with code 7 | Failure (7) |
| deadline | Sleep four seconds under a two-second deadline | Timeout (124) |

`time timeout -k 1s 2s COMMAND` measures from launching the timeout wrapper to its return. The two seconds are the deadline; `-k 1s` adds a one-second kill grace period if the managed command ignores the initial termination signal. Timing includes local command startup and teardown, not an actual network round trip. `2>&1` keeps timing and command output together. The shell uses `|| status=$?` to save a nonzero exit code rather than aborting the entire experiment; a `case` classifies the outcome. The checksum pipelines use `bash -o pipefail` so a failure of either side is visible.

## 2. Read the output

Compare the two checksum digests first. They should match. The delayed operation should take about 0.3 seconds longer than the fast one, while their CPU time stays roughly similar. The rejected operation is intentionally very short; short latency is not necessarily good service. The deadline operation should return around two seconds even though the requested sleep was four seconds.

A successful smoke run in a separate Linux environment produced these illustrative elapsed times:

| Operation | Elapsed (seconds) | Exit |
| --- | ---: | ---: |
| fast | 0.018 | 0 |
| delayed | 0.319 | 0 |
| rejected | 0.003 | 7 |
| deadline | 2.002 | 124 |

Your timings will differ. If the script reports unexpected outcomes or exits 3, do not interpret the comparison as valid. The fixture deliberately reserves exit 124 for GNU timeout; in a real service, an exit code alone may be ambiguous (including 137 after forced termination). Use explicit deadline and response evidence in production.

Expected final line:

```text
started=4 success=2 failure=1 timeout=1 unexpected=0
```

All four attempts reached a terminal observation at the caller, but only two succeeded. The successful fraction is 2/4 = 50%. Keep failed and timed-out attempts visible rather than dropping them from your report. For a rate, count successful responses in one defined wall-clock measurement window and divide by that window's duration in seconds; do not divide by the average of individual latencies. We are not measuring a sustained service's capacity in this tiny sequential fixture.

## 3. Apply it to mini-gateway

Place the start at client submission and the end at a complete valid response, explicit error, or client deadline. Separately measure lease wait and backend response time inside the gateway. A timed-out client does not establish that the backend stopped executing: cancellation and resource release need separate evidence. A fast rejection can lower overall average latency while useful throughput falls.

Amazon's [load-shedding engineering article](https://aws.amazon.com/builders-library/using-load-shedding-to-avoid-overload/) describes why useful responses arriving on time matter more than simply counting all responses under overload.

**Cleanup:** No files, listeners or services are created. Each child command is finite and deadline-bounded; no unrelated process is targeted. If interrupted, allow the bounded child to finish.

[Optional follow-up](optional.md)
