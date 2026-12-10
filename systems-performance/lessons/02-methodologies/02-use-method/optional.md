# Optional — Check the resource before changing it

Repeat the [same runner](run.sh) once from the repository root:

```bash
bash systems-performance/lessons/02-methodologies/02-use-method/run.sh
```

Compare admission counts first, then the busy fraction and queue wait. The counts should match the first run; timer measurements can vary. The fixture enforces its admission-count expectations, so an unexpected count fails the process.

Apply the USE checklist to an actual mini-gateway pool without altering it. For each of utilization, saturation and errors, identify a real signal, its unit, pool scope, aggregation interval and missing information. A pool-wide average could hide a busy tenant, partition or brief burst. Check the telemetry pipeline and actual signals before trusting any dashboard. Do not infer missing errors from successful requests alone.

**Go tool idea:** Develop a reusable pool USE report from actual lease-acquired/released, queue and rejection events. Account for leases spanning the observation boundaries, distinguish rejected from queued requests, and check counters against a drained fixture. Extend this lesson's [Go source](main.go) only if another experiment can reuse the model; do not duplicate the prior stage-delay helper, which serves a different purpose.

**Blog seed:** How a pool can look underutilized while rejecting half its requests. Contrast utilization, queue delay and errors on a common interval; label synthetic evidence as such.
