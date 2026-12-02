-- answers: how active is each actor, by event type, and when did each last act?
-- db: any sstate state.db (<coordination-dir>/state.db)
-- date: 2026-12-02
-- author: opus (sstate examples)
SELECT actor,
       type,
       count(*) AS events,
       max(ts) AS last_ts
FROM events
GROUP BY actor, type
ORDER BY actor, events DESC, type;
