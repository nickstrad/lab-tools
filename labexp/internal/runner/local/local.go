// Package local implements the host-process Runner backend for labexp with
// strict argv execution, optional writable workspace isolation, optional
// systemd-run --user --scope cgroup v2 capping, rusage/procfs resource
// measurement, atomic evidence files, and leak-free process-group cancellation.
package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

const (
	defaultKillGracePeriod = 2 * time.Second
	defaultQuitGracePeriod = 5 * time.Second
	defaultSampleInterval  = 100 * time.Millisecond
	gitProbeTimeout        = 3 * time.Second
	toolchainProbeTimeout  = 2 * time.Second
)

// Options configures a local host-process Runner.
type Options struct {
	// Parser parses bounded subprocess outputs into a domain.ParseResult.
	// Defaults to runner.DefaultOutputParser.
	Parser runner.OutputParser
	// Renderer substitutes allowlisted template placeholders into argv/env.
	// Defaults to runner.DefaultTemplateRenderer.
	Renderer runner.TemplateRenderer
	// Logger receives structured diagnostics (never written to stdout).
	// Defaults to slog.New(slog.DiscardHandler).
	Logger *slog.Logger
	// UseSystemdCgroups wraps child execution in `systemd-run --user --scope`
	// with MemoryMax and CPUQuota limits on Linux when available.
	UseSystemdCgroups bool
	// RequireSystemd causes Execute to fail with runner.ErrSystemdUnavailable
	// instead of falling back when UseSystemdCgroups is true and systemd-run
	// is unavailable.
	RequireSystemd bool
	// MaxMemoryOutput caps in-memory capture per stream (stdout/stderr).
	// Defaults to runner.DefaultMaxMemoryOutput.
	MaxMemoryOutput int64
	// MaxLogFileBytes caps stdout.log and stderr.log size per stream.
	// Defaults to runner.DefaultMaxLogFileBytes.
	MaxLogFileBytes int64
	// KillGracePeriod is the wait between SIGTERM and SIGKILL on cancellation
	// or timeout. Defaults to 2s.
	KillGracePeriod time.Duration
	// QuitGracePeriod is how long a process group that hit its timeoutSec gets
	// after SIGQUIT (Go dumps every goroutine stack on it) before SIGKILL.
	// Defaults to 5s.
	QuitGracePeriod time.Duration
	// SampleInterval is the Linux /proc/<pid>/status polling period.
	// Defaults to 100ms.
	SampleInterval time.Duration
	// WorkTempRoot overrides the parent directory for WritableWorkspace temp
	// directories. Defaults to os.TempDir().
	WorkTempRoot string
	// SystemdLookPath optionally overrides exec.LookPath("systemd-run") in tests.
	SystemdLookPath func(string) (string, error)
	// Now optionally overrides time.Now in tests.
	Now func() time.Time
}

// Runner executes experiments as local host subprocesses.
type Runner struct {
	opts   Options
	logger *slog.Logger
	now    func() time.Time
}

var _ runner.Runner = (*Runner)(nil)

