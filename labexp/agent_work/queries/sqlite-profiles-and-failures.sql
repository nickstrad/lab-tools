-- Read-only SQLite query showing learned resource profiles and failure counts.
-- Author: coordinator (Gemini 4 Neon), 2026-12-03
-- Run via:
--   labexp query -- "$(cat agent_work/queries/sqlite-profiles-and-failures.sql)"

SELECT
    r.slug AS repo,
    e.slug AS experiment,
    e.kind,
    e.backend,
    e.enabled,
    e.seed_cursor,
    COALESCE(p.sample_count, 0) AS samples,
    COALESCE(p.p90_duration_ms, 0) AS p90_ms,
    ROUND(COALESCE(p.p95_peak_rss_bytes, 0) / (1024.0 * 1024.0), 1) AS p95_rss_mb,
    COALESCE(p.recommended_chunk_size, 1) AS rec_chunk,
    COALESCE(p.oom_count, 0) AS ooms,
    (SELECT COUNT(*) FROM runs rn WHERE rn.experiment_id = e.id AND rn.status = 'failed') AS total_failures
FROM experiments e
JOIN repos r ON r.id = e.repo_id
LEFT JOIN resource_profiles p ON p.experiment_id = e.id
ORDER BY total_failures DESC, r.slug, e.slug;
