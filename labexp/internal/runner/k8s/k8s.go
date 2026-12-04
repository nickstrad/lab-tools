package k8s

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

const (
	defaultPollInterval      = 2 * time.Second
	defaultCleanupTimeout    = 15 * time.Second
	defaultLogFetchTimeout   = 15 * time.Second
	defaultClientDeadlinePad = 30 * time.Second
	maxConsecutivePollErrors = 3
	defaultContainerWorkDir  = "/workspace"
)

// Options configures a K3s batch/v1 Job Runner.
type Options struct {
	// Namespace is the target Kubernetes namespace for experiment Jobs.
	// Defaults to DefaultNamespace ("lab-experiments").
	Namespace string
	// Kubeconfig sets KUBECONFIG for ExecKubectl when Kubectl is nil.
	Kubeconfig string
	// KubectlBin overrides the kubectl executable for ExecKubectl when
	// Kubectl is nil. Defaults to `k3s kubectl`.
	KubectlBin string
	// ResultsPVC names an existing retained PVC mounted at /results inside
	// experiment pods. Leave empty to omit PVC mounting.
	ResultsPVC string
	// OTLPEndpoint is injected into every Job as OTEL_EXPORTER_OTLP_ENDPOINT.
	// Defaults to DefaultOTLPEndpoint ("http://otel-collector.observability.svc:4318").
	OTLPEndpoint string
	// PollInterval controls how often Job and Pod statuses are queried.
	// Defaults to 2s.
	PollInterval time.Duration
	// CleanupTimeout bounds the fresh cleanup context used to delete owned
	// Jobs after cancellation, timeout, or fast-fail. Defaults to 15s.
	CleanupTimeout time.Duration
	// TTLSecondsAfterFinished sets Job ttlSecondsAfterFinished.
	// Defaults to DefaultTTLSecondsAfterFinished (3600).
	TTLSecondsAfterFinished int32
	// MaxMemoryOutput caps in-memory log capture per run.
	// Defaults to runner.DefaultMaxMemoryOutput.
	MaxMemoryOutput int64
	// MaxLogFileBytes caps stdout.log size on disk.
	// Defaults to runner.DefaultMaxLogFileBytes.
	MaxLogFileBytes int64
	// Parser parses bounded Job logs into a domain.ParseResult.
	// Defaults to runner.DefaultOutputParser.
	Parser runner.OutputParser
	// Renderer expands safe template placeholders into argv/env.
	// Defaults to runner.DefaultTemplateRenderer.
	Renderer runner.TemplateRenderer
	// Kubectl executes Kubernetes CLI operations. Defaults to &ExecKubectl{...}.
	Kubectl Kubectl
	// Logger receives structured diagnostics (never stdout).
	// Defaults to slog.New(slog.DiscardHandler).
	Logger *slog.Logger
	// Now optionally overrides time.Now in tests.
	Now func() time.Time
}

// Runner executes labexp experiments as isolated K3s batch/v1 Jobs.
type Runner struct {
	opts   Options
	logger *slog.Logger
	now    func() time.Time
}

var _ runner.Runner = (*Runner)(nil)

