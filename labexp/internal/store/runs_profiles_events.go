package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ---- Runs & Run Resources ----

const runCols = `id, queue_item_id, campaign_id, experiment_id, attempt, backend,
	git_commit, image_digest, toolchain, argv_json, seed_base, seed_count,
	seeds_passed, seeds_failed, seeds_skipped, status, exit_code, signal,
	failure_fingerprint, replay_cmd, artifact_dir, started_at, finished_at, duration_ms, failure_class,
	artifact_name, artifact_commit, artifact_digest, git_dirty, git_status_digest, labexp_version,
	assertions_mode, assertions_on, cycle, cycle_position`

func scanRun(sc interface{ Scan(...any) error }) (domain.Run, error) {
	var r domain.Run
	var queueID, campaignID, seedBase, seedCount, exitCode, durMS, cycle, cyclePos sql.NullInt64
	var gitDirty int
	var backend, argvJSON, status, started, class, assertMode string
	var assertOn sql.NullInt64
	var signal, finished sql.NullString
	if err := sc.Scan(
		&r.ID, &queueID, &campaignID, &r.ExperimentID, &r.Attempt, &backend,
		&r.GitCommit, &r.ImageDigest, &r.Toolchain, &argvJSON, &seedBase, &seedCount,
		&r.SeedsPassed, &r.SeedsFailed, &r.SeedsSkipped, &status, &exitCode, &signal,
		&r.FailureFingerprint, &r.ReplayCmd, &r.ArtifactDir, &started, &finished, &durMS, &class,
		&r.ArtifactName, &r.ArtifactCommit, &r.ArtifactDigest, &gitDirty, &r.GitStatusDigest, &r.LabexpVersion,
		&assertMode, &assertOn,
		&cycle, &cyclePos,
	); err != nil {
		return r, err
	}
	r.Cycle, r.CyclePosition = cycle.Int64, int(cyclePos.Int64)
	var err error
	if r.FailureClass, err = domain.ParseFailureClass(class); err != nil {
		return r, corrupt("run", err)
	}
	r.AssertionsMode = domain.AssertionMode(assertMode)
	if assertOn.Valid {
		on := assertOn.Int64 != 0
		r.AssertionsOn = &on
	}
	r.QueueItemID = scanOptionalInt64(queueID)
	r.CampaignID = scanOptionalInt64(campaignID)
	if r.Backend, err = domain.ParseBackend(backend); err != nil {
		return r, corrupt("run", err)
	}
	if err := json.Unmarshal([]byte(argvJSON), &r.Argv); err != nil {
		return r, corrupt("run", err)
	}
	if r.Argv == nil {
		r.Argv = []string{}
	}
	r.SeedBase = scanOptionalInt64(seedBase)
	r.SeedCount = scanOptionalInt64(seedCount)
	if r.Status, err = domain.ParseRunStatus(status); err != nil {
		return r, corrupt("run", err)
	}
	r.ExitCode = scanOptionalInt(exitCode)
	r.Signal = signal.String
	if r.StartedAt, err = domain.ParseTime(started); err != nil {
		return r, corrupt("run", err)
	}
	if r.FinishedAt, err = scanOptionalTime(finished); err != nil {
		return r, corrupt("run", err)
	}
	r.DurationMS = scanOptionalInt64(durMS)
	r.GitDirty = gitDirty != 0
	if err := r.Validate(); err != nil || r.ID <= 0 {
		return r, corrupt("run", errors.Join(err, errors.New("id")))
	}
	return r, nil
}

// RunFinishUpdate holds the terminal outcome fields recorded by FinishRun.
type RunFinishUpdate struct {
	GitCommit, ImageDigest, Toolchain string
	ResolvedArgv                      []string
	RunID                             int64
	Status                            domain.RunStatus
	ExitCode                          *int
	Signal                            string
	SeedsPassed                       int64
	SeedsFailed                       int64
	SeedsSkipped                      int64
	FailureFingerprint                string
	FailureClass                      domain.FailureClass
	FailedSeeds                       []domain.FailedSeed
	ReplayCmd                         string
	FinishedAt                        time.Time
	DurationMS                        int64
}

