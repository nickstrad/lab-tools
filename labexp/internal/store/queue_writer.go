package store

import (
	"context"
	"database/sql"
)

// QueueWriter groups queue, campaign and seed allocations in the same
// SQLite write transaction. It is valid only during the WriteQueue callback.
type QueueWriter struct {
	store *Store
	tx    *sql.Tx
}

func (s *Store) WriteQueue(ctx context.Context, fn func(*QueueWriter) error) error {
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		return fn(&QueueWriter{store: s, tx: tx})
	})
}

// CanRefill checks the scheduling decision again under the writer lock. A
// competing scheduler may have filled the queue, moved the seed frontier, or
// paused the experiment or campaign since this scheduler collected its inputs.
func (w *QueueWriter) CanRefill(ctx context.Context, exp, cursor int64, campaign *int64) (bool, error) {
	var ready bool
	err := w.tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM experiments e
			WHERE e.id = ? AND e.enabled = 1 AND e.seed_cursor = ?
			AND (? IS NULL OR EXISTS (
				SELECT 1 FROM campaigns c WHERE c.id = ? AND c.experiment_id = e.id AND c.status = 'active'))
			AND NOT EXISTS (
				SELECT 1 FROM queue_items q WHERE q.experiment_id = e.id
				AND q.status IN ('queued','leased','running')))`,
		exp, cursor, nullInt64(campaign), nullInt64(campaign)).Scan(&ready)
	return ready, err
}
