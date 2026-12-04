package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// FingerprintFilter narrows ListFingerprints. Zero values match everything.
type FingerprintFilter struct {
	ExperimentID int64     // 0 = every experiment
	Since        time.Time // runs started at or after Since
}

// FingerprintSummary is one failure fingerprint of one experiment, grouped
// over every non-passing run that recorded it.
type FingerprintSummary struct {
	Experiment      string `json:"experiment"` // repo/slug
	ExperimentID    int64  `json:"experiment_id"`
	Fingerprint     string `json:"fingerprint"`
	Class           string `json:"failure_class"`
	Count           int64  `json:"count"`
	FirstRunID      int64  `json:"first_run_id"`
	LastRunID       int64  `json:"last_run_id"`
	FirstSeen       string `json:"first_seen"`
	LastSeen        string `json:"last_seen"`
	DistinctCommits int64  `json:"distinct_commits"`
	NoteState       string `json:"note_state,omitempty"`
	NoteRef         string `json:"note_ref,omitempty"`
	Note            string `json:"note,omitempty"`
}

// ListFingerprints groups non-passing runs by experiment and fingerprint,
// newest activity first, with each fingerprint's triage note.
func (s *Store) ListFingerprints(ctx context.Context, f FingerprintFilter) ([]FingerprintSummary, error) {
	query := `
		SELECT p.slug || '/' || e.slug, e.id, r.failure_fingerprint, MAX(r.failure_class),
		       COUNT(*), MIN(r.id), MAX(r.id), MIN(r.started_at), MAX(r.started_at),
		       COUNT(DISTINCT NULLIF(r.git_commit, '')),
		       COALESCE(n.state, ''), COALESCE(n.ref, ''), COALESCE(n.note, '')
		FROM runs r
		JOIN experiments e ON e.id = r.experiment_id
		JOIN repos p ON p.id = e.repo_id
		LEFT JOIN fingerprint_notes n ON n.experiment_id = r.experiment_id AND n.fingerprint = r.failure_fingerprint
		WHERE r.status IN ('failed', 'incomplete', 'infra_error') AND r.failure_fingerprint <> ''`
	var args []any
	if f.ExperimentID > 0 {
		query += ` AND r.experiment_id = ?`
		args = append(args, f.ExperimentID)
	}
	if !f.Since.IsZero() {
		query += ` AND r.started_at >= ?`
		args = append(args, domain.FormatTime(f.Since))
	}
	query += `
		GROUP BY r.experiment_id, r.failure_fingerprint
		ORDER BY MAX(r.started_at) DESC, MAX(r.id) DESC`

	out := []FingerprintSummary{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var fs FingerprintSummary
			if err := rows.Scan(&fs.Experiment, &fs.ExperimentID, &fs.Fingerprint, &fs.Class,
				&fs.Count, &fs.FirstRunID, &fs.LastRunID, &fs.FirstSeen, &fs.LastSeen,
				&fs.DistinctCommits, &fs.NoteState, &fs.NoteRef, &fs.Note); err != nil {
				return err
			}
			out = append(out, fs)
		}
		return rows.Err()
	})
	return out, err
}

// SetFingerprintNote creates or replaces the triage note for a fingerprint
// that at least one run of the experiment recorded, and appends an event
// attributed to the context's actor.
func (s *Store) SetFingerprintNote(ctx context.Context, note domain.FingerprintNote) (domain.FingerprintNote, error) {
	if err := note.Validate(); err != nil {
		return domain.FingerprintNote{}, err
	}
	var out domain.FingerprintNote
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE experiment_id = ? AND failure_fingerprint = ?)`,
			note.ExperimentID, note.Fingerprint).Scan(&known); err != nil {
			return err
		}
		if !known {
			return fmt.Errorf("%w: no run of experiment %d recorded fingerprint %q", ErrNotFound, note.ExperimentID, note.Fingerprint)
		}
		note.UpdatedAt = domain.FormatTime(s.now())
		note.Actor = actorFromContext(ctx)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO fingerprint_notes(experiment_id, fingerprint, state, ref, note, updated_at, actor)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(experiment_id, fingerprint) DO UPDATE SET
				state = excluded.state, ref = excluded.ref, note = excluded.note,
				updated_at = excluded.updated_at, actor = excluded.actor`,
			note.ExperimentID, note.Fingerprint, string(note.State), note.Ref, note.Note, note.UpdatedAt, note.Actor); err != nil {
			return err
		}
		out = note
		id := note.ExperimentID
		_, err := s.appendEventTx(ctx, tx, "experiment", &id, "fingerprint.noted", map[string]any{
			"fingerprint": note.Fingerprint, "state": string(note.State), "ref": note.Ref,
		})
		return err
	})
	return out, err
}

// GetFingerprintNote returns the note for a fingerprint, or ErrNotFound.
func (s *Store) GetFingerprintNote(ctx context.Context, experimentID int64, fingerprint string) (domain.FingerprintNote, error) {
	var n domain.FingerprintNote
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var state string
		err := tx.QueryRowContext(ctx, `SELECT experiment_id, fingerprint, state, ref, note, updated_at, actor
			FROM fingerprint_notes WHERE experiment_id = ? AND fingerprint = ?`, experimentID, fingerprint).
			Scan(&n.ExperimentID, &n.Fingerprint, &state, &n.Ref, &n.Note, &n.UpdatedAt, &n.Actor)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		n.State = domain.NoteState(state)
		return err
	})
	return n, err
}