// New constructs a local Runner with safe defaults applied for omitted options.
func New(opts Options) *Runner {
	if opts.Parser == nil {
		opts.Parser = runner.DefaultOutputParser
	}
	if opts.Renderer == nil {
		opts.Renderer = runner.DefaultTemplateRenderer
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.MaxMemoryOutput <= 0 {
		opts.MaxMemoryOutput = runner.DefaultMaxMemoryOutput
	}
	if opts.MaxLogFileBytes <= 0 {
		opts.MaxLogFileBytes = runner.DefaultMaxLogFileBytes
	}
	if opts.KillGracePeriod <= 0 {
		opts.KillGracePeriod = defaultKillGracePeriod
	}
	if opts.QuitGracePeriod <= 0 {
		opts.QuitGracePeriod = defaultQuitGracePeriod
	}
	if opts.SampleInterval <= 0 {
		opts.SampleInterval = defaultSampleInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Runner{
		opts:   opts,
		logger: opts.Logger,
		now:    opts.Now,
	}
}

// Backend reports domain.BackendLocal.
func (r *Runner) Backend() domain.Backend {
	return domain.BackendLocal
}

// Execute runs the requested experiment locally, persists manifest.json,
// stdout.log, stderr.log, exported artifacts, and atomic result.json, and
// guarantees zero orphaned subprocesses on cancellation or timeout.
func (r *Runner) Execute(ctx context.Context, req runner.Request) (runner.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := req.Validate(domain.BackendLocal); err != nil {
		return runner.Result{}, err
	}

	startedAt := r.now().UTC()

	if err := os.MkdirAll(req.ArtifactDir, 0o750); err != nil {
		return runner.Result{}, fmt.Errorf("create artifact dir %q: %w", req.ArtifactDir, err)
	}
	if err := os.MkdirAll(filepath.Join(req.ArtifactDir, "artifacts"), 0o750); err != nil {
		return runner.Result{}, fmt.Errorf("create artifacts subdir: %w", err)
	}

	cmdSpec := req.Experiment.Spec.Command.Clone()
	assertState, err := runner.ApplyAssertions(req.Experiment.Spec, &cmdSpec)
	if err != nil {
		return runner.Result{}, err
	}
	workDir, copyRoot, cleanupWorkspace, err := prepareWorkspace(req.Repo, cmdSpec, r.opts.WorkTempRoot)
	if err != nil {
		return runner.Result{}, fmt.Errorf("prepare workspace: %w", err)
	}
	defer func() {
		if cerr := cleanupWorkspace(); cerr != nil {
			r.logger.Warn("failed to clean up writable workspace",
				"component", "local-runner",
				"run_id", req.RunID,
				"error", cerr,
			)
		}
	}()

	manifestVars := buildManifestVars(req, workDir)
	resolvedManifestArgv, err := runner.RenderArgv(cmdSpec.Argv, manifestVars, r.opts.Renderer)
	if err != nil {
		return runner.Result{}, fmt.Errorf("resolve manifest argv: %w", err)
	}
	// Validate command.env templates up front as well.
	if _, err := runner.RenderEnv(cmdSpec.Env, manifestVars, r.opts.Renderer); err != nil {
		return runner.Result{}, fmt.Errorf("resolve manifest env: %w", err)
	}

	gitCommit := req.Identity.ArtifactCommit
	if gitCommit == "" {
		gitCommit = probeGitCommit(ctx, req.Repo.LocalPath)
	}
	toolchain := probeToolchain(ctx)

	manifest := runner.ArtifactManifest{
		SchemaVersion: runner.EvidenceSchemaVersion,
		RunID:         req.RunID,
		Cycle:         req.Cycle,
		CyclePosition: req.CyclePosition,
		RepoSlug:      req.Repo.Slug.String(),
		Experiment:    req.Experiment.Slug.String(),
		Kind:          req.Experiment.Kind,
		Backend:       domain.BackendLocal,
		SeedMode:      req.Experiment.SeedMode,
		SeedBase:      cloneInt64Ptr(req.SeedBase),
		SeedCount:     cloneInt64Ptr(req.SeedCount),
		Duration:      runner.FormatDuration(req.Duration),
		GitCommit:     gitCommit,
		Toolchain:     toolchain,
		Argv:          slices.Clone(resolvedManifestArgv),
		Spec:          req.Experiment.Spec.Clone(),
		StartedAt:     domain.FormatTime(startedAt),
		RunIdentity:   req.Identity,

		AssertionsMode: assertState.Mode,
		AssertionsOn:   assertState.On,
	}
	if err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "manifest.json"), manifest); err != nil {
		return runner.Result{}, fmt.Errorf("write manifest.json: %w", err)
	}

	stdoutFile, err := os.OpenFile(filepath.Join(req.ArtifactDir, "stdout.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return runner.Result{}, fmt.Errorf("open stdout.log: %w", err)
	}
	stderrFile, err := os.OpenFile(filepath.Join(req.ArtifactDir, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = stdoutFile.Close()
		return runner.Result{}, fmt.Errorf("open stderr.log: %w", err)
	}

	var logMirror io.Writer
	if req.LogStream != nil {
		logMirror = runner.NewSyncWriter(req.LogStream)
	}
	stdoutBuf := runner.NewBoundedBuffer(r.opts.MaxMemoryOutput, stdoutFile, r.opts.MaxLogFileBytes, logMirror)
	stderrBuf := runner.NewBoundedBuffer(r.opts.MaxMemoryOutput, stderrFile, r.opts.MaxLogFileBytes, logMirror)

	timeout := time.Duration(req.Experiment.Spec.Resources.TimeoutSec) * time.Second
	runCtx, cancelRun := context.WithTimeout(ctx, timeout)
	defer cancelRun()

	var execRes execSummary
	if req.Experiment.SeedMode == domain.SeedModeLoop {
		execRes = r.executeLoop(ctx, runCtx, req, cmdSpec, workDir, stdoutBuf, stderrBuf)
	} else {
		execRes = r.executeSingle(ctx, runCtx, req, cmdSpec, workDir, manifestVars, stdoutBuf, stderrBuf)
	}

	// Close log files cleanly before measuring artifact disk usage.
	if err := stdoutFile.Close(); err != nil {
		r.logger.Warn("failed closing stdout.log", "component", "local-runner", "run_id", req.RunID, "error", err)
	}
	if err := stderrFile.Close(); err != nil {
		r.logger.Warn("failed closing stderr.log", "component", "local-runner", "run_id", req.RunID, "error", err)
	}
	if err := stdoutBuf.Err(); err != nil {
		r.logger.Warn("stdout.log write error", "component", "local-runner", "run_id", req.RunID, "error", err)
	}
	if err := stderrBuf.Err(); err != nil {
		r.logger.Warn("stderr.log write error", "component", "local-runner", "run_id", req.RunID, "error", err)
	}

	// Always preserve requested ExportPaths before removing temporary workspace,
	// even when the experiment failed, timed out, or was canceled.
	if err := exportArtifacts(workDir, copyRoot, req.ArtifactDir, cmdSpec.ExportPaths); err != nil {
		r.logger.Warn("failed to export artifacts",
			"component", "local-runner",
			"run_id", req.RunID,
			"error", err,
		)
		if execRes.errDetail == "" {
			execRes.errDetail = fmt.Sprintf("export artifacts: %v", err)
		}
	}

	finishedAt := r.now().UTC()
	if finishedAt.Before(startedAt) {
		finishedAt = startedAt
	}
	wallMS := finishedAt.Sub(startedAt).Milliseconds()
	if wallMS < 0 {
		wallMS = 0
	}

	diskWritten, err := runner.DirSizeBytes(req.ArtifactDir)
	if err != nil {
		r.logger.Warn("failed measuring artifact disk size", "component", "local-runner", "run_id", req.RunID, "error", err)
		diskWritten = stdoutBuf.FileBytesWritten() + stderrBuf.FileBytesWritten()
	}

	res := runner.Result{
		Status:       execRes.status,
		ExitCode:     execRes.exitCode,
		Signal:       execRes.signal,
		GitCommit:    gitCommit,
		Toolchain:    toolchain,
		ResolvedArgv: slices.Clone(resolvedManifestArgv),
		Parsed:       execRes.parsed.Clone(),
		Resource: domain.RunResource{
			RunID:            req.RunID,
			WallMS:           wallMS,
			CPUUserMS:        execRes.cpuUserMS,
			CPUSysMS:         execRes.cpuSysMS,
			PeakRSSBytes:     execRes.peakRSSBytes,
			DiskWrittenBytes: diskWritten,
			OOMKilled:        execRes.oomKilled,
			RecordedAt:       finishedAt,
		},
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
	}

	// Internal postconditions: terminal status, monotonic timestamps, non-negative resources.
	domain.Assert(res.Status.Terminal(), "local runner must return a terminal RunStatus")
	domain.Assert(!res.FinishedAt.Before(res.StartedAt), "finished_at must not precede started_at")
	domain.Assert(res.Resource.WallMS >= 0 && res.Resource.CPUUserMS >= 0 && res.Resource.CPUSysMS >= 0 &&
		res.Resource.PeakRSSBytes >= 0 && res.Resource.DiskWrittenBytes >= 0,
		"local runner resource measurements must be non-negative")

	artResult := runner.ArtifactResult{
		SchemaVersion:      runner.EvidenceSchemaVersion,
		RunID:              req.RunID,
		Cycle:              req.Cycle,
		CyclePosition:      req.CyclePosition,
		Status:             res.Status,
		ExitCode:           cloneIntPtr(res.ExitCode),
		Signal:             res.Signal,
		SeedsPassed:        res.Parsed.SeedsPassed,
		SeedsFailed:        res.Parsed.SeedsFailed,
		SeedsSkipped:       res.Parsed.SeedsSkipped,
		FailureFingerprint: res.Parsed.FailureFingerprint,
		FailureClass:       res.Parsed.FailureClass,
		ReplayCmd:          res.Parsed.ReplayCmd,
		FailedSeeds:        slices.Clone(res.Parsed.FailedSeeds),
		Metrics:            cloneMetrics(res.Parsed.Metrics),
		Resources:          res.Resource,
		StartedAt:          domain.FormatTime(res.StartedAt),
		FinishedAt:         domain.FormatTime(res.FinishedAt),
		DurationMS:         wallMS,
		StdoutTruncated:    stdoutBuf.Truncated() || stdoutBuf.FileTruncated(),
		StderrTruncated:    stderrBuf.Truncated() || stderrBuf.FileTruncated(),
		Error:              execRes.errDetail,
		RunIdentity:        req.Identity,

		AssertionsMode: assertState.Mode,
		AssertionsOn:   assertState.On,
	}
	if err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "result.json"), artResult); err != nil {
		return res, fmt.Errorf("write result.json: %w", err)
	}

	return res, nil
}

