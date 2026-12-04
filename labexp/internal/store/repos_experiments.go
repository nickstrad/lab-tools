package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ---- Repos ----

const repoCols = `id, slug, git_url, local_path, default_ref, metadata_json, created_at, updated_at, artifact, artifact_store`

func scanRepo(sc interface{ Scan(...any) error }) (domain.Repo, error) {
	var r domain.Repo
	var slug, meta, created, updated string
	if err := sc.Scan(&r.ID, &slug, &r.GitURL, &r.LocalPath, &r.DefaultRef, &meta, &created, &updated, &r.Artifact, &r.ArtifactStore); err != nil {
		return r, err
	}
	var err error
	if r.Slug, err = domain.ParseSlug(slug); err != nil {
		return r, corrupt("repo", err)
	}
	r.MetadataJSON = json.RawMessage(meta)
	if r.CreatedAt, err = domain.ParseTime(created); err != nil {
		return r, corrupt("repo", err)
	}
	if r.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return r, corrupt("repo", err)
	}
	if err := r.Validate(); err != nil || r.ID <= 0 {
		return r, corrupt("repo", errors.Join(err, errors.New("id")))
	}
	return r, nil
}

// UpsertRepo inserts or updates a repository keyed by Slug and appends an event.
func (s *Store) UpsertRepo(ctx context.Context, repo domain.Repo) (domain.Repo, error) {
	if repo.DefaultRef == "" {
		repo.DefaultRef = "main"
	}
	if len(repo.MetadataJSON) == 0 {
		repo.MetadataJSON = json.RawMessage(`{}`)
	}
	if err := repo.Validate(); err != nil {
		return domain.Repo{}, err
	}

	var out domain.Repo
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.upsertRepoTx(ctx, tx, repo)
		return err
	})
	return out, err
}

// upsertRepoTx is UpsertRepo inside a caller's write transaction. repo must
// already be validated and defaulted.
func (s *Store) upsertRepoTx(ctx context.Context, tx *sql.Tx, repo domain.Repo) (domain.Repo, error) {
	ts := domain.FormatTime(s.now())
	_, err := tx.ExecContext(ctx, `
		INSERT INTO repos(slug, git_url, local_path, default_ref, metadata_json, created_at, updated_at, artifact, artifact_store)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			git_url        = excluded.git_url,
			local_path     = excluded.local_path,
			default_ref    = excluded.default_ref,
			metadata_json  = excluded.metadata_json,
			artifact       = excluded.artifact,
			artifact_store = excluded.artifact_store,
			updated_at     = excluded.updated_at`,
		repo.Slug.String(), repo.GitURL, repo.LocalPath, repo.DefaultRef,
		normalizeJSONObject(repo.MetadataJSON), ts, ts, repo.Artifact, repo.ArtifactStore,
	)
	if err != nil {
		return domain.Repo{}, err
	}
	out, err := scanRepo(tx.QueryRowContext(ctx, `SELECT `+repoCols+` FROM repos WHERE slug = ?`, repo.Slug.String()))
	if err != nil {
		return domain.Repo{}, err
	}
	id := out.ID
	_, err = s.appendEventTx(ctx, tx, "repo", &id, "repo.upserted", map[string]any{
		"slug":        out.Slug.String(),
		"local_path":  out.LocalPath,
		"default_ref": out.DefaultRef,
	})
	return out, err
}

