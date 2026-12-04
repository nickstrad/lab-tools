# queries/

Saved ad-hoc **read** queries, one file per query (`<slug>.sql`). Each
starts with a comment header:

```sql
-- answers: <the question this query answers>
-- db: <which database/schema it runs against>
-- date: <YYYY-MM-DD>
-- author: <agent identity (vendor/model)>
SELECT ...;
```

Run queries through the data's owning tool or a read-only connection.
Never write. Saved queries are the candidate list for read commands to
fold into that tool later.

| File | Answers | DB | Author, date | Folded into a tool? |
| --- | --- | --- | --- | --- |
| [sqlite-profiles-and-failures.sql](sqlite-profiles-and-failures.sql) | Resource profiles and failure counts | labexp SQLite | Neon, 2026-12-03 | Available through `labexp query` |
| [csv-run-summary.sql](csv-run-summary.sql) | Run totals across CSV segments | DuckDB over CSV | Neon, 2026-12-03 | No |
| [failures-by-fingerprint.sql](failures-by-fingerprint.sql) | Distinct failures per experiment: class, count, first/last run and seen, commits, triage note | labexp SQLite | Claude Sonnet 5.5, 2026-12-04 | Yes: `labexp fingerprint list` |
| [new-fingerprints-since.sql](new-fingerprints-since.sql) | Fingerprints that first appeared at or after a time | labexp SQLite | Claude Sonnet 5.5, 2026-12-04 | Partly: `labexp fingerprint list --since` (runs since T, not first-ever) |
