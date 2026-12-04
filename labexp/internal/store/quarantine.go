package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Quarantine event types, appended to the events table with
// entity_type "experiment".
const (
	EventItemQuarantined      = "item.quarantined"
	EventItemProbationStarted = "item.probation_started"
	EventItemReleased         = "item.released"
	EventItemRequarantined    = "item.requarantined"
)

// QuarantineTransition is one atomic change of an experiment's quarantine
// record together with the event that documents it.
type QuarantineTransition struct {
	ExperimentID int64
	// From lists the states the experiment must currently be in (zero value
	// counts as none). A mismatch returns ErrInvalidState and changes nothing.
	From []domain.QuarantineState
	To   domain.Quarantine
	// EventType is one of the EventItem* constants.
	EventType string
	// Payload carries the extra event fields (reason, fingerprint, run ids...).
	// repo, experiment, from_state and to_state are added by the store.
	Payload map[string]any
}

// TransitionQuarantine applies t. It never touches experiments.enabled.
func (s *Store) TransitionQuarantine(ctx context.Context, t QuarantineTransition) (domain.Experiment, error) {
	if t.ExperimentID <= 0 {
		return domain.Experiment{}, fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	t.To.State = t.To.State.Normalized()
	if err := t.To.Validate(); err != nil {
		return domain.Experiment{}, err
	}
	var out domain.Experiment
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanExperiment(tx.QueryRowContext(ctx,
			`SELECT `+expJoinCols+` FROM experiments e JOIN repos r ON r.id = e.repo_id WHERE e.id = ?`, t.ExperimentID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		from := cur.Quarantine.State.Normalized()
		if len(t.From) > 0 && !slices.ContainsFunc(t.From, func(f domain.QuarantineState) bool { return f.Normalized() == from }) {
			return fmt.Errorf("%w: quarantine state is %s", ErrInvalidState, from)
		}
		var at, due any
		if t.To.QuarantinedAt != nil {
			at = domain.FormatTime(*t.To.QuarantinedAt)
		}
		if t.To.ProbationDueAt != nil {
			due = domain.FormatTime(*t.To.ProbationDueAt)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET
				quarantine_state = ?, quarantine_reason = ?, quarantine_fingerprint = ?, quarantine_note = ?,
				quarantined_at = ?, quarantine_since_run_id = ?, quarantine_floor_run_id = ?,
				probation_due_at = ?, quarantine_count = ?, quarantine_commit = ?
			WHERE id = ?`,
			string(t.To.State), string(t.To.Reason), t.To.Fingerprint, t.To.Note,
			at, t.To.SinceRunID, t.To.FloorRunID, due, t.To.Count, t.To.Commit, t.ExperimentID); err != nil {
			return err
		}
		payload := map[string]any{}
		for k, v := range t.Payload {
			payload[k] = v
		}
		payload["repo"] = cur.RepoSlug.String()
		payload["experiment"] = cur.Slug.String()
		payload["from_state"] = string(from)
		payload["to_state"] = string(t.To.State)
		id := t.ExperimentID
		if _, err := s.appendEventTx(ctx, tx, "experiment", &id, t.EventType, payload); err != nil {
			return err
		}
		out, err = scanExperiment(tx.QueryRowContext(ctx,
			`SELECT `+expJoinCols+` FROM experiments e JOIN repos r ON r.id = e.repo_id WHERE e.id = ?`, t.ExperimentID))
		return err
	})
	return out, err
}

// MaxRunID returns the highest run id of an experiment (0 when it has none),
// whatever the run's status.
func (s *Store) MaxRunID(ctx context.Context, experimentID int64) (int64, error) {
	var id int64
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM runs WHERE experiment_id = ?`, experimentID).Scan(&id)
	})
	return id, err
}