// GetRepoBySlug returns the repository with the given slug.
func (s *Store) GetRepoBySlug(ctx context.Context, slug domain.Slug) (domain.Repo, error) {
	if slug.IsZero() {
		return domain.Repo{}, fmt.Errorf("%w: repo slug is required", domain.ErrInvalid)
	}
	var out domain.Repo
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanRepo(tx.QueryRowContext(ctx, `SELECT `+repoCols+` FROM repos WHERE slug = ?`, slug.String()))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// GetRepoByID returns the repository with the given ID.
func (s *Store) GetRepoByID(ctx context.Context, id int64) (domain.Repo, error) {
	if id <= 0 {
		return domain.Repo{}, fmt.Errorf("%w: repo id must be > 0", domain.ErrInvalid)
	}
	var out domain.Repo
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanRepo(tx.QueryRowContext(ctx, `SELECT `+repoCols+` FROM repos WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// ListRepos returns all repositories ordered by slug.
func (s *Store) ListRepos(ctx context.Context) ([]domain.Repo, error) {
	out := []domain.Repo{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+repoCols+` FROM repos ORDER BY slug ASC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRepo(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// DeleteRepo deletes a repository (cascading to experiments) and appends an event.
func (s *Store) DeleteRepo(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: repo id must be > 0", domain.ErrInvalid)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		existing, err := scanRepo(tx.QueryRowContext(ctx, `SELECT `+repoCols+` FROM repos WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM repos WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "DeleteRepo expected exactly 1 deleted row")
		_, err = s.appendEventTx(ctx, tx, "repo", &id, "repo.deleted", map[string]any{
			"slug": existing.Slug.String(),
		})
		return err
	})
}

// ---- Experiments ----

const expJoinCols = `e.id, e.repo_id, r.slug, e.slug, e.kind, e.backend, e.seed_mode, e.spec_json,
	e.enabled, e.priority, e.exclusive, e.seed_cursor, e.seed_target, e.created_at, e.updated_at,
	e.quarantine_state, e.quarantine_reason, e.quarantine_fingerprint, e.quarantine_note, e.quarantined_at,
	e.quarantine_since_run_id, e.quarantine_floor_run_id, e.probation_due_at, e.quarantine_count, e.quarantine_commit,
	e.queue_position`

func scanExperiment(sc interface{ Scan(...any) error }) (domain.Experiment, error) {
	var e domain.Experiment
	var repoSlug, slug, kind, backend, seedMode, specJSON, created, updated string
	var enabled, exclusive int
	var qState, qReason string
	var qAt, qDue sql.NullString
	var queuePos sql.NullInt64
	if err := sc.Scan(
		&e.ID, &e.RepoID, &repoSlug, &slug, &kind, &backend, &seedMode, &specJSON,
		&enabled, &e.Priority, &exclusive, &e.SeedCursor, &e.SeedTarget, &created, &updated,
		&qState, &qReason, &e.Quarantine.Fingerprint, &e.Quarantine.Note, &qAt,
		&e.Quarantine.SinceRunID, &e.Quarantine.FloorRunID, &qDue, &e.Quarantine.Count, &e.Quarantine.Commit,
		&queuePos,
	); err != nil {
		return e, err
	}
	if queuePos.Valid {
		pos := int(queuePos.Int64)
		e.QueuePosition = &pos
	}
	e.Quarantine.State = domain.QuarantineState(qState)
	e.Quarantine.Reason = domain.QuarantineReason(qReason)
	var err error
	if qAt.Valid {
		t, perr := domain.ParseTime(qAt.String)
		if perr != nil {
			return e, corrupt("experiment", perr)
		}
		e.Quarantine.QuarantinedAt = &t
	}
	if qDue.Valid {
		t, perr := domain.ParseTime(qDue.String)
		if perr != nil {
			return e, corrupt("experiment", perr)
		}
		e.Quarantine.ProbationDueAt = &t
	}
	if e.RepoSlug, err = domain.ParseSlug(repoSlug); err != nil {
		return e, corrupt("experiment", err)
	}
	if e.Slug, err = domain.ParseSlug(slug); err != nil {
		return e, corrupt("experiment", err)
	}
	if e.Kind, err = domain.ParseExperimentKind(kind); err != nil {
		return e, corrupt("experiment", err)
	}
	if e.Backend, err = domain.ParseBackend(backend); err != nil {
		return e, corrupt("experiment", err)
	}
	if e.SeedMode, err = domain.ParseSeedMode(seedMode); err != nil {
		return e, corrupt("experiment", err)
	}
	if err := json.Unmarshal([]byte(specJSON), &e.Spec); err != nil {
		return e, corrupt("experiment", err)
	}
	e.Enabled = intToBool(enabled)
	e.Exclusive = intToBool(exclusive)
	if e.CreatedAt, err = domain.ParseTime(created); err != nil {
		return e, corrupt("experiment", err)
	}
	if e.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return e, corrupt("experiment", err)
	}
	if err := e.Validate(); err != nil || e.ID <= 0 {
		return e, corrupt("experiment", errors.Join(err, errors.New("id")))
	}
	return e, nil
}

// ExperimentFilter filters ListExperiments results.
type ExperimentFilter struct {
	RepoID   int64
	RepoSlug domain.Slug
	Kind     domain.ExperimentKind
	Backend  domain.Backend
	Enabled  *bool
}

// UpsertExperiment inserts or updates an experiment keyed by (repo_id, slug).
// On update, seed_cursor is monotonically preserved (never decreased).
func (s *Store) UpsertExperiment(ctx context.Context, exp domain.Experiment) (domain.Experiment, error) {
	if exp.SeedCursor == 0 {
		exp.SeedCursor = 1
	}
	if err := exp.Validate(); err != nil {
		return domain.Experiment{}, err
	}
	specBytes, err := json.Marshal(exp.Spec)
	if err != nil {
		return domain.Experiment{}, fmt.Errorf("marshal experiment spec: %w", err)
	}

	var out domain.Experiment
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.upsertExperimentTx(ctx, tx, exp, specBytes, DisabledByForApply(exp.Enabled))
		return err
	})
	return out, err
}