// Validate checks RunFinishUpdate fields.
func (u RunFinishUpdate) Validate() error {
	if u.RunID <= 0 {
		return fmt.Errorf("%w: run_id must be > 0", domain.ErrInvalid)
	}
	if !u.Status.Terminal() {
		return fmt.Errorf("%w: FinishRun requires a terminal run status, got %q", domain.ErrInvalid, u.Status)
	}
	if u.SeedsPassed < 0 || u.SeedsFailed < 0 || u.SeedsSkipped < 0 {
		return fmt.Errorf("%w: seed counters must be >= 0", domain.ErrInvalid)
	}
	if u.DurationMS < 0 {
		return fmt.Errorf("%w: duration_ms must be >= 0", domain.ErrInvalid)
	}
	if _, err := domain.CleanLine("signal", u.Signal, domain.MaxSlugLen); err != nil {
		return err
	}
	if _, err := domain.CleanLine("failure_fingerprint", u.FailureFingerprint, domain.MaxLineLen); err != nil {
		return err
	}
	if _, err := domain.CleanLine("replay_cmd", u.ReplayCmd, domain.MaxTextLen); err != nil {
		return err
	}
	if err := u.FailureClass.Validate(); err != nil {
		return err
	}
	if u.Status == domain.RunPassed && u.FailureClass != domain.ClassNone {
		return fmt.Errorf("%w: a passed run cannot have failure_class %q", domain.ErrInvalid, u.FailureClass)
	}
	if len(u.FailedSeeds) > domain.MaxFailedSeeds {
		return fmt.Errorf("%w: %d failed seeds, max is %d", domain.ErrInvalid, len(u.FailedSeeds), domain.MaxFailedSeeds)
	}
	for _, fs := range u.FailedSeeds {
		if err := fs.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// RunFilter filters ListRuns results.
type RunFilter struct {
	RepoSlug     domain.Slug
	ExperimentID int64
	CampaignID   int64
	Status       domain.RunStatus
	AfterRunID   int64 // if > 0, only runs with id > AfterRunID
	Limit        int
}

// CreateRun inserts a new run (defaulting status to running and attempt to 1)
// and appends an event.
func (s *Store) CreateRun(ctx context.Context, run domain.Run) (domain.Run, error) {
	return s.createRun(ctx, run, nil, "")
}

// ReplayInputs preserves the manifest and invocation options used on this attempt.
type ReplayInputs struct {
	Kind               domain.ExperimentKind `json:"kind"`
	SeedMode           domain.SeedMode       `json:"seed_mode"`
	Spec               domain.ExperimentSpec `json:"spec"`
	Duration           time.Duration         `json:"duration_ns"`
	StopOnFirstFailure bool                  `json:"stop_on_first_failure"`
}

// CreateExecution assigns the database ID and reserves an exclusive evidence
// directory beneath run.ArtifactDir before publishing the new row.
func (s *Store) CreateExecution(ctx context.Context, run domain.Run, inputs ReplayInputs) (domain.Run, error) {
	return s.createRun(ctx, run, &inputs, "")
}

// CreateQueuedExecution fences run creation against expiration or replacement of its queue lease.
func (s *Store) CreateQueuedExecution(ctx context.Context, run domain.Run, inputs ReplayInputs, holder string) (domain.Run, error) {
	if run.QueueItemID == nil || holder == "" {
		return domain.Run{}, fmt.Errorf("%w: queued execution requires a lease", domain.ErrInvalid)
	}
	return s.createRun(ctx, run, &inputs, holder)
}

// GetReplayInputs returns nil for runs created before input snapshots existed.
func (s *Store) GetReplayInputs(ctx context.Context, id int64) (*ReplayInputs, error) {
	var raw sql.NullString
	err := s.read.QueryRowContext(ctx, "SELECT replay_inputs FROM runs WHERE id = ?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil || !raw.Valid {
		return nil, err
	}
	var inputs ReplayInputs
	if err := json.Unmarshal([]byte(raw.String), &inputs); err != nil {
		return nil, corrupt("replay_inputs", err)
	}
	return &inputs, nil
}

func (s *Store) createRun(ctx context.Context, run domain.Run, inputs *ReplayInputs, holder string) (domain.Run, error) {
	if run.Attempt == 0 {
		run.Attempt = 1
	}
	if run.Status == "" {
		run.Status = domain.RunRunning
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = s.now()
	}
	if run.Argv == nil {
		run.Argv = []string{}
	}
	if err := run.Validate(); err != nil {
		return domain.Run{}, err
	}
	argvBytes, err := json.Marshal(run.Argv)
	if err != nil {
		return domain.Run{}, fmt.Errorf("marshal run argv: %w", err)
	}

	var reservedDir string
	var out domain.Run
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if holder != "" {
			var eligible bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM queue_items
				WHERE id = ? AND status = 'running' AND lease_holder = ? AND lease_expires_at > ?)`,
				*run.QueueItemID, holder, domain.FormatTime(s.now())).Scan(&eligible)
			if err != nil {
				return err
			}
			if !eligible {
				return ErrLeaseConflict
			}
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO runs(
				queue_item_id, campaign_id, experiment_id, attempt, backend,
				git_commit, image_digest, toolchain, argv_json, seed_base, seed_count,
				seeds_passed, seeds_failed, seeds_skipped, status, exit_code, signal,
				failure_fingerprint, replay_cmd, artifact_dir, started_at, finished_at, duration_ms,
				assertions_mode, assertions_on, cycle, cycle_position
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			nullInt64(run.QueueItemID), nullInt64(run.CampaignID), run.ExperimentID, run.Attempt, string(run.Backend),
			run.GitCommit, run.ImageDigest, run.Toolchain, string(argvBytes), nullInt64(run.SeedBase), nullInt64(run.SeedCount),
			run.SeedsPassed, run.SeedsFailed, run.SeedsSkipped, string(run.Status), nullInt(run.ExitCode), nullString(run.Signal),
			run.FailureFingerprint, run.ReplayCmd, run.ArtifactDir,
			domain.FormatTime(run.StartedAt), nullTime(run.FinishedAt), nullInt64(run.DurationMS),
			string(run.AssertionsMode), nullBool(run.AssertionsOn),
			nullPositive(run.Cycle), nullPositive(int64(run.CyclePosition)),
		)
		if isForeignKeyErr(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if run.ArtifactName != "" || run.ArtifactCommit != "" || run.ArtifactDigest != "" || run.GitDirty ||
			run.GitStatusDigest != "" || run.LabexpVersion != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE runs SET artifact_name = ?, artifact_commit = ?, artifact_digest = ?,
				git_dirty = ?, git_status_digest = ?, labexp_version = ? WHERE id = ?`,
				run.ArtifactName, run.ArtifactCommit, run.ArtifactDigest, boolToInt(run.GitDirty),
				run.GitStatusDigest, run.LabexpVersion, id); err != nil {
				return err
			}
		}
		if inputs != nil {
			raw, err := json.Marshal(inputs)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(run.ArtifactDir, 0o750); err != nil {
				return err
			}
			dir := filepath.Join(run.ArtifactDir, strconv.FormatInt(id, 10))
			if err := os.Mkdir(dir, 0o750); errors.Is(err, os.ErrExist) {
				// A different database or an old restore may already own this path.
				dir, err = os.MkdirTemp(run.ArtifactDir, strconv.FormatInt(id, 10)+"-")
				if err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			reservedDir = dir
			if _, err := tx.ExecContext(ctx, "UPDATE runs SET artifact_dir = ?, replay_inputs = ? WHERE id = ?", dir, string(raw), id); err != nil {
				return err
			}
		}
		out, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
		if err != nil {
			return err
		}
		_, err = s.appendEventTx(ctx, tx, "run", &id, "run.created", map[string]any{
			"experiment_id": out.ExperimentID,
			"backend":       string(out.Backend),
			"status":        string(out.Status),
		})
		return err
	})
	if err != nil && reservedDir != "" {
		_ = os.Remove(reservedDir) // Empty until the transaction returns to the runner.
	}
	return out, err
}