// New constructs a K3s Job Runner with safe defaults applied for omitted options.
func New(opts Options) *Runner {
	if strings.TrimSpace(opts.Namespace) == "" {
		opts.Namespace = DefaultNamespace
	}
	if strings.TrimSpace(opts.OTLPEndpoint) == "" {
		opts.OTLPEndpoint = DefaultOTLPEndpoint
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	if opts.CleanupTimeout <= 0 {
		opts.CleanupTimeout = defaultCleanupTimeout
	}
	if opts.TTLSecondsAfterFinished <= 0 {
		opts.TTLSecondsAfterFinished = DefaultTTLSecondsAfterFinished
	}
	if opts.MaxMemoryOutput <= 0 {
		opts.MaxMemoryOutput = runner.DefaultMaxMemoryOutput
	}
	if opts.MaxLogFileBytes <= 0 {
		opts.MaxLogFileBytes = runner.DefaultMaxLogFileBytes
	}
	if opts.Parser == nil {
		opts.Parser = runner.DefaultOutputParser
	}
	if opts.Renderer == nil {
		opts.Renderer = runner.DefaultTemplateRenderer
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Kubectl == nil {
		opts.Kubectl = &ExecKubectl{
			Bin:        opts.KubectlBin,
			Kubeconfig: opts.Kubeconfig,
		}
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

// Backend reports domain.BackendK8s.
func (r *Runner) Backend() domain.Backend {
	return domain.BackendK8s
}

// Execute submits and monitors one or more K3s batch/v1 Jobs (one Job per seed
// in loop mode, a single Job otherwise), fetches and parses logs, persists
// manifest.json, stdout.log, and atomic result.json, and deletes only owned
// Jobs using a fresh bounded cleanup context on cancellation.
func (r *Runner) Execute(ctx context.Context, req runner.Request) (runner.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := req.Validate(domain.BackendK8s); err != nil {
		return runner.Result{}, err
	}
	if req.Repo.Slug.IsZero() {
		return runner.Result{}, fmt.Errorf("%w: repo.slug is required", runner.ErrInvalidRequest)
	}
	if req.Experiment.Slug.IsZero() {
		return runner.Result{}, fmt.Errorf("%w: experiment.slug is required", runner.ErrInvalidRequest)
	}
	if !IsValidDNS1123Label(strings.TrimSpace(r.opts.Namespace)) {
		return runner.Result{}, fmt.Errorf("%w: namespace %q is not a valid DNS-1123 label", domain.ErrInvalid, r.opts.Namespace)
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
	manifestVars := r.buildTemplateVars(req, nil)
	if req.Experiment.SeedMode == domain.SeedModeLoop && req.SeedBase != nil {
		first := *req.SeedBase
		manifestVars.Seed = &first
	}

	resolvedManifestArgv, err := runner.RenderArgv(cmdSpec.Argv, manifestVars, r.opts.Renderer)
	if err != nil {
		return runner.Result{}, fmt.Errorf("resolve manifest argv: %w", err)
	}
	resolvedManifestEnv, err := runner.RenderEnv(cmdSpec.Env, manifestVars, r.opts.Renderer)
	if err != nil {
		return runner.Result{}, fmt.Errorf("resolve manifest env: %w", err)
	}

	// Validate manifest builder preconditions before writing manifest.json or
	// calling kubectl.
	if _, _, err := BuildJobSpec(r.opts, req, resolvedManifestArgv, resolvedManifestEnv); err != nil {
		return runner.Result{}, err
	}

	imageRef := strings.TrimSpace(cmdSpec.Image)
	manifest := runner.ArtifactManifest{
		SchemaVersion: runner.EvidenceSchemaVersion,
		RunID:         req.RunID,
		Cycle:         req.Cycle,
		CyclePosition: req.CyclePosition,
		RepoSlug:      req.Repo.Slug.String(),
		Experiment:    req.Experiment.Slug.String(),
		Kind:          req.Experiment.Kind,
		Backend:       domain.BackendK8s,
		SeedMode:      req.Experiment.SeedMode,
		SeedBase:      cloneInt64Ptr(req.SeedBase),
		SeedCount:     cloneInt64Ptr(req.SeedCount),
		Duration:      runner.FormatDuration(req.Duration),
		ImageDigest:   imageRef,
		Argv:          slices.Clone(resolvedManifestArgv),
		Spec:          req.Experiment.Spec.Clone(),
		StartedAt:     domain.FormatTime(startedAt),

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

	var logMirror io.Writer
	if req.LogStream != nil {
		logMirror = runner.NewSyncWriter(req.LogStream)
	}
	stdoutBuf := runner.NewBoundedBuffer(r.opts.MaxMemoryOutput, stdoutFile, r.opts.MaxLogFileBytes, logMirror)

	// Allow Kubernetes activeDeadlineSeconds to fire cleanly first while still
	// enforcing a hard upper bound on the local watcher.
	jobTimeout := time.Duration(req.Experiment.Spec.Resources.TimeoutSec) * time.Second
	watcherTimeout := jobTimeout + defaultClientDeadlinePad
	if req.Experiment.SeedMode == domain.SeedModeLoop && req.SeedCount != nil && *req.SeedCount > 1 {
		// In loop mode, bound the total run cleanly while preventing int64 duration overflow.
		maxLoopDur := 24 * time.Hour
		if scaled := jobTimeout * time.Duration(*req.SeedCount); scaled > 0 && scaled < maxLoopDur {
			watcherTimeout = scaled + defaultClientDeadlinePad
		} else {
			watcherTimeout = max(jobTimeout+defaultClientDeadlinePad, maxLoopDur)
		}
	}
	runCtx, cancelRun := context.WithTimeout(ctx, watcherTimeout)
	defer cancelRun()

	var execRes execSummary
	if req.Experiment.SeedMode == domain.SeedModeLoop {
		execRes = r.executeLoop(ctx, runCtx, req, cmdSpec, stdoutBuf)
	} else {
		jobName := JobName(req.Repo.Slug.String(), req.Experiment.Slug.String(), req.RunID)
		execRes = r.executeSingleJob(ctx, runCtx, req, cmdSpec, jobName, resolvedManifestArgv, resolvedManifestEnv, stdoutBuf)
	}

	if err := stdoutFile.Close(); err != nil {
		r.logger.Warn("failed closing stdout.log", "component", "k8s-runner", "run_id", req.RunID, "error", err)
	}
	if err := stdoutBuf.Err(); err != nil {
		r.logger.Warn("stdout.log write error", "component", "k8s-runner", "run_id", req.RunID, "error", err)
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
		r.logger.Warn("failed measuring artifact disk size", "component", "k8s-runner", "run_id", req.RunID, "error", err)
		diskWritten = stdoutBuf.FileBytesWritten()
	}

	res := runner.Result{
		Status:       execRes.status,
		ExitCode:     cloneIntPtr(execRes.exitCode),
		Signal:       execRes.signal,
		ImageDigest:  imageRef,
		ResolvedArgv: slices.Clone(resolvedManifestArgv),
		Parsed:       execRes.parsed.Clone(),
		Resource: domain.RunResource{
			RunID:                req.RunID,
			WallMS:               wallMS,
			DiskWrittenBytes:     diskWritten,
			OOMKilled:            execRes.oomKilled,
			K8sPodName:           execRes.podName,
			K8sTerminationReason: execRes.terminationReason,
			RecordedAt:           finishedAt,
		},
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
	}

	// Internal postconditions: terminal status, monotonic timestamps, non-negative measurements.
	domain.Assert(res.Status.Terminal(), "k8s runner must return a terminal RunStatus")
	domain.Assert(!res.FinishedAt.Before(res.StartedAt), "finished_at must not precede started_at")
	domain.Assert(res.Resource.WallMS >= 0 && res.Resource.DiskWrittenBytes >= 0,
		"k8s runner resource measurements must be non-negative")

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
		ReplayCmd:          res.Parsed.ReplayCmd,
		Metrics:            cloneMetrics(res.Parsed.Metrics),
		Resources:          res.Resource,
		StartedAt:          domain.FormatTime(res.StartedAt),
		FinishedAt:         domain.FormatTime(res.FinishedAt),
		DurationMS:         wallMS,
		StdoutTruncated:    stdoutBuf.Truncated() || stdoutBuf.FileTruncated(),
		Error:              execRes.errDetail,

		AssertionsMode: assertState.Mode,
		AssertionsOn:   assertState.On,
	}
	if err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "result.json"), artResult); err != nil {
		return res, fmt.Errorf("write result.json: %w", err)
	}

	return res, nil
}

type execSummary struct {
	status            domain.RunStatus
	exitCode          *int
	signal            string
	parsed            domain.ParseResult
	oomKilled         bool
	podName           string
	terminationReason string
	errDetail         string
}

func (r *Runner) executeLoop(
	parentCtx, runCtx context.Context,
	req runner.Request,
	cmdSpec domain.CommandSpec,
	stdoutBuf *runner.BoundedBuffer,
) execSummary {
	domain.Assert(req.SeedBase != nil && req.SeedCount != nil, "loop mode requires non-nil seed range")
	base := *req.SeedBase
	count := *req.SeedCount

	var summary execSummary
	var anyFailed bool
	var lastExit *int
	var firstFailExit *int
	var firstFailSignal string

	for i := int64(0); i < count; i++ {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			summary.exitCode = firstNonNilInt(firstFailExit, lastExit)
			summary.signal = firstFailSignal
			if status == domain.RunIncomplete && summary.terminationReason == "" {
				summary.terminationReason = "DeadlineExceeded"
			}
			return summary
		}

		seed := base + i
		vars := r.buildTemplateVars(req, &seed)
		iterArgv, err := runner.RenderArgv(cmdSpec.Argv, vars, r.opts.Renderer)
		if err != nil {
			summary.status = domain.RunInfraError
			summary.errDetail = err.Error()
			summary.parsed.FailureFingerprint = "template_error"
			return summary
		}
		iterEnv, err := runner.RenderEnv(cmdSpec.Env, vars, r.opts.Renderer)
		if err != nil {
			summary.status = domain.RunInfraError
			summary.errDetail = err.Error()
			summary.parsed.FailureFingerprint = "template_error"
			return summary
		}

		stdoutBuf.ResetMemory()
		jobName := SeedJobName(req.Repo.Slug.String(), req.Experiment.Slug.String(), req.RunID, seed)
		iterRes := r.executeSingleJob(parentCtx, runCtx, req, cmdSpec, jobName, iterArgv, iterEnv, stdoutBuf)

		if iterRes.podName != "" {
			summary.podName = iterRes.podName
		}
		if iterRes.terminationReason != "" {
			summary.terminationReason = iterRes.terminationReason
		}
		if iterRes.oomKilled {
			summary.oomKilled = true
		}
		if iterRes.exitCode != nil {
			lastExit = cloneIntPtr(iterRes.exitCode)
		}
		if iterRes.errDetail != "" && summary.errDetail == "" {
			summary.errDetail = iterRes.errDetail
		}

		// Abort loop immediately on infra error, timeout/incomplete, or cancel.
		switch iterRes.status {
		case domain.RunCanceled, domain.RunIncomplete, domain.RunInfraError:
			summary.status = iterRes.status
			summary.exitCode = firstNonNilInt(iterRes.exitCode, firstFailExit, lastExit)
			if iterRes.signal != "" {
				summary.signal = iterRes.signal
			} else {
				summary.signal = firstFailSignal
			}
			if summary.parsed.FailureFingerprint == "" {
				summary.parsed.FailureFingerprint = iterRes.parsed.FailureFingerprint
			}
			return summary
		}

		iterParsed := iterRes.parsed
		code := -1
		if iterRes.exitCode != nil {
			code = *iterRes.exitCode
		}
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

		if iterRes.status == domain.RunFailed || code != 0 || iterParsed.SeedsFailed > 0 {
			anyFailed = true
			if firstFailExit == nil && iterRes.exitCode != nil {
				firstFailExit = cloneIntPtr(iterRes.exitCode)
			}
			if firstFailSignal == "" && iterRes.signal != "" {
				firstFailSignal = iterRes.signal
			}
			if summary.parsed.ReplayCmd == "" {
				if iterParsed.ReplayCmd != "" {
					summary.parsed.ReplayCmd = iterParsed.ReplayCmd
				} else {
					summary.parsed.ReplayCmd = runner.FormatReplayCmd(iterArgv, iterEnv)
				}
			}
			if summary.parsed.FailureFingerprint == "" {
				if iterParsed.FailureFingerprint != "" {
					summary.parsed.FailureFingerprint = iterParsed.FailureFingerprint
				} else {
					summary.parsed.FailureFingerprint = fmt.Sprintf("exit:%d", code)
				}
			}
			if req.StopOnFirstFailure {
				break
			}
		}
	}

	if anyFailed || summary.parsed.SeedsFailed > 0 {
		summary.status = domain.RunFailed
		summary.exitCode = firstNonNilInt(firstFailExit, lastExit)
		summary.signal = firstFailSignal
		return summary
	}

	zero := 0
	summary.status = domain.RunPassed
	summary.exitCode = firstNonNilInt(lastExit, &zero)
	return summary
}

func (r *Runner) executeSingleJob(
	parentCtx, runCtx context.Context,
	req runner.Request,
	cmdSpec domain.CommandSpec,
	jobName string,
	resolvedArgv []string,
	resolvedEnv map[string]string,
	stdoutBuf *runner.BoundedBuffer,
) execSummary {
	var summary execSummary
	if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
		summary.status = status
		if status == domain.RunIncomplete {
			summary.terminationReason = "DeadlineExceeded"
			summary.parsed.FailureFingerprint = "deadline_exceeded"
		}
		return summary
	}

	_, jobJSON, err := buildJobSpecWithName(r.opts, req, jobName, resolvedArgv, resolvedEnv)
	if err != nil {
		summary.status = domain.RunInfraError
		summary.errDetail = err.Error()
		summary.parsed.FailureFingerprint = "manifest_build_error"
		return summary
	}

	// Submit Job via stdin JSON (`kubectl create -f - -n <ns>`).
	_, createStderr, createErr := r.opts.Kubectl.Run(runCtx, jobJSON, "create", "-f", "-", "-n", r.opts.Namespace)
	if createErr != nil {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			if status == domain.RunIncomplete {
				summary.terminationReason = "DeadlineExceeded"
				summary.parsed.FailureFingerprint = "deadline_exceeded"
			}
			// Submission was unconfirmed. A pre-existing Job may own this name.
			return summary
		}
		summary.status = domain.RunInfraError
		summary.terminationReason = "CreateFailed"
		summary.parsed.FailureFingerprint = "k8s_create_error"
		if msg := sanitizeSnippet(createStderr, maxErrSnippetBytes); msg != "" {
			summary.errDetail = fmt.Sprintf("kubectl create job %s: %v (%s)", jobName, createErr, msg)
		} else {
			summary.errDetail = fmt.Sprintf("kubectl create job %s: %v", jobName, createErr)
		}
		return summary
	}

	// Poll Job & Pod JSON status until terminal, fast-fail, or ctx.Done().
	consecutiveErrs := 0
	var lastPodObs podObservation

	for {
		if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
			summary.status = status
			summary.podName = lastPodObs.podName
			if status == domain.RunIncomplete {
				summary.terminationReason = "DeadlineExceeded"
				summary.parsed.FailureFingerprint = "deadline_exceeded"
			}
			if cerr := r.cleanupJob(jobName); cerr != nil {
				summary.errDetail = fmt.Sprintf("cleanup job %s: %v", jobName, cerr)
			}
			return summary
		}

		jobRaw, _, getJobErr := r.opts.Kubectl.Run(runCtx, nil, "get", "job", jobName, "-n", r.opts.Namespace, "-o", "json")
		if getJobErr != nil {
			if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
				summary.status = status
				summary.podName = lastPodObs.podName
				if status == domain.RunIncomplete {
					summary.terminationReason = "DeadlineExceeded"
					summary.parsed.FailureFingerprint = "deadline_exceeded"
				}
				if cerr := r.cleanupJob(jobName); cerr != nil {
					summary.errDetail = fmt.Sprintf("cleanup job %s: %v", jobName, cerr)
				}
				return summary
			}
			consecutiveErrs++
			if consecutiveErrs >= maxConsecutivePollErrors {
				summary.status = domain.RunInfraError
				summary.podName = lastPodObs.podName
				summary.terminationReason = "PollError"
				summary.parsed.FailureFingerprint = "k8s_poll_error"
				summary.errDetail = fmt.Sprintf("kubectl get job %s failed %d times: %v", jobName, consecutiveErrs, getJobErr)
				if err := r.cleanupJob(jobName); err != nil {
					summary.errDetail += "; cleanup: " + err.Error()
				}
				return summary
			}
			if !sleepCtx(runCtx, r.opts.PollInterval) {
				continue
			}
			continue
		}

		jobObj, decErr := decodeJobJSON(jobRaw)
		if decErr != nil {
			summary.status = domain.RunInfraError
			summary.podName = lastPodObs.podName
			summary.terminationReason = "DecodeError"
			summary.parsed.FailureFingerprint = "k8s_decode_error"
			summary.errDetail = decErr.Error()
			if err := r.cleanupJob(jobName); err != nil {
				summary.errDetail += "; cleanup: " + err.Error()
			}
			return summary
		}
		consecutiveErrs = 0

		podObs, podErr := r.fetchPodObservation(runCtx, jobName)
		if podErr == nil && podObs.podName != "" {
			lastPodObs = podObs
		} else if podErr != nil {
			if status, aborted := cancellationStatus(parentCtx, runCtx); aborted {
				summary.status = status
				summary.podName = lastPodObs.podName
				if status == domain.RunIncomplete {
					summary.terminationReason = "DeadlineExceeded"
					summary.parsed.FailureFingerprint = "deadline_exceeded"
				}
				if cerr := r.cleanupJob(jobName); cerr != nil {
					summary.errDetail = fmt.Sprintf("cleanup job %s: %v", jobName, cerr)
				}
				return summary
			}
		}

		// Fast-fail on unrecoverable container startup/image pull errors so we
		// don't burn the full activeDeadlineSeconds budget waiting on backoff.
		if lastPodObs.fastFailInfra {
			summary.status = domain.RunInfraError
			summary.podName = lastPodObs.podName
			summary.terminationReason = lastPodObs.fastFailReason
			summary.parsed.FailureFingerprint = "k8s:" + strings.ToLower(lastPodObs.fastFailReason)
			summary.errDetail = formatFastFailDetail(lastPodObs.fastFailReason, lastPodObs.fastFailMessage)
			if cerr := r.cleanupJob(jobName); cerr != nil {
				summary.errDetail = summary.errDetail + "; cleanup: " + cerr.Error()
			}
			return summary
		}

		jobObs := inspectJobStatus(jobObj)
		if jobObs.kind != jobRunning {
			// Refresh pod observation once more at terminal Job state so we capture
			// final container exit code / OOMKilled reason reliably.
			if refreshed, err := r.fetchPodObservation(runCtx, jobName); err == nil && refreshed.podName != "" {
				lastPodObs = refreshed
			}
			return r.finalizeTerminalJob(runCtx, req, cmdSpec, jobName, jobObs, lastPodObs, resolvedArgv, resolvedEnv, stdoutBuf)
		}

		// Wait until next poll interval or context abort.
		if !sleepCtx(runCtx, r.opts.PollInterval) {
			continue
		}
	}
}

