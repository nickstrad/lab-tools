# DuckDB for readable command-line reports

Use the DuckDB CLI when a report needs to turn raw observations into typed data, calculate summaries, and show the results in tables. The shell gathers the inputs and starts DuckDB. SQL handles parsing, joins, aggregation, and display. An in-memory run gives each report a fresh database.

## The Object Store approach

The reference implementation lives in `~/Software/object-store/deploy/observability/`.

- `query-csv.sh` checks for finalized metric segments, changes into their directory, and pipes `views.sql` followed by the default report or a caller-supplied SQL file into `duckdb -bail -init /dev/null :memory:`. Running from the data directory lets the SQL use a fixed glob without interpolating a path.
- `views.sql` defines the typed `*_v1` views. It reads finalized `*.csv` segments, uses `UBIGINT` to keep counters exact, and uses `lag()` within each time series to compute counter deltas and elapsed time. Request rates and latency are available to any query that uses those views.
- `queries.sql` builds the human report from the same views. It uses `.print` for prose and report views for the columns, ordering, and display units. Its `report_table` macro emits aligned text in list mode, right-aligns numeric-looking values, renders missing values as dashes, and uses a hidden `sort_key`. Its `report_legend` macro explains columns when there are rows. The report prints a sentence when a section has no data.

That structure lets an ad hoc query and the default report share the same calculations. CSV is the input because Object Store already emits metric segments.

## Applying it to a live host report

[`view-fingerprint.sh`](view-fingerprint.sh) collects live Linux command output and passes the small results as quoted SQL values in one DuckDB session. A quoted heredoc holds the SQL. The script doubles apostrophes when building SQL string literals from collected values. Use application parameters for bound values when calling DuckDB through a client library, and use the appropriate DuckDB reader for data already stored in files.

The report uses `.print` to explain each section and a separate `SELECT` to choose its columns. For example, the filesystem table turns byte counts into readable binary sizes at display time. The tools table shows each command with its resolved path and wraps long version output onto continuation rows. The built-in box mode renders both tables, and explicit aliases and `ORDER BY` clauses control their labels and row order.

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
SELECT device AS "Device",
       format_bytes(used_bytes) AS "Used",
       format_bytes(capacity_bytes) AS "Capacity",
       printf('%.1f%%', used_pct) AS "Used %"
FROM utilization
ORDER BY used_pct DESC, device;
SQL
```

Keep the underlying amounts numeric so queries can calculate and sort with them. Format values in the final projection and give columns names that convey their units. Set the output mode explicitly so the report looks the same when redirected. Use a custom text renderer when you need conditional legends, an explicitly defined alignment scheme, or more control over spacing than box mode provides.
