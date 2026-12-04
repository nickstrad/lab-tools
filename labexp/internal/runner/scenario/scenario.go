// Package scenario orchestrates reliability tests in an explicitly provisioned,
// run-owned environment.
package scenario

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

const (
	defaultReadyTimeout   = 3 * time.Minute
	defaultCleanupTimeout = 30 * time.Second
)

// ErrUnavailable indicates that no isolated environment provider is configured.
var ErrUnavailable = errors.New("isolated scenario environment is unavailable")

// Scope identifies the environment owned by one run. Namespace is a requested
// name, which a provider must reserve exclusively for this run before use.
type Scope struct {
	RunID           int64
	Namespace       string
	Resources       domain.ResourceSpec
	GracefulDrivers bool
}

// Backend reserves a fresh isolated environment. Providers must reject an
// existing namespace and return a session whenever partial setup leaves
// resources that need cleanup.
type Backend interface {
	Open(context.Context, Scope) (Session, error)
}

// Session operations are restricted to the isolated resources owned by the
// current run. Implementations must honor cancellation and deadlines.
type Session interface {
	Deploy(context.Context, domain.ScenarioSetup) error
	WaitReady(context.Context) error
	StartDrivers(context.Context, []domain.ScenarioDriver, io.Writer) error
	// ApplyFault returns a rollback callback for reversible changes, including
	// a partially applied operation that also returns an error.
	ApplyFault(context.Context, domain.ScenarioFault) (Rollback, error)
	// FinishDrivers ends the workload window gracefully and waits for exit
	// results. With no explicit duration, it waits for natural completion.
	FinishDrivers(ctx context.Context, gracefulStop bool) (map[string]int, error)
	CheckPromQL(context.Context, string) (bool, error)
	// StopDrivers stops any remaining drivers after successful or partial
	// startup. It must be safe to call after FinishDrivers.
	StopDrivers(context.Context) error
	Teardown(context.Context) error
}

// Rollback reverses a change in the isolated environment. It must be safe to
// retry after a partial failure.
type Rollback func(context.Context) error

// Options configures the environment provider and independent cleanup deadline.
type Options struct {
	Backend        Backend
	CleanupTimeout time.Duration
}

type Runner struct {
	backend        Backend
	cleanupTimeout time.Duration
	waitUntil      func(context.Context, time.Time) error
}

func New(opts Options) *Runner {
	cleanupTimeout := opts.CleanupTimeout
	if cleanupTimeout <= 0 {
		cleanupTimeout = defaultCleanupTimeout
	}
	return &Runner{
		backend:        opts.Backend,
		cleanupTimeout: cleanupTimeout,
		waitUntil:      waitUntil,
	}
}

func (*Runner) Backend() domain.Backend { return domain.BackendK8sScenario }

var _ runner.Runner = (*Runner)(nil)

type incident struct {
	Namespace  string           `json:"namespace"`
	Status     domain.RunStatus `json:"status"`
	Events     []event          `json:"events"`
	DriverExit map[string]int   `json:"driver_exit,omitempty"`
	Error      string           `json:"error,omitempty"`
}

type event struct {
	Phase  string `json:"phase"`
	Name   string `json:"name,omitempty"`
	Offset string `json:"offset,omitempty"`
	OK     bool   `json:"ok"`
}

// Execute records the lifecycle and final result, then honors the configured
// environment retention policy. Driver shutdown and fault rollback run on every
// terminal path.
func (r *Runner) Execute(ctx context.Context, req runner.Request) (runner.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := req.Validate(r.Backend()); err != nil {
		return runner.Result{}, err
	}
	if r.backend == nil {
		return runner.Result{}, ErrUnavailable
	}
	if req.Repo.Slug.IsZero() || req.Experiment.Slug.IsZero() {
		return runner.Result{}, fmt.Errorf("%w: repo and experiment slugs are required", runner.ErrInvalidRequest)
	}
	spec := req.Experiment.Spec.Scenario.Clone()
	if len(spec.Namespace) > 63 || strings.HasSuffix(spec.Namespace, "-") {
		return runner.Result{}, fmt.Errorf("%w: scenario namespace must be a DNS label", runner.ErrInvalidRequest)
	}
	timeout, err := seconds(req.Experiment.Spec.Resources.TimeoutSec)
	if err != nil {
		return runner.Result{}, err
	}
	readyTimeout, err := seconds(spec.Setup.WaitReadyTimeoutSec)
	if err != nil {
		return runner.Result{}, err
	}
	if readyTimeout == 0 {
		readyTimeout = defaultReadyTimeout
	}
	if req.Duration > 0 && req.Duration >= timeout {
		return runner.Result{}, fmt.Errorf("%w: scenario duration must leave time for setup and verification", runner.ErrInvalidRequest)
	}
	timeline, err := schedule(spec.Faults, req.Duration)
	if err != nil {
		return runner.Result{}, err
	}
	if err := renderDrivers(spec.Drivers, req); err != nil {
		return runner.Result{}, fmt.Errorf("%w: render scenario drivers: %w", runner.ErrInvalidRequest, err)
	}
	spec.Setup.ManifestPath = setupPath(req.Repo.LocalPath, spec.Setup.ManifestPath)
	spec.Setup.KustomizeRef = setupPath(req.Repo.LocalPath, spec.Setup.KustomizeRef)
	start := time.Now()
	// Scenario drivers are not rewritten, so only always/none are known here.
	assertState := domain.AssertionsStateFor(req.Experiment.Spec, r.Backend())
	manifest := runner.ArtifactManifest{
		SchemaVersion: runner.EvidenceSchemaVersion,
		RunID:         req.RunID,
		Cycle:         req.Cycle,
		CyclePosition: req.CyclePosition,
		RepoSlug:      req.Repo.Slug.String(),
		Experiment:    req.Experiment.Slug.String(),
		Kind:          req.Experiment.Kind,
		Backend:       r.Backend(),
		SeedMode:      req.Experiment.SeedMode,
		SeedBase:      req.SeedBase,
		SeedCount:     req.SeedCount,
		Duration:      runner.FormatDuration(req.Duration),
		Argv:          []string{},
		Spec:          req.Experiment.Spec,
		StartedAt:     start.UTC().Format(time.RFC3339Nano),

		AssertionsMode: assertState.Mode,
		AssertionsOn:   assertState.On,
	}
	if err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "manifest.json"), manifest); err != nil {
		return runner.Result{}, fmt.Errorf("write scenario manifest: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(req.ArtifactDir, "stdout.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return runner.Result{}, fmt.Errorf("open scenario log: %w", err)
	}
	output := runner.NewBoundedBuffer(0, log, runner.DefaultMaxLogFileBytes, req.LogStream)
	execution := runState{
		report: incident{Namespace: spec.Namespace, Events: []event{}},
		active: make(map[int]Rollback),
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	runErr := execution.run(runCtx, r, req, spec, readyTimeout, timeline, output)
	status := execution.status(runCtx, runErr)
	cancel()
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), r.cleanupTimeout)
	cleanupErr := execution.cleanup(cleanupCtx, spec.Teardown, status)
	cleanupCancel()
	evidenceErr := errors.Join(output.Err(), log.Close())
	if status == domain.RunPassed && errors.Join(cleanupErr, evidenceErr) != nil {
		status = domain.RunInfraError
	}
	execution.report.Status = status
	execution.report.Error = errorDetail(errors.Join(runErr, cleanupErr, evidenceErr))
	return writeResult(req, start, execution, output.FileTruncated())
}