func (r *Runner) finalizeTerminalJob(
	runCtx context.Context,
	req runner.Request,
	cmdSpec domain.CommandSpec,
	jobName string,
	jobObs jobObservation,
	podObs podObservation,
	resolvedArgv []string,
	resolvedEnv map[string]string,
	stdoutBuf *runner.BoundedBuffer,
) execSummary {
	summary := execSummary{
		podName:           podObs.podName,
		exitCode:          cloneIntPtr(podObs.exitCode),
		signal:            podObs.signal,
		oomKilled:         podObs.oomKilled,
		terminationReason: podObs.terminationReason,
	}

	// Capture container logs best-effort for all terminal states so evidence is
	// preserved even on failure, OOM, or deadline expiry.
	r.fetchLogsBestEffort(jobName, podObs.podName, stdoutBuf)

	switch jobObs.kind {
	case jobDeadlineExceeded:
		summary.status = domain.RunIncomplete
		if summary.terminationReason == "" {
			summary.terminationReason = "DeadlineExceeded"
		}
		summary.parsed.FailureFingerprint = "deadline_exceeded"
		if jobObs.message != "" {
			summary.errDetail = sanitizeSnippet([]byte(jobObs.message), maxErrSnippetBytes)
		}
		return summary

	case jobComplete:
		code := 0
		if summary.exitCode != nil {
			code = *summary.exitCode
		} else {
			summary.exitCode = &code
		}
		if summary.terminationReason == "" {
			summary.terminationReason = "Completed"
		}
		return r.parseAndClassify(cmdSpec, code, summary, resolvedArgv, resolvedEnv, stdoutBuf)

	case jobFailed:
		if podObs.oomKilled {
			summary.status = domain.RunInfraError
			summary.oomKilled = true
			summary.terminationReason = "OOMKilled"
			summary.parsed.FailureFingerprint = "oom_killed"
			if podObs.terminationMsg != "" {
				summary.errDetail = sanitizeSnippet([]byte(podObs.terminationMsg), maxErrSnippetBytes)
			}
			return summary
		}
		if podObs.fastFailInfra {
			summary.status = domain.RunInfraError
			summary.terminationReason = podObs.fastFailReason
			summary.parsed.FailureFingerprint = "k8s:" + strings.ToLower(podObs.fastFailReason)
			summary.errDetail = formatFastFailDetail(podObs.fastFailReason, podObs.fastFailMessage)
			return summary
		}
		if podObs.evicted {
			summary.status = domain.RunInfraError
			if summary.terminationReason == "" {
				summary.terminationReason = "Evicted"
			}
			summary.parsed.FailureFingerprint = "k8s:" + strings.ToLower(summary.terminationReason)
			if podObs.terminationMsg != "" {
				summary.errDetail = sanitizeSnippet([]byte(podObs.terminationMsg), maxErrSnippetBytes)
			}
			return summary
		}
		if summary.exitCode != nil {
			if summary.terminationReason == "" {
				summary.terminationReason = "Error"
			}
			return r.parseAndClassify(cmdSpec, *summary.exitCode, summary, resolvedArgv, resolvedEnv, stdoutBuf)
		}

		// Job failed without any container termination status (e.g., pod deleted
		// or node loss). Treat as infra_error.
		summary.status = domain.RunInfraError
		if summary.terminationReason == "" {
			if jobObs.reason != "" {
				summary.terminationReason = jobObs.reason
			} else {
				summary.terminationReason = "JobFailed"
			}
		}
		summary.parsed.FailureFingerprint = "k8s:" + strings.ToLower(summary.terminationReason)
		if jobObs.message != "" {
			summary.errDetail = sanitizeSnippet([]byte(jobObs.message), maxErrSnippetBytes)
		}
		return summary
	}

	domain.Assertf(false, "unexpected jobOutcomeKind %d", jobObs.kind)
	return summary
}