// FinishRun atomically updates a running run to a terminal status, inserts its
// run_resources row, and appends a run.finished event in a single transaction.
func (s *Store) FinishRun(ctx context.Context, update RunFinishUpdate, resource domain.RunResource) (domain.Run, error) {
	if err := update.Validate(); err != nil {
		return domain.Run{}, err
	}
	if resource.RunID == 0 {
		resource.RunID = update.RunID
	}
	if resource.RunID != update.RunID {
		return domain.Run{}, fmt.Errorf("%w: resource.run_id (%d) != update.run_id (%d)", domain.ErrInvalid, resource.RunID, update.RunID)
	}
	if err := resource.Validate(); err != nil {
		return domain.Run{}, err
	}

	var out domain.Run
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, update.RunID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status != domain.RunRunning {
			return fmt.Errorf("%w: run %d is already in terminal status %s", ErrInvalidState, update.RunID, cur.Status)
		}

		now := s.now()
		finishedAt := update.FinishedAt.UTC()
		if update.FinishedAt.IsZero() {
			finishedAt = now
		}
		if finishedAt.Before(cur.StartedAt) {
			return fmt.Errorf("%w: finished_at precedes started_at", domain.ErrInvalid)
		}
		recordedAt := resource.RecordedAt.UTC()
		if resource.RecordedAt.IsZero() {
			recordedAt = now
		}

		if update.GitCommit != "" {
			cur.GitCommit = update.GitCommit
		}
		if update.ImageDigest != "" {
			cur.ImageDigest = update.ImageDigest
		}
		if update.Toolchain != "" {
			cur.Toolchain = update.Toolchain
		}
		if update.ResolvedArgv != nil {
			cur.Argv = update.ResolvedArgv
		}
		if err := cur.Validate(); err != nil {
			return err
		}
		args, err := json.Marshal(cur.Argv)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE runs SET
				status = ?, exit_code = ?, signal = ?,
				seeds_passed = ?, seeds_failed = ?, seeds_skipped = ?,
				failure_fingerprint = ?, replay_cmd = ?,
				finished_at = ?, duration_ms = ?, git_commit = ?, image_digest = ?, toolchain = ?, argv_json = ?,
				failure_class = ?
			WHERE id = ? AND status = 'running'`,
			string(update.Status), nullInt(update.ExitCode), nullString(update.Signal),
			update.SeedsPassed, update.SeedsFailed, update.SeedsSkipped,
			update.FailureFingerprint, update.ReplayCmd,
			domain.FormatTime(finishedAt), update.DurationMS, cur.GitCommit, cur.ImageDigest, cur.Toolchain, string(args),
			string(update.FailureClass), update.RunID,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "FinishRun expected 1 run updated")

		for _, fs := range update.FailedSeeds {
			if _, err := tx.ExecContext(ctx, `INSERT INTO run_failed_seeds(run_id, seed, test, replay_cmd, pin)
				VALUES (?, ?, ?, ?, ?) ON CONFLICT(run_id, seed) DO NOTHING`,
				update.RunID, fs.Seed, fs.Test, fs.ReplayCmd, fs.Pin); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO run_resources(
				run_id, wall_ms, cpu_user_ms, cpu_sys_ms, peak_rss_bytes,
				disk_written_bytes, oom_killed, host_load_1m_start, host_mem_avail_mb,
				k8s_pod_name, k8s_termination_reason, recorded_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			resource.RunID, resource.WallMS, resource.CPUUserMS, resource.CPUSysMS,
			resource.PeakRSSBytes, resource.DiskWrittenBytes, boolToInt(resource.OOMKilled),
			resource.HostLoad1mStart, resource.HostMemAvailMB,
			resource.K8sPodName, resource.K8sTerminationReason, domain.FormatTime(recordedAt),
		)
		if err != nil {
			return err
		}

		out, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, update.RunID))
		if err != nil {
			return err
		}
		domain.Assert(out.Status.Terminal() && out.FinishedAt != nil, "FinishRun postcondition")

		id := out.ID
		_, err = s.appendEventTx(ctx, tx, "run", &id, "run.finished", map[string]any{
			"experiment_id":       out.ExperimentID,
			"status":              string(out.Status),
			"duration_ms":         update.DurationMS,
			"oom_killed":          resource.OOMKilled,
			"failure_fingerprint": out.FailureFingerprint,
			"failure_class":       string(out.FailureClass),
			"failed_seeds":        len(update.FailedSeeds),
		})
		return err
	})
	return out, err
}

// ListRunFailedSeeds returns every failing seed recorded for a run, by seed.
func (s *Store) ListRunFailedSeeds(ctx context.Context, runID int64) ([]domain.FailedSeed, error) {
	if runID <= 0 {
		return nil, fmt.Errorf("%w: run id must be > 0", domain.ErrInvalid)
	}
	out := []domain.FailedSeed{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT seed, test, replay_cmd, pin FROM run_failed_seeds WHERE run_id = ? ORDER BY seed`, runID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var fs domain.FailedSeed
			if err := rows.Scan(&fs.Seed, &fs.Test, &fs.ReplayCmd, &fs.Pin); err != nil {
				return err
			}
			out = append(out, fs)
		}
		return rows.Err()
	})
	return out, err
}

