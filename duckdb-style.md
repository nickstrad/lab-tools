# DuckDB for readable command-line reports

Use the DuckDB CLI when a report needs to turn raw observations into typed data, calculate summaries, and show the results in tables. The shell gathers the inputs and starts DuckDB. SQL handles parsing, joins, aggregation, and display. An in-memory run gives each report a fresh database.

## Report layout: explain, show the command, show the data

This is the norm for reports that teach or inspect. Split the report into one section per topic, and give each section these parts in order:

1. A heading.
2. A few `.print` lines of plain text saying what the data means and how to read it, including any caveats.
3. A `Command:` line showing what was run to collect it.
4. A short column legend explaining units, scope and denominators.
5. A focused table with exact readings and, where helpful, a compact chart.

```sql
.print ''
.print 'Kernel'
.print 'The kernel handles scheduling, memory, networking and filesystems.'
.print 'Command: uname -r'
.print 'Columns: Field = kernel property. Value = reported setting.'
SELECT field AS "Field", value AS "Value"
FROM facts WHERE layer = 'kernel' ORDER BY position;
```

Avoid collecting unrelated facts into one large table with the explanations bunched underneath; the reader has to match each note to its row. Keep commands out of table columns. The `Command:` line should match what the script runs, or be an equivalent the reader can paste into a shell. [`learn/os-layers.sh`](learn/os-layers.sh) is a short example.

## The Object Store approach

The reference implementation lives in `~/Software/object-store/deploy/observability/`.

- `query-csv.sh` checks for finalized metric segments, changes into their directory, and pipes `views.sql` followed by the default report or a caller-supplied SQL file into `duckdb -bail -init /dev/null :memory:`. Running from the data directory lets the SQL use a fixed glob without interpolating a path.
- `views.sql` defines the typed `*_v1` views. It reads finalized `*.csv` segments, uses `UBIGINT` to keep counters exact, and uses `lag()` within each time series to compute counter deltas and elapsed time. Request rates and latency are available to any query that uses those views.
- `queries.sql` builds the human report from the same views. It uses `.print` for prose and report views for the columns, ordering, and display units. Its `report_table` macro emits aligned text in list mode, right-aligns numeric-looking values, renders missing values as dashes, and uses a hidden `sort_key`. Its `report_legend` macro explains columns when there are rows. The report prints a sentence when a section has no data.

That structure lets an ad hoc query and the default report share the same calculations. CSV is the input because Object Store already emits metric segments.

## Applying it to a live host report

[`view-fingerprint.sh`](view-fingerprint.sh) collects live Linux command output and passes the small results as quoted SQL values in one DuckDB session. A quoted heredoc holds the SQL. The script doubles apostrophes when building SQL string literals from collected values. Use application parameters for bound values when calling DuckDB through a client library, and use the appropriate DuckDB reader for data already stored in files.

The report follows the layout above, with a separate `SELECT` choosing each table's columns. For example, the filesystem table turns byte counts into readable binary sizes at display time. The tools table shows each command with its resolved path and wraps long version output onto continuation rows. The built-in box mode renders both tables, and explicit aliases and `ORDER BY` clauses control their labels and row order.

## A small starting point

```sh
duckdb -batch -bail -init /dev/null -box -nullvalue '-' :memory: <<'SQL'
CREATE TABLE samples (device VARCHAR, used_bytes BIGINT, capacity_bytes BIGINT);
INSERT INTO samples VALUES ('cache', 2147483648, 8589934592),
                           ('scratch', 1073741824, 2147483648);

CREATE VIEW utilization AS
SELECT device, used_bytes, capacity_bytes,
       100.0 * used_bytes / nullif(capacity_bytes, 0) AS used_pct
FROM samples;

.print 'Disk utilization'
.print 'Sizes use binary units. Used % is used bytes divided by capacity.'
.print 'Command: none; these are sample rows inserted by the script.'
.print 'Columns: Device = volume. Used and Capacity are sizes. Used % and Share use a 0 to 100 percent scale.'
SELECT device AS "Device",
       format_bytes(used_bytes) AS "Used",
       format_bytes(capacity_bytes) AS "Capacity",
       round(used_pct, 1) AS "Used %",
       CASE WHEN used_pct BETWEEN 0 AND 100 THEN bar(used_pct, 0, 100, 12) END AS "Share"
FROM utilization
ORDER BY used_pct DESC, device;
SQL
```

Keep the underlying amounts numeric so queries can calculate and sort with them. Format values in the final projection and give columns names that convey their units. Set the output mode explicitly so the report looks the same when redirected. Use a custom text renderer when you need conditional legends, an explicitly defined alignment scheme, or more control over spacing than box mode provides.

## Charts alongside measurements

Pick one question per chart. Generate marks in the final query from the same validated rows as the numbers. Give the command or derivation, units, scale and ordered categories. Keep numeric values available for readers using plain text or assistive technology. Test the rendered table at 70 and 80 columns. Split a wide table before adding marks.

- For occupancy, use a fixed 0–100 scale as above. Use a real capacity denominator. A missing or zero denominator leaves a NULL. Keep out-of-range values visible in the numeric column for investigation.
- For durations, start bars at zero and share a maximum across comparable series. Name the maximum or explain how it is calculated. A tiny nonzero reading can round to a blank bar. Use a dot with a legend if the distinction matters.
- For a histogram, show counts including empty bins, state boundary inclusivity and keep an overflow bin. Check the counts sum to the population. Use one fixed block per observation only for small bounded samples.
- For a sparkline, order inside string_agg by timestamp and a tie breaker. Keep a placeholder for missing intervals, label the cadence and range, and retain the underlying samples. A line of marks hides gaps if missing intervals are simply dropped.

For charts outside DuckDB, send an ordered two-column result with headers to [draw-visual](agent-skills/draw-visual/measurements.md). This example uses illustrative percentages and runs from the lab-tools root.

```bash
set -o pipefail
duckdb -batch -bail -init /dev/null -csv :memory: \
  "SELECT * FROM (VALUES ('cache', 25), ('scratch', 50)) AS t(label, value) ORDER BY label" |
  agent-skills/draw-visual/scripts/chart.sh -kind utilization
```

Use a separate file for machine-readable results. Keep prose, box borders and progress logs out of the data stream. Preserve the original collector exit status and provide a raw fallback for optional visual reports.
