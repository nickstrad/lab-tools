# Behavior and measured data

First distinguish an illustrative model from an observation. Name the operation, clock, population and units. Use an existing run or a supplied fixture. Keep private inputs and raw profiles local. Retain exact values and show the source query or collection command.

## Choose the evidence

| Question | Use | Interpretation |
| --- | --- | --- |
| Which stages cost most? | bars | Same unit, zero to the largest value. |
| Is a resource busy? | utilization | Fixed 0–100 percent. Name capacity and interval. Pair with waits and failures. |
| How often do we see a long tail? | histogram | One row per observation. Equal-width bins from zero include the lower bound. Last bin includes all overflow. |
| When did the change start? | spark | Equally spaced samples in input order. Zero to observed maximum. Split at missing intervals. |
| Which operations overlap? | timeline | One row per interval, common origin and unit. Use relative starts and durations. |
| Where did samples accumulate? | flame | Semicolon-separated caller-to-leaf paths and exclusive weights. SVG groups common prefixes, callers below callees. Width means weight. Horizontal order has no time meaning. Terminal bars show input stack weights. |

For queues, sketch arrival, admission, waiting, service and rejection with a small Mermaid flowchart. Specify slot counts, overflow policy and release condition. Use sequence diagrams for retries, concurrent actors or message loss. For measured queueing, separate wait from service and use a timeline only with a common clock. A timestamp from another host may have unknown skew. Use state diagrams for lifecycle transitions and preconditions. For a heatmap, group by time and resource, share the scale, mark gaps and include a table of values.

## Run from the skill directory

The Go helper reads CSV with the exact header `label,value` or a JSON array of objects with those keys. Timeline rows add `start` after `value`. Use finite nonnegative numbers, printable labels and explicit units. Limit input to 4 MiB and output to 64 marks. Aggregate first for larger sets. Missing values are rejected. Retain integer source data for exact accounting because the chart uses float64. Use a compact unit and at most 32 columns per label. SVG flame paths allow 1024 columns and 24 frames. Raw pprof files need conversion to stack weights first.

These examples use illustrative data. The helper needs Go and the snapshot module dependencies. It uses no browser.

```bash
set -o pipefail
scripts/chart.sh -kind timeline -unit ms < examples/intervals.json
scripts/chart.sh -kind timeline -unit ms -svg < examples/intervals.json > /tmp/intervals.svg
printf 'label,value\na,12\nb,14\nc,81\n' | scripts/chart.sh -kind histogram -step 20 -bins 5 -unit ms
printf 'label,value\nt0,2\nt1,7\nt2,4\n' | scripts/chart.sh -kind spark -unit req/s
printf 'label,value\nserve;read,7\nserve;parse,3\n' | scripts/chart.sh -kind flame -unit samples -svg > /tmp/profile.svg
duckdb -batch -bail -init /dev/null -csv :memory: \
  "SELECT * FROM (VALUES ('cpu', 35), ('pool', 90)) AS t(label, value) ORDER BY label" |
  scripts/chart.sh -kind utilization
```

Append `-svg` for scalable files or use `-width 70` for text. A dot marks a positive duration or value below cell resolution. For a dual page, generate both from the same saved rows. Put the text in a fenced block and link the SVG with a descriptive caption. Save the regeneration command. The Mermaid embed checkers only manage Mermaid and PlantUML sources. Re-run chart commands and compare outputs directly. Review terminal snapshots using snapshot-review.md and open the SVG. Confirm units, chronological order, scales, counts and clipped labels. Keep the data table accessible.

For DuckDB, use typed columns and an explicit ORDER BY. Compute first and round only for display. Avoid SQL built from user data. In terminal reports, bar(value, 0, maximum, 14) gives a compact view alongside exact numbers. Guard missing values and zero maxima. Show the denominator and legend, preserve failures and retain a raw fallback.
