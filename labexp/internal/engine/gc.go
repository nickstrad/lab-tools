package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// Default retention and disk budget thresholds for artifact GC.
const (
	DefaultSuccessRetentionDays       = 14
	DefaultFailureRetentionDays       = 90
	DefaultGCMaxBytes           int64 = 10 << 30 // 10 GiB
)

// GCOpts configures artifact garbage collection.
type GCOpts struct {
	DryRun               bool
	SuccessRetentionDays int
	FailureRetentionDays int
	MaxBytes             int64
	BackupHook           func(ctx context.Context, artifactDir string) error
}

// GCAction describes the decision taken for one run's artifact directory.
type GCAction struct {
	RunID              int64            `json:"run_id"`
	Status             domain.RunStatus `json:"status"`
	ArtifactDir        string           `json:"artifact_dir"`
	Action             string           `json:"action"` // "pruned_success", "pruned_failure", "preserved_unique_fingerprint"
	BytesFreed         int64            `json:"bytes_freed"`
	FailureFingerprint string           `json:"failure_fingerprint,omitempty"`
	BackedUp           bool             `json:"backed_up,omitempty"`
}

// GCReport summarizes a GC pass.
type GCReport struct {
	DryRun                  bool       `json:"dry_run"`
	ScannedRuns             int        `json:"scanned_runs"`
	PrunedSuccessRuns       int        `json:"pruned_success_runs"`
	PrunedFailureRuns       int        `json:"pruned_failure_runs"`
	PreservedUniqueFailures int        `json:"preserved_unique_failures"`
	BackedUpRuns            int        `json:"backed_up_runs"`
	BytesBefore             int64      `json:"bytes_before"`
	BytesFreed              int64      `json:"bytes_freed"`
	BytesAfter              int64      `json:"bytes_after"`
	OrphanDirsRemoved       int        `json:"orphan_dirs_removed"`
	OrphanBytesFreed        int64      `json:"orphan_bytes_freed"`
	Actions                 []GCAction `json:"actions"`
}

type gcRunEntry struct {
	run        domain.Run
	refTime    time.Time
	isFailure  bool
	totalBytes int64
	bulkyBytes int64
	pruned     bool
}

var bulkyRelativeNames = []string{"stdout.log", "stderr.log", "artifacts"}