func (r *Runner) parseAndClassify(
	cmdSpec domain.CommandSpec,
	exitCode int,
	summary execSummary,
	resolvedArgv []string,
	resolvedEnv map[string]string,
	stdoutBuf *runner.BoundedBuffer,
) execSummary {
	parsed, parseErr := r.opts.Parser(cmdSpec.Parser, stdoutBuf.Bytes(), nil, exitCode, "")
	if parseErr != nil {
		summary.errDetail = fmt.Sprintf("parse output: %v", parseErr)
		if exitCode == 0 {
			summary.status = domain.RunInfraError
			summary.parsed.FailureFingerprint = "parser_error"
			return summary
		}
		parsed = domain.ParseResult{
			SeedsFailed:        1,
			FailureFingerprint: fmt.Sprintf("exit:%d", exitCode),
		}
	}
	summary.parsed = parsed

	if exitCode == 0 && summary.parsed.SeedsFailed == 0 {
		summary.status = domain.RunPassed
		return summary
	}
	summary.status = domain.RunFailed
	if summary.parsed.ReplayCmd == "" {
		summary.parsed.ReplayCmd = runner.FormatReplayCmd(resolvedArgv, resolvedEnv)
	}
	if summary.parsed.FailureFingerprint == "" {
		summary.parsed.FailureFingerprint = fmt.Sprintf("exit:%d", exitCode)
	}
	return summary
}

