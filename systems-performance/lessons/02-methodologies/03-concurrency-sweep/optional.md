# Optional — Find the throughput plateau

Run the same bounded experiment once more from the repository root:

```bash
bash systems-performance/lessons/02-methodologies/03-concurrency-sweep/run.sh
```

Compare successful req/s and mean acquisition wait for two versus four clients. Keep the interval boundaries and 12 completed requests fixed. Tiny differences around 20 req/s are timing variation; these trials are too short to establish statistical significance or tail latency.

For a real mini-gateway experiment, hold the query mix, backend pool configuration, timeout policy and database state fixed. Record offered, successful, rejected and timed-out requests separately, alongside measured lease wait and backend duration. Verify telemetry availability and scope before drawing conclusions. Do not change the live service for this optional exercise.

**Go tool idea:** Turn the sweep into a reusable bounded driver that emits one record per attempt, explicit success/failure/deadline outcomes, acquisition wait and end-to-end latency. Keep fixed maximum concurrency and work limits, and test the accounting against a known fixture. A later latency-distribution lesson can reuse the sample model rather than introducing a second driver.

**Blog seed:** Why doubling concurrency did not double successful throughput. Explain the two-lease limit, the closed-loop arrival assumption, the measured plateau, and what would differ under an independent arrival stream.
