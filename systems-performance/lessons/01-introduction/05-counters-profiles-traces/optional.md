# Optional — Choose the next diagnostic

Run the same script once more from the repository root:

```bash
bash systems-performance/lessons/01-introduction/05-counters-profiles-traces/run.sh
```

Compare stage durations across repetitions rather than treating the last decimal as meaningful. The two counters reset each case; a production cumulative counter requires comparing readings from the same instance and checking for resets.

## Which profile would you collect?

If a slow gateway spends CPU encoding or copying payloads, a CPU stack profile can reveal hot call paths. If goroutines are parked while waiting for leases, a goroutine snapshot or suitable synchronization/block profile may be more relevant. A snapshot describes the instant of collection; a sampled profile aggregates observations over a period. See the [Go diagnostics guide](https://go.dev/doc/diagnostics). This is conceptual; there is no profiling command or endpoint to enable today.

## Go tool idea

Build a local fixture that produces request IDs, monotonic phase durations, and outcome counters. Use Go's monotonic elapsed-time facilities and test with an injected clock: moving a fixed delay from one serial stage to another should change the corresponding stage duration without changing total duration or the success count. Later, add an optional runtime goroutine snapshot to demonstrate the difference between a stack observation and a request timeline. Do not introduce an HTTP profiler or export host-specific results yet.

## Blog seed

“Same p99, different bottleneck.” Explain with the two synthetic requests why a latency number cannot distinguish a pool wait from a backend delay. Clearly distinguish this tiny experiment from an actual percentile benchmark.