func (r *Runner) fetchPodObservation(ctx context.Context, jobName string) (podObservation, error) {
	raw, _, err := r.opts.Kubectl.Run(ctx, nil, "get", "pods", "-n", r.opts.Namespace, "-l", "job-name="+jobName, "-o", "json")
	if err != nil {
		return podObservation{}, err
	}
	list, err := decodePodListJSON(raw)
	if err != nil {
		return podObservation{}, err
	}
	return inspectPods(list), nil
}

func (r *Runner) fetchLogsBestEffort(jobName, podName string, stdoutBuf *runner.BoundedBuffer) {
	logCtx, cancel := context.WithTimeout(context.Background(), defaultLogFetchTimeout)
	defer cancel()

	var (
		logs []byte
		err  error
	)
	if podName != "" {
		logs, _, err = r.opts.Kubectl.Run(logCtx, nil, "logs", podName, "-n", r.opts.Namespace, "-c", ContainerName)
	} else {
		logs, _, err = r.opts.Kubectl.Run(logCtx, nil, "logs", "job/"+jobName, "-n", r.opts.Namespace)
	}
	if err != nil {
		r.logger.Warn("failed fetching k8s job logs",
			"component", "k8s-runner",
			"job", jobName,
			"pod", podName,
			"error", err,
		)
		return
	}
	if len(logs) > 0 {
		_, _ = stdoutBuf.Write(logs)
	}
}

