package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Rotation event types, appended with entity_type "rotation".
const (
	EventRotationCycleStarted   = "rotation.cycle_started"
	EventRotationCycleCompleted = "rotation.cycle_completed"
)

// GetRotationState returns the persisted cycle scheduler state, or
// ErrNotFound when the scheduler has never run on this database.
func (s *Store) GetRotationState(ctx context.Context) (domain.RotationState, error) {
	var raw string
	err := s.read.QueryRowContext(ctx, `SELECT state_json FROM rotation_state WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.RotationState{}, ErrNotFound
	}
	if err != nil {
		return domain.RotationState{}, err
	}
	var st domain.RotationState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return domain.RotationState{}, corrupt("rotation_state", err)
	}
	if st.Weights == nil {
		st.Weights = map[int64]int{}
	}
	if st.Issued == nil {
		st.Issued = map[int64]int{}
	}
	if err := st.Validate(); err != nil {
		return domain.RotationState{}, corrupt("rotation_state", err)
	}
	return st, nil
}

// PutRotationState replaces the cycle scheduler state inside the writer's
// transaction, so it commits atomically with the turn it describes.
func (w *QueueWriter) PutRotationState(ctx context.Context, st domain.RotationState) error {
	domain.Assert(st.Validate() == nil, "PutRotationState called with invalid state")
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = w.tx.ExecContext(ctx, `
		INSERT INTO rotation_state(id, cycle, state_json, updated_at) VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET cycle = excluded.cycle, state_json = excluded.state_json, updated_at = excluded.updated_at`,
		st.Cycle, string(raw), domain.FormatTime(w.store.now()))
	return err
}

// AppendRotationEvent appends a rotation event inside the writer's transaction.
func (w *QueueWriter) AppendRotationEvent(ctx context.Context, eventType string, payload map[string]any) error {
	_, err := w.store.appendEventTx(ctx, w.tx, "rotation", nil, eventType, payload)
	return err
}

// RotationLastCompletedRun returns the newest terminal, non-canceled run of an
// experiment, or ErrNotFound.
func (s *Store) RotationLastCompletedRun(ctx context.Context, experimentID int64) (domain.Run, error) {
	runs, err := s.ListRuns(ctx, RunFilter{ExperimentID: experimentID, Limit: 16})
	if err != nil {
		return domain.Run{}, err
	}
	for _, r := range runs {
		if r.Status.Terminal() && r.Status != domain.RunCanceled {
			return r, nil
		}
	}
	return domain.Run{}, ErrNotFound
}