func setupPath(repoPath, path string) string {
	if repoPath != "" && path != "" && !filepath.IsAbs(path) {
		return filepath.Join(repoPath, path)
	}
	return path
}

func renderDrivers(drivers []domain.ScenarioDriver, req runner.Request) error {
	seed := req.SeedBase
	if seed == nil {
		seed = &req.RunID
	}
	vars := runner.TemplateVars{
		Seed: seed, SeedBase: req.SeedBase, SeedCount: req.SeedCount,
		Duration: runner.FormatDuration(req.Duration), ArtifactDir: req.ArtifactDir,
		WorkDir: req.Repo.LocalPath,
	}
	for i := range drivers {
		driver := &drivers[i]
		argv, err := runner.RenderArgv(driver.Argv, vars, nil)
		if err != nil {
			return fmt.Errorf("driver %q: %w", driver.Name, err)
		}
		env, err := runner.RenderEnv(driver.Env, vars, nil)
		if err != nil {
			return fmt.Errorf("driver %q: %w", driver.Name, err)
		}
		if strings.TrimSpace(argv[0]) == "" {
			return fmt.Errorf("driver %q rendered an empty executable", driver.Name)
		}
		driver.Argv, driver.Env = argv, env
	}
	return nil
}

func seconds(value int) (time.Duration, error) {
	if int64(value) > math.MaxInt64/int64(time.Second) {
		return 0, fmt.Errorf("%w: scenario timeout exceeds supported duration", runner.ErrInvalidRequest)
	}
	return time.Duration(value) * time.Second, nil
}

func errorDetail(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) > domain.MaxTextLen {
		msg = msg[:domain.MaxTextLen]
	}
	return strings.ToValidUTF8(msg, "")
}

func writeResult(req runner.Request, start time.Time, state runState, truncated bool) (runner.Result, error) {
	finish := time.Now()
	status := state.report.Status
	parsed := domain.ParseResult{}
	if status == domain.RunPassed {
		parsed.SeedsPassed = 1
	}
	if status == domain.RunFailed {
		parsed.SeedsFailed = 1
		parsed.FailureFingerprint = state.fingerprint
	}
	resource := domain.RunResource{
		RunID: req.RunID, WallMS: finish.Sub(start).Milliseconds(), RecordedAt: finish.UTC(),
	}
	incidentErr := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "scenario.json"), state.report)
	if bytes, err := runner.DirSizeBytes(req.ArtifactDir); err == nil {
		resource.DiskWrittenBytes = bytes
	}
	result := runner.Result{
		Status: status, Parsed: parsed, Resource: resource,
		StartedAt: start.UTC(), FinishedAt: finish.UTC(),
	}
	finalAssert := domain.AssertionsStateFor(req.Experiment.Spec, domain.BackendK8sScenario)
	resultErr := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "result.json"), runner.ArtifactResult{
		SchemaVersion: runner.EvidenceSchemaVersion, RunID: req.RunID, Cycle: req.Cycle, CyclePosition: req.CyclePosition, Status: status,
		SeedsPassed: parsed.SeedsPassed, SeedsFailed: parsed.SeedsFailed,
		FailureFingerprint: parsed.FailureFingerprint, Resources: resource,
		StartedAt: start.UTC().Format(time.RFC3339Nano), FinishedAt: finish.UTC().Format(time.RFC3339Nano),
		DurationMS: resource.WallMS, StdoutTruncated: truncated, Error: state.report.Error,
		AssertionsMode: finalAssert.Mode, AssertionsOn: finalAssert.On,
	})
	if err := errors.Join(incidentErr, resultErr); err != nil {
		return result, fmt.Errorf("persist scenario evidence: %w", err)
	}
	return result, nil
}

func waitUntil(ctx context.Context, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(at) {
		return nil
	}
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