// GetRun returns a single run by ID.
func (s *Store) GetRun(ctx context.Context, id int64) (domain.Run, error) {
	if id <= 0 {
		return domain.Run{}, fmt.Errorf("%w: run id must be > 0", domain.ErrInvalid)
	}
	var out domain.Run
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// GetRunResource returns the measured resources for a completed run.
func (s *Store) GetRunResource(ctx context.Context, runID int64) (domain.RunResource, error) {
	if runID <= 0 {
		return domain.RunResource{}, fmt.Errorf("%w: run_id must be > 0", domain.ErrInvalid)
	}
	var out domain.RunResource
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var oom int
		var recorded string
		err := tx.QueryRowContext(ctx, `
			SELECT run_id, wall_ms, cpu_user_ms, cpu_sys_ms, peak_rss_bytes,
			       disk_written_bytes, oom_killed, host_load_1m_start, host_mem_avail_mb,
			       k8s_pod_name, k8s_termination_reason, recorded_at
			FROM run_resources WHERE run_id = ?`, runID,
		).Scan(
			&out.RunID, &out.WallMS, &out.CPUUserMS, &out.CPUSysMS, &out.PeakRSSBytes,
			&out.DiskWrittenBytes, &oom, &out.HostLoad1mStart, &out.HostMemAvailMB,
			&out.K8sPodName, &out.K8sTerminationReason, &recorded,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out.OOMKilled = intToBool(oom)
		if out.RecordedAt, err = domain.ParseTime(recorded); err != nil {
			return corrupt("run_resource", err)
		}
		return out.Validate()
	})
	return out, err
}

