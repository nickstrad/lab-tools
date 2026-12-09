# Optional — Challenge your explanation

Repeat the same runner once, compare A and B separately, and keep your observations locally if useful. Record what result would falsify H1 before running it. The fixture intentionally sets the delays; this demonstrates the reasoning process, not discovery of an unknown production fault.

For an actual mini-gateway investigation, write down the query, revision, connection reuse policy, concurrency, success rule and timing boundaries. Identify a way to measure the lease interval and the backend interval without altering production configuration. If the needed signal is unavailable, mark it unknown; do not infer it from CPU time or a host-wide average.

**Go tool idea:** Parse the local request fixture's named stages and counters into a small report. Reject incomplete cases or mismatched digests. Report the change in total and both stage times for A/B/A, leaving unsupported causal conclusions to the reader. Test with a missing span and a failed case. No implementation is needed today.

**Blog seed:** How a falsifiable performance hypothesis helps decide what not to optimize. Include an alternative explanation and evidence that would overturn your initial conclusion.