type execSummary struct {
	status       domain.RunStatus
	exitCode     *int
	signal       string
	parsed       domain.ParseResult
	cpuUserMS    int64
	cpuSysMS     int64
	peakRSSBytes int64
	oomKilled    bool
	errDetail    string
}

type singleInvocation struct {
	exitCode       *int
	signal         string
	cpuUserMS      int64
	cpuSysMS       int64
	peakRSSBytes   int64
	oomKilled      bool
	killedByCancel bool
	timedOut       bool // killedByCancel because the run's deadline passed
	startErr       error
}

func (r *Runner) executeSingle(
	parentCtx, runCtx context.Context,
	req runner.Request,
	cmdSpec domain.CommandSpec,
	workDir string,
	vars runner.TemplateVars,
	stdoutBuf, stderrBuf *runner.BoundedBuffer,
) execSummary {
	var summary execSummary
	if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
		summary.status = status
		return summary
	}

	resolvedArgv, err := runner.RenderArgv(cmdSpec.Argv, vars, r.opts.Renderer)
	if err != nil {
		summary.status = domain.RunInfraError
		summary.errDetail = err.Error()
		summary.parsed = infraResult("template", "template_error")
		return summary
	}
	resolvedEnv, err := runner.RenderEnv(cmdSpec.Env, vars, r.opts.Renderer)
	if err != nil {
		summary.status = domain.RunInfraError
		summary.errDetail = err.Error()
		summary.parsed = infraResult("template", "template_error")
		return summary
	}

	summaryPath := filepath.Join(req.ArtifactDir, "summary.json")
	_ = os.Remove(summaryPath)

	inv := r.execOne(runCtx, req, resolvedArgv, resolvedEnv, workDir, summaryPath, stdoutBuf, stderrBuf)
	summary.exitCode = inv.exitCode
	summary.signal = inv.signal
	summary.cpuUserMS = inv.cpuUserMS
	summary.cpuSysMS = inv.cpuSysMS
	summary.peakRSSBytes = inv.peakRSSBytes
	summary.oomKilled = inv.oomKilled

	if inv.killedByCancel {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			if status == domain.RunIncomplete {
				summary.parsed = r.hardTimeout(cmdSpec.Parser, stdoutBuf, stderrBuf, inv, summaryPath)
			}
			return summary
		}
		summary.status = domain.RunCanceled
		return summary
	}
	if inv.startErr != nil {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			return summary
		}
		summary.status = domain.RunInfraError
		summary.errDetail = inv.startErr.Error()
		summary.parsed = infraResult("exec", "exec_start_error")
		return summary
	}

	code := -1
	if inv.exitCode != nil {
		code = *inv.exitCode
	}
	parsed, parseErr := r.opts.Parser(cmdSpec.Parser, stdoutBuf.Bytes(), stderrBuf.Bytes(), code, summaryPath)
	if parseErr != nil {
		summary.errDetail = fmt.Sprintf("parse output: %v", parseErr)
		summary.status = domain.RunInfraError
		summary.parsed = infraResult("parser", "parser_error")
		return summary
	}
	summary.parsed = parsed

	if code == 0 && summary.parsed.SeedsFailed == 0 {
		summary.status = domain.RunPassed
		return summary
	}
	summary.parsed = classifyParsed(cmdSpec.Parser, summary.parsed, inv, code)
	summary.status = domain.RunFailed
	if summary.parsed.FailureClass.IsInfra() {
		summary.status = domain.RunInfraError
	}
	if summary.parsed.ReplayCmd == "" {
		summary.parsed.ReplayCmd = runner.FormatReplayCmd(resolvedArgv, resolvedEnv)
	}
	return summary
}

