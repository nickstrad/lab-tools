-- answers: Which distinct failures does each experiment have? Per experiment and fingerprint: failure class, run count, first and last run, first and last seen, distinct commits, triage note state.
-- db: labexp SQLite (runs, experiments, repos, fingerprint_notes). Run with `labexp query`. Same data as `labexp fingerprint list`.
-- date: 2026-12-04
-- author: Claude Sonnet 5.5 (labexp Stage 1, item B2)
SELECT p.slug || '/' || e.slug      AS experiment,
       r.failure_fingerprint        AS fingerprint,
       MAX(r.failure_class)         AS class,
       COUNT(*)                     AS runs,
       MIN(r.id)                    AS first_run,
       MAX(r.id)                    AS last_run,
       MIN(r.started_at)            AS first_seen,
       MAX(r.started_at)            AS last_seen,
       COUNT(DISTINCT NULLIF(r.git_commit, '')) AS commits,
       COALESCE(n.state, '')        AS note_state,
       COALESCE(n.ref, '')          AS note_ref
FROM runs r
JOIN experiments e ON e.id = r.experiment_id
JOIN repos p ON p.id = e.repo_id
LEFT JOIN fingerprint_notes n ON n.experiment_id = r.experiment_id AND n.fingerprint = r.failure_fingerprint
WHERE r.status IN ('failed', 'incomplete', 'infra_error') AND r.failure_fingerprint <> ''
GROUP BY r.experiment_id, r.failure_fingerprint
ORDER BY MAX(r.started_at) DESC, MAX(r.id) DESC;
