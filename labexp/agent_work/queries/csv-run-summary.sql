-- Read-only DuckDB query over finalized labexp CSV telemetry segments.
-- Author: coordinator (Gemini 4 Neon), 2026-12-03
-- Run from the CSV segment directory (never interpolate directory paths into SQL):
--   duckdb -bail -init /dev/null :memory: < /home/nick/Software/lab-tools/labexp/agent_work/queries/csv-run-summary.sql

SELECT
    repo,
    experiment,
    kind,
    COUNT(*) AS runs,
    SUM(CASE WHEN outcome = 'passed' THEN 1 ELSE 0 END) AS passed,
    SUM(CASE WHEN outcome = 'failed' THEN 1 ELSE 0 END) AS failed,
    SUM(seeds_passed) AS seeds_passed,
    SUM(seeds_failed) AS seeds_failed,
    ROUND(QUANTILE_CONT(duration_sec, 0.50), 3) AS p50_sec,
    ROUND(QUANTILE_CONT(duration_sec, 0.90), 3) AS p90_sec,
    ROUND(MAX(peak_rss_bytes) / (1024.0 * 1024.0), 1) AS max_rss_mb,
    MAX(seed_cursor) AS max_seed_cursor
FROM read_csv_auto('*.csv', header = true)
GROUP BY repo, experiment, kind
ORDER BY failed DESC, runs DESC, repo, experiment;