// cleanupJob deletes ONLY the owned Job using a fresh bounded cleanup context
// so cancellation of the parent run context never prevents cluster cleanup.
// It never touches the retained results PVC.
func (r *Runner) cleanupJob(jobName string) error {
	cleanCtx, cancel := context.WithTimeout(context.Background(), r.opts.CleanupTimeout)
	defer cancel()

	_, stderr, err := r.opts.Kubectl.Run(
		cleanCtx,
		nil,
		"delete", "job", jobName,
		"-n", r.opts.Namespace,
		"--cascade=background",
		"--ignore-not-found",
	)
	if err != nil {
		r.logger.Warn("failed deleting owned k8s job during cleanup",
			"component", "k8s-runner",
			"job", jobName,
			"namespace", r.opts.Namespace,
			"stderr", sanitizeSnippet(stderr, maxErrSnippetBytes),
			"error", err,
		)
		return err
	}
	return nil
}

func (r *Runner) buildTemplateVars(req runner.Request, seed *int64) runner.TemplateVars {
	workDir := strings.TrimSpace(req.Experiment.Spec.Command.WorkDir)
	if workDir == "" {
		workDir = defaultContainerWorkDir
	}
	return runner.TemplateVars{
		Seed:        cloneInt64Ptr(seed),
		SeedBase:    cloneInt64Ptr(req.SeedBase),
		SeedCount:   cloneInt64Ptr(req.SeedCount),
		Duration:    runner.FormatDuration(req.Duration),
		ArtifactDir: ContainerArtifactDir(r.opts, req),
		WorkDir:     workDir,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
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

func formatFastFailDetail(reason, message string) string {
	msg := sanitizeSnippet([]byte(message), maxErrSnippetBytes)
	if msg != "" {
		return fmt.Sprintf("pod %s: %s", reason, msg)
	}
	return fmt.Sprintf("pod %s", reason)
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