// hardTimeout classifies a run killed by its own timeoutSec: the output is
// parsed (best effort) for the last running test and any failing seeds.
func (r *Runner) hardTimeout(kind domain.ParserKind, stdoutBuf, stderrBuf *runner.BoundedBuffer, inv singleInvocation, summaryPath string) domain.ParseResult {
	code := -1
	if inv.exitCode != nil {
		code = *inv.exitCode
	}
	parsed, _ := r.opts.Parser(kind, stdoutBuf.Bytes(), stderrBuf.Bytes(), code, summaryPath)
	return hardTimeoutResult(kind, parsed)
}

func (r *Runner) executeLoop(
	parentCtx, runCtx context.Context,
	req runner.Request,
	cmdSpec domain.CommandSpec,
	workDir string,
	stdoutBuf, stderrBuf *runner.BoundedBuffer,
) execSummary {
	domain.Assert(req.SeedBase != nil && req.SeedCount != nil, "loop mode requires non-nil seed range")
	base := *req.SeedBase
	count := *req.SeedCount

	var summary execSummary
	var anyFailed bool
	var lastExit *int
	var firstFailExit *int
	var firstFailSignal string

	summaryPath := filepath.Join(req.ArtifactDir, "summary.json")

	for i := int64(0); i < count; i++ {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			summary.exitCode = firstNonNilInt(firstFailExit, lastExit)
			summary.signal = firstFailSignal
			return summary
		}

		seed := base + i
		vars := runner.TemplateVars{
			Seed:        &seed,
			SeedBase:    req.SeedBase,
			SeedCount:   req.SeedCount,
			Duration:    runner.FormatDuration(req.Duration),
			ArtifactDir: req.ArtifactDir,
			WorkDir:     workDir,
		}
		iterArgv, err := runner.RenderArgv(cmdSpec.Argv, vars, r.opts.Renderer)
		if err != nil {
			summary.status = domain.RunInfraError
			summary.errDetail = err.Error()
			summary.parsed = infraResult("template", "template_error")
			return summary
		}
		iterEnv, err := runner.RenderEnv(cmdSpec.Env, vars, r.opts.Renderer)
		if err != nil {
			summary.status = domain.RunInfraError
			summary.errDetail = err.Error()
			summary.parsed = infraResult("template", "template_error")
			return summary
		}

		stdoutBuf.ResetMemory()
		stderrBuf.ResetMemory()
		_ = os.Remove(summaryPath)

		inv := r.execOne(runCtx, req, iterArgv, iterEnv, workDir, summaryPath, stdoutBuf, stderrBuf)
		summary.cpuUserMS += inv.cpuUserMS
		summary.cpuSysMS += inv.cpuSysMS
		if inv.peakRSSBytes > summary.peakRSSBytes {
			summary.peakRSSBytes = inv.peakRSSBytes
		}
		if inv.oomKilled {
			summary.oomKilled = true
		}
		if inv.exitCode != nil {
			lastExit = cloneIntPtr(inv.exitCode)
		}

		if inv.killedByCancel {
			summary.exitCode = firstNonNilInt(inv.exitCode, firstFailExit, lastExit)
			if inv.signal != "" {
				summary.signal = inv.signal
			} else {
				summary.signal = firstFailSignal
			}
			if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
				summary.status = status
				if status == domain.RunIncomplete {
					// The seed being run when the deadline hit is the failing one.
					hard := r.hardTimeout(cmdSpec.Parser, stdoutBuf, stderrBuf, inv, summaryPath)
					if hard.ReplayCmd == "" {
						hard.ReplayCmd = runner.FormatReplayCmd(iterArgv, iterEnv)
					}
					if len(hard.FailedSeeds) == 0 {
						hard.FailedSeeds = []domain.FailedSeed{{Seed: seed, ReplayCmd: hard.ReplayCmd}}
					}
					summary.parsed = mergeFailedSeeds(summary.parsed, hard)
				}
			} else {
				summary.status = domain.RunCanceled
			}
			return summary
		}
		if inv.startErr != nil {
			if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
				summary.status = status
				return summary
			}
			summary.status = domain.RunInfraError
			summary.errDetail = inv.startErr.Error()
			summary.parsed = infraResult("exec", "exec_start_error")
			return summary
		}

		code := -1
		if inv.exitCode != nil {
			code = *inv.exitCode
		}
		iterParsed, parseErr := r.opts.Parser(cmdSpec.Parser, stdoutBuf.Bytes(), stderrBuf.Bytes(), code, summaryPath)
		if parseErr != nil {
			if summary.errDetail == "" {
				summary.errDetail = fmt.Sprintf("seed %d parse output: %v", seed, parseErr)
			}
			summary.status = domain.RunInfraError
			summary.exitCode = cloneIntPtr(inv.exitCode)
			summary.parsed = infraResult("parser", "parser_error")
			return summary
		}
		if code != 0 || iterParsed.SeedsFailed > 0 {
			iterParsed = classifyParsed(cmdSpec.Parser, iterParsed, inv, code)
		}

		// Ensure each loop seed iteration accounts for at least 1 outcome if
		// the parser emitted zero counts.
		if iterParsed.SeedsPassed == 0 && iterParsed.SeedsFailed == 0 && iterParsed.SeedsSkipped == 0 {
			if code == 0 {
				iterParsed.SeedsPassed = 1
			} else {
				iterParsed.SeedsFailed = 1
			}
		} else if code != 0 && iterParsed.SeedsFailed == 0 {
			iterParsed.SeedsFailed = 1
		}

		summary.parsed.SeedsPassed += iterParsed.SeedsPassed
		summary.parsed.SeedsFailed += iterParsed.SeedsFailed
		summary.parsed.SeedsSkipped += iterParsed.SeedsSkipped
		mergeMetrics(&summary.parsed, iterParsed.Metrics)

		iterFailed := code != 0 || iterParsed.SeedsFailed > 0
		if iterFailed {
			anyFailed = true
			if firstFailExit == nil && inv.exitCode != nil {
				firstFailExit = cloneIntPtr(inv.exitCode)
			}
			if firstFailSignal == "" && inv.signal != "" {
				firstFailSignal = inv.signal
			}
			if iterParsed.ReplayCmd == "" {
				iterParsed.ReplayCmd = runner.FormatReplayCmd(iterArgv, iterEnv)
			}
			if summary.parsed.ReplayCmd == "" {
				summary.parsed.ReplayCmd = iterParsed.ReplayCmd
			}
			if summary.parsed.FailureFingerprint == "" {
				summary.parsed.FailureFingerprint = iterParsed.FailureFingerprint
				summary.parsed.FailureClass = iterParsed.FailureClass
			}
			if !iterParsed.FailureClass.IsInfra() {
				// A loop iteration is one seed: with no seed in the output it is
				// the failing seed.
				if len(iterParsed.FailedSeeds) == 0 {
					iterParsed.FailedSeeds = []domain.FailedSeed{{Seed: seed, ReplayCmd: iterParsed.ReplayCmd}}
				}
				summary.parsed = mergeFailedSeeds(summary.parsed, iterParsed)
			}
			if iterParsed.FailureClass.IsInfra() || req.StopOnFirstFailure {
				break
			}
		}
	}

	if anyFailed || summary.parsed.SeedsFailed > 0 {
		summary.status = domain.RunFailed
		if summary.parsed.FailureClass.IsInfra() {
			summary.status = domain.RunInfraError
		}
		summary.exitCode = firstNonNilInt(firstFailExit, lastExit)
		summary.signal = firstFailSignal
		return summary
	}

	zero := 0
	summary.status = domain.RunPassed
	summary.exitCode = firstNonNilInt(lastExit, &zero)
	return summary
}