// ListRuns returns runs matching filter ordered by started_at DESC, id DESC.
func (s *Store) ListRuns(ctx context.Context, filter RunFilter) ([]domain.Run, error) {
	var where []string
	var args []any
	join := ``
	if !filter.RepoSlug.IsZero() {
		join = ` JOIN experiments e ON e.id = runs.experiment_id JOIN repos rp ON rp.id = e.repo_id`
		where = append(where, `rp.slug = ?`)
		args = append(args, filter.RepoSlug.String())
	}
	if filter.ExperimentID > 0 {
		where = append(where, `runs.experiment_id = ?`)
		args = append(args, filter.ExperimentID)
	}
	if filter.CampaignID > 0 {
		where = append(where, `runs.campaign_id = ?`)
		args = append(args, filter.CampaignID)
	}
	if filter.Status != "" {
		if !filter.Status.Valid() {
			return nil, fmt.Errorf("%w: invalid run status %q", domain.ErrInvalid, filter.Status)
		}
		where = append(where, `runs.status = ?`)
		args = append(args, string(filter.Status))
	}
	if filter.AfterRunID > 0 {
		where = append(where, `runs.id > ?`)
		args = append(args, filter.AfterRunID)
	}

	cols := strings.ReplaceAll(runCols, ", ", ", runs.")
	cols = "runs." + strings.ReplaceAll(cols, "\n\t", "\n\truns.")
	q := `SELECT ` + cols + ` FROM runs` + join
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY runs.started_at DESC, runs.id DESC`
	if filter.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, filter.Limit)
	}

	out := []domain.Run{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRun(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// RecentCompletedRunsForProfile returns the most recent completed (or OOM-killed)
// runs joined with run_resources as ProfileSamples for ComputeResourceProfile.
func (s *Store) RecentCompletedRunsForProfile(ctx context.Context, expID int64, limit int) ([]domain.ProfileSample, error) {
	if expID <= 0 {
		return nil, fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	if limit <= 0 {
		return nil, fmt.Errorf("%w: limit must be > 0", domain.ErrInvalid)
	}
	out := []domain.ProfileSample{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT rr.wall_ms, rr.cpu_user_ms, rr.cpu_sys_ms, rr.peak_rss_bytes,
			       COALESCE(r.seed_count, 0), rr.oom_killed
			FROM runs r
			JOIN run_resources rr ON rr.run_id = r.id
			WHERE r.experiment_id = ?
			  AND (r.status IN ('passed','failed') OR rr.oom_killed = 1)
			ORDER BY r.started_at DESC, r.id DESC
			LIMIT ?`, expID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sample domain.ProfileSample
			var oom int
			if err := rows.Scan(
				&sample.WallMS, &sample.CPUUserMS, &sample.CPUSysMS,
				&sample.PeakRSSBytes, &sample.SeedCount, &oom,
			); err != nil {
				return err
			}
			sample.OOMKilled = intToBool(oom)
			if err := sample.Validate(); err != nil {
				return corrupt("profile_sample", err)
			}
			out = append(out, sample)
		}
		return rows.Err()
	})
	return out, err
}

