-- copied from sstate/examples/queries/expired-unreleased-leases.sql — regenerate from there, do not edit here.
-- answers: which leases have expired but were never released (claimable by takeover)?
-- db: any sstate state.db (<coordination-dir>/state.db)
-- date: 2026-12-02
-- author: opus (sstate examples)
-- note: stored times are fixed-width UTC strings, so string comparison orders them.
SELECT p.slug AS plan,
       c.slug AS chunk,
       c.status,
       l.holder,
       l.expires_at
FROM leases l
JOIN chunks c ON c.id = l.chunk_id
JOIN plans p ON p.id = c.plan_id
WHERE l.released_at IS NULL
  AND l.expires_at <= strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
ORDER BY l.expires_at;
