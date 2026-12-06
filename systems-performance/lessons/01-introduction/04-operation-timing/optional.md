# Optional — Measure useful work, not just returned attempts

## Compare what a dashboard could say

Use the four elapsed times printed by the core experiment. Manually compute the average for the two successes, then for all four attempts. Keep counts alongside both means. The intentionally quick rejection and the slow timeout affect the all-attempt mean in opposite directions. Neither average replaces the success fraction or a latency distribution.

The fixture has too few observations to make a defensible p99 estimate or a service-capacity claim. You can repeat the unchanged script once if the host is quiet; do not turn it into a load test.

## Map it to a real proxy

Draw three boundaries: client submission, backend lease acquisition, and validated reply (or terminal error/deadline). The caller's deadline and the backend connection's lifetime are different events. For real instrumentation, count started operations and record one terminal outcome per attempt, with clearly defined handling for in-flight operations, retries and cancellation. Do not mix counts from different time windows. Use successful-response throughput and outcome-specific latencies together.

**Go tool idea:** Build a small reporter accepting fixture rows with operation ID, elapsed duration and outcome. Reject duplicate IDs, unknown outcomes and negative durations; count started and terminal attempts and report successful fraction only for a nonempty completed batch. For a rate require an explicit observation window; do not infer it by summing durations when operations overlap.

**Blog seed:** "Why four completed calls can mean only two useful responses." Show the controlled fixture, then distinguish lease wait, deadline and actual backend completion. Label the example synthetic.