func (r *Runner) execOne(
	runCtx context.Context,
	req runner.Request,
	argv []string,
	resolvedEnv map[string]string,
	workDir string,
	summaryPath string,
	stdoutBuf, stderrBuf *runner.BoundedBuffer,
) singleInvocation {
	if runCtx.Err() != nil {
		return singleInvocation{killedByCancel: true}
	}
	domain.Assert(len(argv) > 0, "execOne argv must be non-empty")

	execArgv := argv
	if r.opts.UseSystemdCgroups {
		wrapped, ok, err := wrapWithSystemd(
			r.opts.SystemdLookPath,
			argv,
			req.Experiment.Spec.Resources.MaxMemoryMB,
			req.Experiment.Spec.Resources.EstCPUMillis,
		)
		if ok {
			execArgv = wrapped
			r.logger.Debug("wrapping local execution with systemd-run cgroup scope",
				"component", "local-runner",
				"run_id", req.RunID,
				"max_memory_mb", req.Experiment.Spec.Resources.MaxMemoryMB,
				"est_cpu_millis", req.Experiment.Spec.Resources.EstCPUMillis,
			)
		} else if r.opts.RequireSystemd {
			return singleInvocation{startErr: err}
		} else {
			r.logger.Warn("systemd-run unavailable; falling back to direct local execution",
				"component", "local-runner",
				"run_id", req.RunID,
				"error", err,
			)
		}
	}

	cmd := exec.Command(execArgv[0], execArgv[1:]...)
	cmd.Dir = workDir
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf
	configureProcessGroup(cmd)

	envOverrides := make(map[string]string, len(resolvedEnv)+2)
	maps.Copy(envOverrides, resolvedEnv)
	envOverrides["LABEXP_ARTIFACT_DIR"] = req.ArtifactDir
	envOverrides["LABEXP_SUMMARY_PATH"] = summaryPath
	cmd.Env = mergeEnv(os.Environ(), envOverrides)

	if err := cmd.Start(); err != nil {
		return singleInvocation{startErr: fmt.Errorf("start %q: %w", execArgv[0], err)}
	}

	pgid := cmd.Process.Pid
	done := make(chan struct{})
	var sampled procSampleResult
	var killedByCancel, timedOut atomic.Bool
	var wg sync.WaitGroup

	// 1. Bounded procfs peak RSS & cgroup OOM sampler (Linux).
	wg.Add(1)
	go func() {
		defer wg.Done()
		sampleProcessResources(pgid, r.opts.SampleInterval, done, &sampled)
	}()

	// 2. Process-group cancellation / timeout escalator: SIGTERM -> grace -> SIGKILL.
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-done:
			return
		case <-runCtx.Done():
			killedByCancel.Store(true)
			sig, grace := syscall.SIGTERM, r.opts.KillGracePeriod
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				// timeoutSec: SIGQUIT makes a Go binary dump every goroutine's
				// stack before it exits; SIGKILL follows after the grace.
				timedOut.Store(true)
				sig, grace = syscall.SIGQUIT, r.opts.QuitGracePeriod
			}
			_ = signalProcessGroup(pgid, sig)
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
				_ = signalProcessGroup(pgid, syscall.SIGKILL)
			}
		}
	}()

	waitErr := cmd.Wait()
	close(done)
	wg.Wait()

	// Ensure no stray grandchild (e.g. one that closed stdio and ignored SIGTERM)
	// survives in the child's private process group after cancellation/timeout.
	if killedByCancel.Load() {
		_ = signalProcessGroup(pgid, syscall.SIGKILL)
	}

	if cmd.ProcessState == nil {
		return singleInvocation{
			killedByCancel: killedByCancel.Load(),
			startErr:       waitErr,
		}
	}

	cpuUserMS, cpuSysMS, rusagePeakRSS := extractRusage(cmd.ProcessState)
	peakRSS := max(rusagePeakRSS, sampled.peakRSSBytes.Load())
	exitCode, sigName, _ := extractExitInfo(cmd.ProcessState)
	// OOM is decided by the cgroup's oom_kill counter only. A SIGKILL that
	// labexp did not send is classified as a crash, not an OOM.
	oomKilled := !killedByCancel.Load() && sampled.oomKilled.Load()

	return singleInvocation{
		exitCode:       exitCode,
		signal:         sigName,
		cpuUserMS:      cpuUserMS,
		cpuSysMS:       cpuSysMS,
		peakRSSBytes:   peakRSS,
		oomKilled:      oomKilled,
		killedByCancel: killedByCancel.Load(),
		timedOut:       timedOut.Load(),
	}
}

