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