// GC prunes bulky artifacts (stdout.log, stderr.log, artifacts/) while
// preserving result.json, manifest.json, and all SQLite rows.
//
// Policy:
//   - Passed runs older than SuccessRetentionDays have bulky files pruned.
//   - Failed runs are retained up to FailureRetentionDays.
//   - The last remaining run on disk for any unique non-empty
//     FailureFingerprint is NEVER silently pruned.
//   - If BackupHook is set, it is invoked before pruning any aged/over-cap
//     failure run; if BackupHook returns an error, that run is NOT pruned.
//   - If total artifact bytes still exceed MaxBytes, oldest remaining passed
//     runs are pruned first, followed by oldest non-unique failure runs.
func (e *Engine) GC(ctx context.Context, opts GCOpts) (GCReport, error) {
	if opts.SuccessRetentionDays < 0 {
		return GCReport{}, fmt.Errorf("%w: success_retention_days must be >= 0", domain.ErrInvalid)
	}
	if opts.FailureRetentionDays < 0 {
		return GCReport{}, fmt.Errorf("%w: failure_retention_days must be >= 0", domain.ErrInvalid)
	}
	if opts.MaxBytes < 0 {
		return GCReport{}, fmt.Errorf("%w: max_bytes must be >= 0", domain.ErrInvalid)
	}
	if opts.SuccessRetentionDays == 0 {
		opts.SuccessRetentionDays = DefaultSuccessRetentionDays
	}
	if opts.FailureRetentionDays == 0 {
		opts.FailureRetentionDays = DefaultFailureRetentionDays
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = DefaultGCMaxBytes
	}

	report := GCReport{
		DryRun:  opts.DryRun,
		Actions: []GCAction{},
	}

	runs, err := e.st.ListRuns(ctx, store.RunFilter{})
	if err != nil {
		return report, err
	}

	now := e.now()
	successCutoff := now.Add(-time.Duration(opts.SuccessRetentionDays) * 24 * time.Hour)
	failureCutoff := now.Add(-time.Duration(opts.FailureRetentionDays) * 24 * time.Hour)

	entries := make([]gcRunEntry, 0, len(runs))
	fpCounts := make(map[string]int)

	for _, r := range runs {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if !r.Status.Terminal() {
			continue
		}
		if !isWithinDir(e.cfg.ArtifactRoot, r.ArtifactDir) {
			continue
		}
		info, err := os.Stat(r.ArtifactDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return report, fmt.Errorf("gc stat %q: %w", r.ArtifactDir, err)
		}
		if !info.IsDir() {
			continue
		}

		totalBytes, err := runner.DirSizeBytes(r.ArtifactDir)
		if err != nil {
			return report, err
		}
		bulkyBytes, err := measureBulkyBytes(r.ArtifactDir)
		if err != nil {
			return report, err
		}

		refTime := r.StartedAt
		if r.FinishedAt != nil {
			refTime = *r.FinishedAt
		}
		isFailure := isFailureStatus(r.Status, r.FailureFingerprint)
		if isFailure && r.FailureFingerprint != "" && bulkyBytes > 0 {
			fpCounts[r.FailureFingerprint]++
		}

		report.ScannedRuns++
		report.BytesBefore += totalBytes
		entries = append(entries, gcRunEntry{
			run:        r,
			refTime:    refTime,
			isFailure:  isFailure,
			totalBytes: totalBytes,
			bulkyBytes: bulkyBytes,
		})
	}

	// Process oldest runs first so newer runs (including the newest
	// representative of each unique failure fingerprint) are naturally kept.
	slices.SortFunc(entries, func(a, b gcRunEntry) int {
		if !a.refTime.Equal(b.refTime) {
			if a.refTime.Before(b.refTime) {
				return -1
			}
			return 1
		}
		if a.run.ID < b.run.ID {
			return -1
		}
		if a.run.ID > b.run.ID {
			return 1
		}
		return 0
	})

	// Helper to prune bulky files for one entry.
	pruneEntry := func(ent *gcRunEntry) error {
		if ent.pruned || ent.bulkyBytes <= 0 {
			return nil
		}

		if ent.isFailure {
			fp := ent.run.FailureFingerprint
			if fp != "" && fpCounts[fp] <= 1 {
				report.PreservedUniqueFailures++
				report.Actions = append(report.Actions, GCAction{
					RunID:              ent.run.ID,
					Status:             ent.run.Status,
					ArtifactDir:        ent.run.ArtifactDir,
					Action:             "preserved_unique_fingerprint",
					FailureFingerprint: fp,
				})
				ent.pruned = true // mark visited so size-cap pass does not double-count
				return nil
			}

			backedUp := false
			if opts.BackupHook != nil && !opts.DryRun {
				if err := opts.BackupHook(ctx, ent.run.ArtifactDir); err != nil {
					return fmt.Errorf("gc backup hook for run %d (%s): %w", ent.run.ID, ent.run.ArtifactDir, err)
				}
				backedUp = true
				report.BackedUpRuns++
			}

			if !opts.DryRun {
				if err := removeBulkyFiles(ent.run.ArtifactDir); err != nil {
					return fmt.Errorf("gc prune failure run %d: %w", ent.run.ID, err)
				}
			}
			if fp != "" {
				fpCounts[fp]--
				domain.Assert(fpCounts[fp] >= 1, "GC must never delete the last unique failure fingerprint")
			}

			ent.pruned = true
			report.PrunedFailureRuns++
			report.BytesFreed += ent.bulkyBytes
			report.Actions = append(report.Actions, GCAction{
				RunID:              ent.run.ID,
				Status:             ent.run.Status,
				ArtifactDir:        ent.run.ArtifactDir,
				Action:             "pruned_failure",
				BytesFreed:         ent.bulkyBytes,
				FailureFingerprint: fp,
				BackedUp:           backedUp,
			})
			return nil
		}

		// Non-failure run: prune bulky logs/artifacts, preserving result.json & manifest.json.
		if !opts.DryRun {
			if err := removeBulkyFiles(ent.run.ArtifactDir); err != nil {
				return fmt.Errorf("gc prune success run %d: %w", ent.run.ID, err)
			}
		}
		ent.pruned = true
		report.PrunedSuccessRuns++
		report.BytesFreed += ent.bulkyBytes
		report.Actions = append(report.Actions, GCAction{
			RunID:       ent.run.ID,
			Status:      ent.run.Status,
			ArtifactDir: ent.run.ArtifactDir,
			Action:      "pruned_success",
			BytesFreed:  ent.bulkyBytes,
		})
		return nil
	}

	// Pass 1: age-based retention.
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		ent := &entries[i]
		if ent.bulkyBytes <= 0 {
			continue
		}
		if !ent.isFailure && ent.refTime.Before(successCutoff) {
			if err := pruneEntry(ent); err != nil {
				return report, err
			}
		} else if ent.isFailure && ent.refTime.Before(failureCutoff) {
			if err := pruneEntry(ent); err != nil {
				return report, err
			}
		}
	}

	// Pass 2: MaxBytes cap — prune oldest remaining passed runs first.
	for i := range entries {
		if report.BytesBefore-report.BytesFreed <= opts.MaxBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return report, err
		}
		ent := &entries[i]
		if ent.pruned || ent.bulkyBytes <= 0 || ent.isFailure {
			continue
		}
		if err := pruneEntry(ent); err != nil {
			return report, err
		}
	}

	// Pass 3: MaxBytes cap — prune oldest remaining non-unique failure runs if still over cap.
	for i := range entries {
		if report.BytesBefore-report.BytesFreed <= opts.MaxBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return report, err
		}
		ent := &entries[i]
		if ent.pruned || ent.bulkyBytes <= 0 || !ent.isFailure {
			continue
		}
		if err := pruneEntry(ent); err != nil {
			return report, err
		}
	}

	if err := e.sweepOrphanRunDirs(ctx, runs, now, opts.DryRun, &report); err != nil {
		return report, err
	}

	report.BytesAfter = report.BytesBefore - report.BytesFreed
	if report.BytesAfter < 0 {
		report.BytesAfter = 0
	}
	domain.Assert(report.BytesFreed >= 0 && report.BytesAfter >= 0, "GC byte accounting non-negative")

	if !opts.DryRun {
		if _, err := e.st.AppendEvent(ctx, domain.Event{
			EntityType: "gc",
			EventType:  "gc.completed",
			PayloadJSON: domain.EncodePayload(map[string]any{
				"scanned_runs":              report.ScannedRuns,
				"pruned_success_runs":       report.PrunedSuccessRuns,
				"pruned_failure_runs":       report.PrunedFailureRuns,
				"preserved_unique_failures": report.PreservedUniqueFailures,
				"backed_up_runs":            report.BackedUpRuns,
				"bytes_freed":               report.BytesFreed,
				"bytes_after":               report.BytesAfter,
				"orphan_dirs_removed":       report.OrphanDirsRemoved,
				"orphan_bytes_freed":        report.OrphanBytesFreed,
			}),
		}); err != nil {
			e.logger.Warn("failed to append gc.completed event", "err", err)
		}
	}

	return report, nil
}

func isFailureStatus(status domain.RunStatus, fp string) bool {
	switch status {
	case domain.RunFailed, domain.RunInfraError, domain.RunIncomplete:
		return true
	default:
		return fp != ""
	}
}

func isWithinDir(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	cleanRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return false
	}
	cleanTarget, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}

func measureBulkyBytes(artifactDir string) (int64, error) {
	var total int64
	for _, name := range bulkyRelativeNames {
		p := filepath.Join(artifactDir, name)
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("stat %q: %w", p, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			sz, err := runner.DirSizeBytes(p)
			if err != nil {
				return 0, err
			}
			total += sz
		} else if info.Size() > 0 {
			total += info.Size()
		}
	}
	return total, nil
}

func removeBulkyFiles(artifactDir string) error {
	for _, name := range bulkyRelativeNames {
		p := filepath.Join(artifactDir, name)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %q: %w", p, err)
		}
	}
	return nil
}