// upsertExperimentTx is UpsertExperiment inside a caller's write transaction.
// exp must be validated and specBytes its marshalled spec. disabledBy is
// recorded in experiments.disabled_by (see DisabledBy*).
func (s *Store) upsertExperimentTx(ctx context.Context, tx *sql.Tx, exp domain.Experiment, specBytes []byte, disabledBy string) (domain.Experiment, error) {
	ts := domain.FormatTime(s.now())
	_, err := tx.ExecContext(ctx, `
		INSERT INTO experiments(
			repo_id, slug, kind, backend, seed_mode, spec_json,
			enabled, priority, exclusive, seed_cursor, seed_target,
			created_at, updated_at, disabled_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(repo_id, slug) DO UPDATE SET
			kind        = excluded.kind,
			backend     = excluded.backend,
			seed_mode   = excluded.seed_mode,
			spec_json   = excluded.spec_json,
			enabled     = excluded.enabled,
			disabled_by = excluded.disabled_by,
			priority    = excluded.priority,
			exclusive   = excluded.exclusive,
			seed_cursor = MAX(experiments.seed_cursor, excluded.seed_cursor),
			seed_target = excluded.seed_target,
			updated_at  = excluded.updated_at`,
		exp.RepoID, exp.Slug.String(), string(exp.Kind), string(exp.Backend), string(exp.SeedMode),
		string(specBytes), boolToInt(exp.Enabled), exp.Priority, boolToInt(exp.Exclusive),
		exp.SeedCursor, exp.SeedTarget, ts, ts, disabledBy,
	)
	if isForeignKeyErr(err) {
		return domain.Experiment{}, ErrNotFound
	}
	if err != nil {
		return domain.Experiment{}, err
	}
	out, err := scanExperiment(tx.QueryRowContext(ctx,
		`SELECT `+expJoinCols+` FROM experiments e JOIN repos r ON r.id = e.repo_id WHERE e.repo_id = ? AND e.slug = ?`,
		exp.RepoID, exp.Slug.String(),
	))
	if err != nil {
		return domain.Experiment{}, err
	}
	domain.Assert(out.SeedCursor >= exp.SeedCursor, "UpsertExperiment must never decrease seed_cursor")
	id := out.ID
	_, err = s.appendEventTx(ctx, tx, "experiment", &id, "experiment.upserted", map[string]any{
		"repo_slug": out.RepoSlug.String(),
		"slug":      out.Slug.String(),
		"kind":      string(out.Kind),
		"backend":   string(out.Backend),
	})
	return out, err
}