func buildManifestVars(req runner.Request, workDir string) runner.TemplateVars {
	vars := runner.TemplateVars{
		SeedBase:    cloneInt64Ptr(req.SeedBase),
		SeedCount:   cloneInt64Ptr(req.SeedCount),
		Duration:    runner.FormatDuration(req.Duration),
		ArtifactDir: req.ArtifactDir,
		WorkDir:     workDir,
	}
	if req.Experiment.SeedMode == domain.SeedModeLoop && req.SeedBase != nil {
		first := *req.SeedBase
		vars.Seed = &first
	}
	return vars
}

func cancellationStatus(parentCtx, runCtx context.Context) (domain.RunStatus, bool) {
	if err := parentCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.RunIncomplete, true
		}
		return domain.RunCanceled, true
	}
	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.RunIncomplete, true
		}
		return domain.RunCanceled, true
	}
	return "", false
}

// mergeFailedSeeds folds iter's failing seeds into dst, keeping the first
// occurrence of each seed and the cap of domain.MaxFailedSeeds.
func mergeFailedSeeds(dst, iter domain.ParseResult) domain.ParseResult {
	have := make(map[int64]bool, len(dst.FailedSeeds))
	for _, fs := range dst.FailedSeeds {
		have[fs.Seed] = true
	}
	for _, fs := range iter.FailedSeeds {
		if have[fs.Seed] || len(dst.FailedSeeds) >= domain.MaxFailedSeeds {
			continue
		}
		have[fs.Seed] = true
		dst.FailedSeeds = append(dst.FailedSeeds, fs)
	}
	if dst.FailureClass == domain.ClassNone {
		dst.FailureClass, dst.FailureFingerprint = iter.FailureClass, iter.FailureFingerprint
	}
	if dst.ReplayCmd == "" {
		dst.ReplayCmd = iter.ReplayCmd
	}
	return dst
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return slices.Clone(base)
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := overrides[k]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(overrides)) {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func mergeMetrics(dst *domain.ParseResult, src map[string]float64) {
	if len(src) == 0 {
		return
	}
	if dst.Metrics == nil {
		dst.Metrics = make(map[string]float64, min(len(src), domain.MaxCustomMetrics))
	}
	for _, k := range slices.Sorted(maps.Keys(src)) {
		if _, exists := dst.Metrics[k]; !exists && len(dst.Metrics) >= domain.MaxCustomMetrics {
			break
		}
		dst.Metrics[k] = src[k]
	}
}

func probeGitCommit(ctx context.Context, localPath string) string {
	if strings.TrimSpace(localPath) == "" || ctx.Err() != nil {
		return ""
	}
	info, err := os.Stat(localPath)
	if err != nil || !info.IsDir() {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, gitProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, "git", "-C", localPath, "rev-parse", "HEAD")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

func probeToolchain(ctx context.Context) string {
	if ctx.Err() != nil {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, toolchainProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, "go", "version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneMetrics(m map[string]float64) map[string]float64 {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]float64, len(m))
	maps.Copy(out, m)
	return out
}

func firstNonNilInt(ptrs ...*int) *int {
	for _, p := range ptrs {
		if p != nil {
			return cloneIntPtr(p)
		}
	}
	return nil
}