// ---- Resource Profiles ----

const profileCols = `experiment_id, sample_count, p50_duration_ms, p90_duration_ms,
	ms_per_seed_p90, p95_peak_rss_bytes, p95_cpu_millis, oom_count,
	recommended_chunk_size, updated_at`

func scanProfile(sc interface{ Scan(...any) error }) (domain.ResourceProfile, error) {
	var p domain.ResourceProfile
	var updated string
	if err := sc.Scan(
		&p.ExperimentID, &p.SampleCount, &p.P50DurationMS, &p.P90DurationMS,
		&p.MSPerSeedP90, &p.P95PeakRSSBytes, &p.P95CPUMillis, &p.OOMCount,
		&p.RecommendedChunkSize, &updated,
	); err != nil {
		return p, err
	}
	var err error
	if p.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return p, corrupt("resource_profile", err)
	}
	if err := p.Validate(); err != nil {
		return p, corrupt("resource_profile", err)
	}
	return p, nil
}

// UpsertResourceProfile inserts or replaces an experiment's rolling resource
// profile and appends an event.
func (s *Store) UpsertResourceProfile(ctx context.Context, profile domain.ResourceProfile) (domain.ResourceProfile, error) {
	if err := profile.Validate(); err != nil {
		return domain.ResourceProfile{}, err
	}
	var out domain.ResourceProfile
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		ts := domain.FormatTime(now)
		_, err := tx.ExecContext(ctx, `
			INSERT INTO resource_profiles(
				experiment_id, sample_count, p50_duration_ms, p90_duration_ms,
				ms_per_seed_p90, p95_peak_rss_bytes, p95_cpu_millis, oom_count,
				recommended_chunk_size, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(experiment_id) DO UPDATE SET
				sample_count           = excluded.sample_count,
				p50_duration_ms        = excluded.p50_duration_ms,
				p90_duration_ms        = excluded.p90_duration_ms,
				ms_per_seed_p90        = excluded.ms_per_seed_p90,
				p95_peak_rss_bytes     = excluded.p95_peak_rss_bytes,
				p95_cpu_millis         = excluded.p95_cpu_millis,
				oom_count              = excluded.oom_count,
				recommended_chunk_size = excluded.recommended_chunk_size,
				updated_at             = excluded.updated_at`,
			profile.ExperimentID, profile.SampleCount, profile.P50DurationMS, profile.P90DurationMS,
			profile.MSPerSeedP90, profile.P95PeakRSSBytes, profile.P95CPUMillis, profile.OOMCount,
			profile.RecommendedChunkSize, ts,
		)
		if isForeignKeyErr(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = scanProfile(tx.QueryRowContext(ctx, `SELECT `+profileCols+` FROM resource_profiles WHERE experiment_id = ?`, profile.ExperimentID))
		if err != nil {
			return err
		}
		expID := out.ExperimentID
		_, err = s.appendEventTx(ctx, tx, "resource_profile", &expID, "profile.upserted", map[string]any{
			"sample_count":           out.SampleCount,
			"recommended_chunk_size": out.RecommendedChunkSize,
			"p95_peak_rss_bytes":     out.P95PeakRSSBytes,
			"oom_count":              out.OOMCount,
		})
		return err
	})
	return out, err
}

