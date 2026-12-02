-- answers: which unfinished chunks are blocked, or waiting on dependencies that are not done?
-- db: any sstate state.db (<coordination-dir>/state.db)
-- date: 2026-12-02
-- author: opus (sstate examples)
SELECT p.slug AS plan,
       c.slug AS chunk,
       c.status,
       CASE WHEN c.status = 'blocked' THEN c.blocked_on ELSE '' END AS blocked_on,
       COALESCE((SELECT group_concat(d.slug, ',')
                 FROM chunk_deps cd
                 JOIN chunks d ON d.id = cd.depends_on_chunk_id
                 WHERE cd.chunk_id = c.id AND d.status <> 'done'), '') AS waiting_on
FROM chunks c
JOIN plans p ON p.id = c.plan_id
WHERE c.status <> 'done'
  AND (c.status = 'blocked'
       OR EXISTS (SELECT 1 FROM chunk_deps cd
                  JOIN chunks d ON d.id = cd.depends_on_chunk_id
                  WHERE cd.chunk_id = c.id AND d.status <> 'done'))
ORDER BY p.slug, c.id;
