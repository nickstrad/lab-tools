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