// GetExperiment looks up an experiment by (repoSlug, expSlug).
func (s *Store) GetExperiment(ctx context.Context, repoSlug, expSlug domain.Slug) (domain.Experiment, error) {
	if repoSlug.IsZero() || expSlug.IsZero() {
		return domain.Experiment{}, fmt.Errorf("%w: repo slug and experiment slug are required", domain.ErrInvalid)
	}
	var out domain.Experiment
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanExperiment(tx.QueryRowContext(ctx,
			`SELECT `+expJoinCols+` FROM experiments e JOIN repos r ON r.id = e.repo_id WHERE r.slug = ? AND e.slug = ?`,
			repoSlug.String(), expSlug.String(),
		))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// GetExperimentByID looks up an experiment by primary key.
func (s *Store) GetExperimentByID(ctx context.Context, id int64) (domain.Experiment, error) {
	if id <= 0 {
		return domain.Experiment{}, fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	var out domain.Experiment
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanExperiment(tx.QueryRowContext(ctx,
			`SELECT `+expJoinCols+` FROM experiments e JOIN repos r ON r.id = e.repo_id WHERE e.id = ?`, id,
		))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// ListExperiments lists experiments matching filter ordered by repo slug, experiment slug.
func (s *Store) ListExperiments(ctx context.Context, filter ExperimentFilter) ([]domain.Experiment, error) {
	var where []string
	var args []any
	if filter.RepoID > 0 {
		where = append(where, `e.repo_id = ?`)
		args = append(args, filter.RepoID)
	}
	if !filter.RepoSlug.IsZero() {
		where = append(where, `r.slug = ?`)
		args = append(args, filter.RepoSlug.String())
	}
	if filter.Kind != "" {
		if !filter.Kind.Valid() {
			return nil, fmt.Errorf("%w: invalid experiment kind %q", domain.ErrInvalid, filter.Kind)
		}
		where = append(where, `e.kind = ?`)
		args = append(args, string(filter.Kind))
	}
	if filter.Backend != "" {
		if !filter.Backend.Valid() {
			return nil, fmt.Errorf("%w: invalid backend %q", domain.ErrInvalid, filter.Backend)
		}
		where = append(where, `e.backend = ?`)
		args = append(args, string(filter.Backend))
	}
	if filter.Enabled != nil {
		where = append(where, `e.enabled = ?`)
		args = append(args, boolToInt(*filter.Enabled))
	}

	q := `SELECT ` + expJoinCols + ` FROM experiments e JOIN repos r ON r.id = e.repo_id`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY r.slug ASC, e.slug ASC`

	out := []domain.Experiment{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanExperiment(rows)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// SetExperimentEnabled toggles an experiment's enabled flag and appends an event.
func (s *Store) SetExperimentEnabled(ctx context.Context, id int64, enabled bool) error {
	if id <= 0 {
		return fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE experiments SET enabled = ?, disabled_by = ?, updated_at = ? WHERE id = ?`,
			boolToInt(enabled), DisabledByForApply(enabled), domain.FormatTime(s.now()), id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		domain.Assert(n == 1, "SetExperimentEnabled expected 1 row updated")
		_, err = s.appendEventTx(ctx, tx, "experiment", &id, "experiment.enabled_changed", map[string]any{
			"enabled": enabled,
		})
		return err
	})
}

// AdvanceSeedCursor atomically allocates the half-open seed interval
// [seed_cursor, seed_cursor + count) for an experiment, advances seed_cursor,
// and appends an event.
func (s *Store) AdvanceSeedCursor(ctx context.Context, experimentID int64, count int64) (domain.SeedRange, error) {
	var result domain.SeedRange
	err := s.WriteQueue(ctx, func(w *QueueWriter) error {
		var err error
		result, err = w.AdvanceSeedCursor(ctx, experimentID, count)
		return err
	})
	return result, err
}

func (w *QueueWriter) AdvanceSeedCursor(ctx context.Context, experimentID int64, count int64) (domain.SeedRange, error) {
	if experimentID <= 0 {
		return domain.SeedRange{}, fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	if count <= 0 {
		return domain.SeedRange{}, fmt.Errorf("%w: seed count must be > 0", domain.ErrInvalid)
	}

	var assigned domain.SeedRange
	var oldCursor int64
	err := w.tx.QueryRowContext(ctx, `SELECT seed_cursor FROM experiments WHERE id = ?`, experimentID).Scan(&oldCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SeedRange{}, ErrNotFound
	}
	if err != nil {
		return domain.SeedRange{}, err
	}
	sr, err := domain.NewSeedRange(oldCursor, count)
	if err != nil {
		return domain.SeedRange{}, err
	}
	newCursor := sr.End()
	domain.Assert(newCursor > oldCursor, "AdvanceSeedCursor must strictly advance cursor")

	res, err := w.tx.ExecContext(ctx,
		`UPDATE experiments SET seed_cursor = ?, updated_at = ? WHERE id = ? AND seed_cursor = ?`,
		newCursor, domain.FormatTime(w.store.now()), experimentID, oldCursor,
	)
	if err != nil {
		return domain.SeedRange{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.SeedRange{}, err
	}
	domain.Assert(n == 1, "AdvanceSeedCursor expected exactly 1 row updated inside IMMEDIATE tx")

	assigned = sr
	_, err = w.store.appendEventTx(ctx, w.tx, "experiment", &experimentID, "experiment.seed_cursor_advanced", map[string]any{
		"base":       sr.Base,
		"count":      sr.Count,
		"new_cursor": newCursor,
	})
	return assigned, err
}