// GetResourceProfile returns the resource profile for an experiment.
func (s *Store) GetResourceProfile(ctx context.Context, expID int64) (domain.ResourceProfile, error) {
	if expID <= 0 {
		return domain.ResourceProfile{}, fmt.Errorf("%w: experiment id must be > 0", domain.ErrInvalid)
	}
	var out domain.ResourceProfile
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanProfile(tx.QueryRowContext(ctx, `SELECT `+profileCols+` FROM resource_profiles WHERE experiment_id = ?`, expID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// ListResourceProfiles returns all stored resource profiles ordered by experiment_id.
func (s *Store) ListResourceProfiles(ctx context.Context) ([]domain.ResourceProfile, error) {
	out := []domain.ResourceProfile{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+profileCols+` FROM resource_profiles ORDER BY experiment_id ASC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProfile(rows)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// ---- Events ----

// EventFilter filters ListEvents results.
type EventFilter struct {
	EntityType string
	EntityID   int64
	EventType  string
	Actor      string
	Since      time.Time
	AfterID    int64
	Limit      int
}

// AppendEvent appends a caller-provided event to the append-only events table.
func (s *Store) AppendEvent(ctx context.Context, event domain.Event) (domain.Event, error) {
	if event.Actor == "" {
		event.Actor = actorFromContext(ctx)
	}
	if event.TS.IsZero() {
		event.TS = s.now()
	}
	if len(event.PayloadJSON) == 0 {
		event.PayloadJSON = json.RawMessage(`{}`)
	}
	if err := event.Validate(); err != nil {
		return domain.Event{}, err
	}

	var out domain.Event
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO events(ts, actor, entity_type, entity_id, event_type, payload_json) VALUES (?, ?, ?, ?, ?, ?)`,
			domain.FormatTime(event.TS), event.Actor, event.EntityType,
			nullInt64(event.EntityID), event.EventType, normalizeJSONObject(event.PayloadJSON),
		)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		domain.Assert(id > 0, "AppendEvent id must be > 0")
		out = event
		out.ID = id
		out.TS = event.TS.UTC()
		return nil
	})
	return out, err
}

// ListEvents returns events matching filter in ascending ID order.
// When Limit > 0, returns the most recent Limit matching events in ascending ID order.
func (s *Store) ListEvents(ctx context.Context, filter EventFilter) ([]domain.Event, error) {
	var where []string
	var args []any
	if filter.EntityType != "" {
		where = append(where, `entity_type = ?`)
		args = append(args, filter.EntityType)
	}
	if filter.EntityID > 0 {
		where = append(where, `entity_id = ?`)
		args = append(args, filter.EntityID)
	}
	if filter.EventType != "" {
		where = append(where, `event_type = ?`)
		args = append(args, filter.EventType)
	}
	if filter.Actor != "" {
		where = append(where, `actor = ?`)
		args = append(args, filter.Actor)
	}
	if !filter.Since.IsZero() {
		where = append(where, `ts >= ?`)
		args = append(args, domain.FormatTime(filter.Since))
	}
	if filter.AfterID > 0 {
		where = append(where, `id > ?`)
		args = append(args, filter.AfterID)
	}

	q := `SELECT id, ts, actor, entity_type, entity_id, event_type, payload_json FROM events`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	if filter.Limit > 0 {
		q = `SELECT * FROM (` + q + ` ORDER BY id DESC LIMIT ?) ORDER BY id ASC`
		args = append(args, filter.Limit)
	} else {
		q += ` ORDER BY id ASC`
	}

	out := []domain.Event{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var prevID int64
		for rows.Next() {
			var e domain.Event
			var ts, payload string
			var entityID sql.NullInt64
			if err := rows.Scan(&e.ID, &ts, &e.Actor, &e.EntityType, &entityID, &e.EventType, &payload); err != nil {
				return err
			}
			if e.TS, err = domain.ParseTime(ts); err != nil {
				return corrupt("event", err)
			}
			e.EntityID = scanOptionalInt64(entityID)
			e.PayloadJSON = json.RawMessage(payload)
			if err := e.Validate(); err != nil || e.ID <= 0 {
				return corrupt("event", errors.Join(err, errors.New("id")))
			}
			domain.Assert(e.ID > prevID, "events must be strictly monotonic in ID")
			prevID = e.ID
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// finishExpiredAttempts runs while the queue item still holds the expired lease,
// before a replacement worker can create an attempt.
func (s *Store) finishExpiredAttempts(ctx context.Context, tx *sql.Tx, queueID int64, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `UPDATE runs
		SET status = 'infra_error', failure_fingerprint = 'queue_lease_expired', failure_class = 'infra/lease_expired',
		finished_at = MAX(started_at, ?), duration_ms = MAX(0, CAST(ROUND((julianday(?) - julianday(started_at)) * 86400000) AS INTEGER))
		WHERE queue_item_id = ? AND status = 'running' RETURNING id`, domain.FormatTime(now), domain.FormatTime(now), queueID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.appendEventTx(ctx, tx, "run", &id, "run.finished", map[string]any{
			"status": string(domain.RunInfraError), "failure_fingerprint": "queue_lease_expired", "failure_class": "infra/lease_expired",
		}); err != nil {
			return err
		}
	}
	return nil
}
