-- answers: Which fingerprints first appeared at or after a given time? Edit the timestamp below (fixed-width UTC, like 2026-12-04T00:00:00.000000000Z). A fingerprint is new when its first-ever run started at or after that time; each row names the first run to open and the fix state, if any.
-- db: labexp SQLite (runs, experiments, repos, fingerprint_notes). Run with `labexp query`.
-- date: 2026-12-04
-- author: Claude Sonnet 5.5 (labexp Stage 1, item B2)
SELECT p.slug || '/' || e.slug      AS experiment,
       r.failure_fingerprint        AS fingerprint,
       MAX(r.failure_class)         AS class,
       MIN(r.id)                    AS first_run,
       MIN(r.started_at)            AS first_seen,
       COUNT(*)                     AS runs,
       COALESCE(n.state, '')        AS note_state
FROM runs r
JOIN experiments e ON e.id = r.experiment_id
JOIN repos p ON p.id = e.repo_id
LEFT JOIN fingerprint_notes n ON n.experiment_id = r.experiment_id AND n.fingerprint = r.failure_fingerprint
WHERE r.status IN ('failed', 'incomplete', 'infra_error') AND r.failure_fingerprint <> ''
GROUP BY r.experiment_id, r.failure_fingerprint
HAVING MIN(r.started_at) >= '2026-12-04T00:00:00.000000000Z'
ORDER BY MIN(r.started_at) DESC;
