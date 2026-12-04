// Package engine implements the core labexp service layer: repository and
// experiment registry, manifest application, campaign expansion, immediate run
// execution, deterministic replay, pure resource-aware FFD scheduling,
// continuous seed refill with failure circuit breaking, daemon supervision, and
// artifact retention garbage collection.
//
// Decoupling & stability discipline:
//   - Zero global state; dependencies (store, runners, telemetry emitter,
//     hostguard, slog.Logger, clock) are injected via New / SetClock.
//   - Snapshot() produces a plain immutable StatusSnapshot value struct with
//     zero framework lock-in for CLI, HTTP API, and telemetry adapters.
//   - Secondary telemetry failures never invert the availability SLA of core
//     experiment execution or scheduling paths.
package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

// Default engine configuration values.
const (
	DefaultBudgetCPUMillis         = 2000
	DefaultBudgetMemoryMB          = 2048
	DefaultMaxConcurrentRuns       = 4
	DefaultLeaseTTL                = 5 * time.Minute
	DefaultPollInterval            = 2 * time.Second
	DefaultHeartbeatInterval       = 30 * time.Second
	DefaultConsecutiveFailureLimit = 3
	DefaultProfileWindow           = 30
	DefaultAgingWeightPerMin       = 1.0
	DefaultInstanceID              = "labexp"

	// MaxCampaignInitialChunks bounds eager queue expansion per campaign to
	// avoid unbounded memory/DB write bursts.
	MaxCampaignInitialChunks = 10_000

	gitSyncTimeout       = 60 * time.Second
	gitProbeTimeout      = 5 * time.Second
	maxGitOutputBytes    = 64 * 1024
	finalizeGraceTimeout = 5 * time.Second
	telemetryOpTimeout   = 5 * time.Second
	bytesPerMiB          = 1024 * 1024
)

// Sentinel errors returned by Engine operations.
var (
	ErrInvalidConfig    = errors.New("invalid engine config")
	ErrNoRunner         = errors.New("no runner registered for backend")
	ErrHostGuardBlocked = errors.New("hostguard blocked dispatch")
	ErrAlreadyRunning   = errors.New("daemon is already running")
)

// Config configures an Engine instance.
type Config struct {
	ArtifactRoot            string
	Budget                  domain.Budget
	MaxConcurrentRuns       int
	LeaseTTL                time.Duration
	PollInterval            time.Duration
	HeartbeatInterval       time.Duration
	ConsecutiveFailureLimit int
	ProfileWindow           int
	InstanceID              string
	AgingWeightPerMin       float64
	// RotationOrder is "round-robin" (default) or "shuffle"; RotationSeed seeds
	// the shuffle (0 draws and records a random one).
	RotationOrder string
	RotationSeed  int64
	// HeartbeatFile, when set, is rewritten with the current UTC time on every
	// daemon heartbeat tick. `labexp report status` reads it as liveness evidence.
	HeartbeatFile string
}

func (c Config) withDefaults() (Config, error) {
	artRoot, err := domain.CleanLine("config.artifact_root", c.ArtifactRoot, domain.MaxPathLen)
	if err != nil || artRoot == "" {
		return Config{}, fmt.Errorf("%w: artifact_root is required", ErrInvalidConfig)
	}
	c.ArtifactRoot = filepath.Clean(artRoot)

	if c.Budget.CPUMillis < 0 || c.Budget.MemoryMB < 0 {
		return Config{}, fmt.Errorf("%w: budget dimensions must be >= 0", ErrInvalidConfig)
	}
	if c.Budget.CPUMillis == 0 && c.Budget.MemoryMB == 0 {
		c.Budget = domain.Budget{
			CPUMillis: DefaultBudgetCPUMillis,
			MemoryMB:  DefaultBudgetMemoryMB,
		}
	} else {
		if c.Budget.CPUMillis == 0 {
			c.Budget.CPUMillis = DefaultBudgetCPUMillis
		}
		if c.Budget.MemoryMB == 0 {
			c.Budget.MemoryMB = DefaultBudgetMemoryMB
		}
	}
	if err := c.Budget.Validate(); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}

	if c.MaxConcurrentRuns < 0 {
		return Config{}, fmt.Errorf("%w: max_concurrent_runs must be >= 0", ErrInvalidConfig)
	}
	if c.MaxConcurrentRuns == 0 {
		c.MaxConcurrentRuns = DefaultMaxConcurrentRuns
	}

	if c.LeaseTTL < 0 {
		return Config{}, fmt.Errorf("%w: lease_ttl must be >= 0", ErrInvalidConfig)
	}
	if c.LeaseTTL == 0 {
		c.LeaseTTL = DefaultLeaseTTL
	}

	if c.PollInterval < 0 {
		return Config{}, fmt.Errorf("%w: poll_interval must be >= 0", ErrInvalidConfig)
	}
	if c.PollInterval == 0 {
		c.PollInterval = DefaultPollInterval
	}

	if c.HeartbeatInterval < 0 {
		return Config{}, fmt.Errorf("%w: heartbeat_interval must be >= 0", ErrInvalidConfig)
	}
	if c.HeartbeatInterval == 0 {
		c.HeartbeatInterval = DefaultHeartbeatInterval
	}

	if c.ConsecutiveFailureLimit < 0 {
		return Config{}, fmt.Errorf("%w: consecutive_failure_limit must be >= 0", ErrInvalidConfig)
	}
	if c.ConsecutiveFailureLimit == 0 {
		c.ConsecutiveFailureLimit = DefaultConsecutiveFailureLimit
	}

	if c.ProfileWindow < 0 {
		return Config{}, fmt.Errorf("%w: profile_window must be >= 0", ErrInvalidConfig)
	}
	if c.ProfileWindow == 0 {
		c.ProfileWindow = DefaultProfileWindow
	}

	if strings.TrimSpace(c.InstanceID) == "" {
		if host, herr := os.Hostname(); herr == nil && strings.TrimSpace(host) != "" {
			c.InstanceID = host
		} else {
			c.InstanceID = DefaultInstanceID
		}
	}
	inst, err := domain.CleanLine("config.instance_id", c.InstanceID, domain.MaxActorLen)
	if err != nil || inst == "" {
		return Config{}, fmt.Errorf("%w: invalid instance_id %q", ErrInvalidConfig, c.InstanceID)
	}
	c.InstanceID = inst

	if math.IsNaN(c.AgingWeightPerMin) || math.IsInf(c.AgingWeightPerMin, 0) || c.AgingWeightPerMin < 0 {
		return Config{}, fmt.Errorf("%w: aging_weight_per_min must be finite and >= 0", ErrInvalidConfig)
	}
	if c.AgingWeightPerMin == 0 {
		c.AgingWeightPerMin = DefaultAgingWeightPerMin
	}

	order, err := domain.ParseRotationOrder(c.RotationOrder)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	c.RotationOrder = order

	return c, nil
}

// ActiveRunInfo describes a single currently executing run inside StatusSnapshot.
type ActiveRunInfo struct {
	leaseHolder    string
	RunID          int64          `json:"run_id"`
	QueueItemID    *int64         `json:"queue_item_id,omitempty"`
	ExperimentID   int64          `json:"experiment_id"`
	RepoID         int64          `json:"repo_id"`
	RepoSlug       string         `json:"repo_slug"`
	ExperimentSlug string         `json:"experiment_slug"`
	Backend        domain.Backend `json:"backend"`
	EstCPUMillis   int            `json:"est_cpu_millis"`
	EstMemMB       int            `json:"est_mem_mb"`
	Exclusive      bool           `json:"exclusive"`
	StartedAt      time.Time      `json:"started_at"`
}

// StatusSnapshot is a plain immutable snapshot of Engine vital signs, active
// workload consumption, queue counts, host pressure decision, and counters.
type StatusSnapshot struct {
	InstanceID        string                     `json:"instance_id"`
	Budget            domain.Budget              `json:"budget"`
	ActiveCPU         int                        `json:"active_cpu_millis"`
	ActiveMemMB       int                        `json:"active_mem_mb"`
	ActiveRuns        []ActiveRunInfo            `json:"active_runs"`
	QueueQueued       int                        `json:"queue_queued"`
	QueueRunning      int                        `json:"queue_running"`
	PausedExperiments int                        `json:"paused_experiments"` // items in the quarantined state
	QuarantineGauges  []telemetry.ItemQuarantine `json:"-"`
	RotationCycle     int64                      `json:"rotation_cycle"` // 0 until the cycle scheduler has run
	HostDecision      hostguard.Decision         `json:"host_decision"`
	Accepted          int64                      `json:"accepted"`
	Processed         int64                      `json:"processed"`
	Rejected          int64                      `json:"rejected"`
	Dropped           int64                      `json:"dropped"`
	Failed            int64                      `json:"failed"`
	CapturedAt        time.Time                  `json:"captured_at"`
}

// ToTelemetrySnapshot converts StatusSnapshot into a telemetry.SchedulerSnapshot.
func (s StatusSnapshot) ToTelemetrySnapshot() telemetry.SchedulerSnapshot {
	used := domain.Budget{
		CPUMillis: max(0, s.ActiveCPU),
		MemoryMB:  max(0, s.ActiveMemMB),
	}
	cpuRatio, memRatio := s.Budget.Utilization(used)
	running := s.QueueRunning
	if len(s.ActiveRuns) > running {
		running = len(s.ActiveRuns)
	}
	return telemetry.SchedulerSnapshot{
		Queued:         max(0, s.QueueQueued),
		Running:        max(0, running),
		PausedFailures: max(0, s.PausedExperiments),
		Quarantine:     slices.Clone(s.QuarantineGauges),
		RotationCycle:  max(0, s.RotationCycle),
		CPUBudgetRatio: cpuRatio,
		MemBudgetRatio: memRatio,
		Accepted:       max(0, s.Accepted),
		Processed:      max(0, s.Processed),
		Rejected:       max(0, s.Rejected),
		Dropped:        max(0, s.Dropped),
		CapturedAt:     s.CapturedAt,
	}
}

// ApplyResult summarizes a manifest apply operation.
type ApplyResult struct {
	Repo        domain.Repo         `json:"repo"`
	Experiments []domain.Experiment `json:"experiments"`
}

// RunNowOpts configures an immediate synchronous experiment execution.
type RunNowOpts struct {
	RepoSlug           domain.Slug
	ExpSlug            domain.Slug
	Seed               *int64
	SeedBase           *int64
	SeedCount          *int64
	Duration           time.Duration
	BackendOverride    domain.Backend
	StopOnFirstFailure bool
	LogStream          io.Writer
}

// CreateCampaignOpts configures campaign creation and initial queue expansion.
type CreateCampaignOpts struct {
	Slug        domain.Slug
	RepoSlug    domain.Slug
	ExpSlug     domain.Slug
	GoalType    domain.CampaignGoalType
	SeedStart   *int64
	SeedEnd     *int64
	SeedCount   *int64
	ChunkSize   int
	Duration    time.Duration
	Priority    *int
	TargetSeeds int64
	ParamsJSON  json.RawMessage
}

type campaignParams struct {
	ChunkSize   int   `json:"chunk_size,omitempty"`
	Priority    *int  `json:"priority,omitempty"`
	TargetSeeds int64 `json:"target_seeds,omitempty"`
}

// Engine coordinates repositories, experiments, campaigns, scheduling,
// immediate/daemon execution, resource profiling, replay, and artifact GC.
type Engine struct {
	cfg     Config
	st      *store.Store
	runners map[domain.Backend]runner.Runner
	emitter telemetry.Emitter
	guard   *hostguard.Guard
	logger  *slog.Logger

	clockMu sync.RWMutex
	clock   func() time.Time

	mu                sync.Mutex
	activeSlots       map[int64]ActiveRunInfo // keyed by slot key (queueItemID > 0 or synthetic negative key)
	nextSyntheticSlot int64
	repoLastRun       map[int64]time.Time
	queueQueued       int
	queueRunning      int
	pausedExperiments int
	quarantineGauge   []telemetry.ItemQuarantine
	commitProbe       func(ctx context.Context, localPath string) string
	lastHostDecision  hostguard.Decision
	hostBlockedPrev   bool

	accepted  atomic.Int64
	processed atomic.Int64
	rejected  atomic.Int64
	dropped   atomic.Int64
	failed    atomic.Int64

	daemonRunning atomic.Bool
	rotationCycle atomic.Int64 // current rotation cycle, 0 until the scheduler has run
}

// New constructs a validated Engine with injected dependencies and safe defaults.
func New(
	cfg Config,
	st *store.Store,
	runners map[domain.Backend]runner.Runner,
	emitter telemetry.Emitter,
	guard *hostguard.Guard,
	logger *slog.Logger,
) (*Engine, error) {
	if st == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidConfig)
	}
	normCfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}

	copiedRunners := make(map[domain.Backend]runner.Runner, len(runners))
	for backend, r := range runners {
		if r == nil {
			continue
		}
		if !backend.Valid() {
			return nil, fmt.Errorf("%w: invalid runner backend key %q", ErrInvalidConfig, backend)
		}
		if r.Backend() != backend {
			return nil, fmt.Errorf("%w: runner registered under %q reports backend %q", ErrInvalidConfig, backend, r.Backend())
		}
		copiedRunners[backend] = r
	}

	if emitter == nil {
		emitter = telemetry.NoopEmitter{}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Engine{
		cfg:              normCfg,
		st:               st,
		runners:          copiedRunners,
		emitter:          emitter,
		guard:            guard,
		logger:           logger.With("component", "engine", "instance", normCfg.InstanceID),
		clock:            func() time.Time { return time.Now().UTC() },
		activeSlots:      make(map[int64]ActiveRunInfo),
		repoLastRun:      make(map[int64]time.Time),
		lastHostDecision: hostguard.Decision{Allowed: true},
	}, nil
}

// Config returns a copy of the resolved Engine Config.
func (e *Engine) Config() Config {
	return e.cfg
}

// SetClock overrides the clock used by Engine (intended for deterministic tests).
// Passing nil resets to time.Now().UTC().
func (e *Engine) SetClock(fn func() time.Time) {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	if fn == nil {
		e.clock = func() time.Time { return time.Now().UTC() }
		return
	}
	e.clock = fn
}

func (e *Engine) now() time.Time {
	e.clockMu.RLock()
	fn := e.clock
	e.clockMu.RUnlock()
	t := fn().UTC()
	domain.Assert(!t.IsZero(), "engine clock returned zero time")
	return t
}

// Snapshot returns a plain immutable StatusSnapshot capturing current vital
// signs without performing I/O.
func (e *Engine) Snapshot() StatusSnapshot {
	e.mu.Lock()
	active := make([]ActiveRunInfo, 0, len(e.activeSlots))
	var activeCPU, activeMem int
	for _, info := range e.activeSlots {
		cp := info
		if info.QueueItemID != nil {
			v := *info.QueueItemID
			cp.QueueItemID = &v
		}
		active = append(active, cp)
		activeCPU += info.EstCPUMillis
		activeMem += info.EstMemMB
	}
	queued := e.queueQueued
	running := e.queueRunning
	if len(active) > running {
		running = len(active)
	}
	paused := e.pausedExperiments
	gauges := slices.Clone(e.quarantineGauge)
	hostDec := e.lastHostDecision.Clone()
	e.mu.Unlock()

	slices.SortFunc(active, func(a, b ActiveRunInfo) int {
		if !a.StartedAt.Equal(b.StartedAt) {
			if a.StartedAt.Before(b.StartedAt) {
				return -1
			}
			return 1
		}
		if a.RunID != b.RunID {
			if a.RunID < b.RunID {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ExperimentSlug, b.ExperimentSlug)
	})

	return StatusSnapshot{
		InstanceID:        e.cfg.InstanceID,
		Budget:            e.cfg.Budget,
		ActiveCPU:         activeCPU,
		ActiveMemMB:       activeMem,
		ActiveRuns:        active,
		QueueQueued:       queued,
		QueueRunning:      running,
		PausedExperiments: paused,
		QuarantineGauges:  gauges,
		RotationCycle:     e.rotationCycle.Load(),
		HostDecision:      hostDec,
		Accepted:          e.accepted.Load(),
		Processed:         e.processed.Load(),
		Rejected:          e.rejected.Load(),
		Dropped:           e.dropped.Load(),
		Failed:            e.failed.Load(),
		CapturedAt:        e.now(),
	}
}

func (e *Engine) refreshCachedCounts(ctx context.Context) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	queued, err := e.st.ListQueueItems(ctx, store.QueueFilter{Status: domain.QueueQueued})
	if err != nil {
		return
	}
	running, err := e.st.ListQueueItems(ctx, store.QueueFilter{
		Statuses: []domain.QueueStatus{domain.QueueLeased, domain.QueueRunning},
	})
	if err != nil {
		return
	}
	allExps, err := e.st.ListExperiments(ctx, store.ExperimentFilter{})
	if err != nil {
		return
	}
	quarantined := 0
	for _, x := range allExps {
		if x.Quarantine.State == domain.QuarantineQuarantined {
			quarantined++
		}
	}

	e.mu.Lock()
	e.queueQueued = len(queued)
	e.queueRunning = len(running)
	e.pausedExperiments = quarantined
	e.quarantineGauge = quarantineGauges(allExps)
	e.mu.Unlock()
}

// ---- Registry Operations ----

// AddRepo registers or updates a repository.
func (e *Engine) AddRepo(ctx context.Context, repo domain.Repo) (domain.Repo, error) {
	return e.st.UpsertRepo(ctx, repo)
}

// ListRepos returns all registered repositories ordered by slug.
func (e *Engine) ListRepos(ctx context.Context) ([]domain.Repo, error) {
	return e.st.ListRepos(ctx)
}

// GetRepo returns a repository by slug.
func (e *Engine) GetRepo(ctx context.Context, slug domain.Slug) (domain.Repo, error) {
	return e.st.GetRepoBySlug(ctx, slug)
}

// SyncRepo runs a bounded `git -C <localPath> fetch --prune` when the repo's
// localPath is a git repository and updates metadata_json in SQLite.
func (e *Engine) SyncRepo(ctx context.Context, slug domain.Slug) (domain.Repo, error) {
	repo, err := e.st.GetRepoBySlug(ctx, slug)
	if err != nil {
		return domain.Repo{}, err
	}

	meta := map[string]any{}
	if len(repo.MetadataJSON) > 0 {
		_ = json.Unmarshal(repo.MetadataJSON, &meta)
	}
	meta["last_synced_at"] = domain.FormatTime(e.now())

	if repo.LocalPath != "" {
		info, statErr := os.Stat(repo.LocalPath)
		if statErr != nil {
			return domain.Repo{}, fmt.Errorf("sync repo %s: stat local path %q: %w", slug, repo.LocalPath, statErr)
		}
		if !info.IsDir() {
			return domain.Repo{}, fmt.Errorf("%w: repo %s local_path %q is not a directory", domain.ErrInvalid, slug, repo.LocalPath)
		}

		isGit := isGitWorkTree(ctx, repo.LocalPath)
		meta["git_repo"] = isGit
		if isGit {
			if _, err := runBoundedGit(ctx, gitSyncTimeout, repo.LocalPath, "fetch", "--prune"); err != nil {
				return domain.Repo{}, fmt.Errorf("sync repo %s: git fetch --prune: %w", slug, err)
			}
			if head, err := runBoundedGit(ctx, gitProbeTimeout, repo.LocalPath, "rev-parse", "HEAD"); err == nil && head != "" {
				meta["head_commit"] = head
			}
			if branch, err := runBoundedGit(ctx, gitProbeTimeout, repo.LocalPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && branch != "" {
				meta["branch"] = branch
			}
		}
	}

	repo.MetadataJSON = domain.EncodePayload(meta)
	updated, err := e.st.UpsertRepo(ctx, repo)
	if err != nil {
		return domain.Repo{}, err
	}
	return updated, nil
}

func isGitWorkTree(ctx context.Context, dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	out, err := runBoundedGit(ctx, gitProbeTimeout, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.EqualFold(strings.TrimSpace(out), "true")
}

func runBoundedGit(ctx context.Context, timeout time.Duration, dir string, args ...string) (string, error) {
	gctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(gctx, "git", fullArgs...)
	var buf limitedBuffer
	buf.limit = maxGitOutputBytes
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		out := strings.TrimSpace(buf.String())
		if out != "" {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// ApplyManifestFile loads, validates, and idempotently applies a labexp/v1
// manifest file.
func (e *Engine) ApplyManifestFile(ctx context.Context, path string) (ApplyResult, error) {
	m, err := config.LoadFile(path)
	if err != nil {
		return ApplyResult{}, err
	}
	return e.ApplyManifest(ctx, m)
}

// ApplyManifest validates and idempotently upserts the manifest's repository
// and all experiment definitions (verifying templates via config.ValidateTemplates).
func (e *Engine) ApplyManifest(ctx context.Context, m config.Manifest) (ApplyResult, error) {
	repo, exps, err := m.ToDomain()
	if err != nil {
		return ApplyResult{}, err
	}
	for _, exp := range exps {
		if err := config.ValidateTemplates(exp.Spec, exp.SeedMode); err != nil {
			return ApplyResult{}, fmt.Errorf("experiment %s templates: %w", exp.Slug, err)
		}
	}

	savedRepo, err := e.st.UpsertRepo(ctx, repo)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("upsert repo %s: %w", repo.Slug, err)
	}

	_, boundExps, err := m.ToDomainWithRepoID(savedRepo.ID)
	if err != nil {
		return ApplyResult{}, err
	}

	savedExps := make([]domain.Experiment, 0, len(boundExps))
	for _, exp := range boundExps {
		saved, err := e.st.UpsertExperiment(ctx, exp)
		if err != nil {
			return ApplyResult{}, fmt.Errorf("upsert experiment %s/%s: %w", savedRepo.Slug, exp.Slug, err)
		}
		savedExps = append(savedExps, saved)
	}

	e.refreshCachedCounts(ctx)
	return ApplyResult{
		Repo:        savedRepo,
		Experiments: savedExps,
	}, nil
}

// ListExperiments returns experiments matching filter.
func (e *Engine) ListExperiments(ctx context.Context, filter store.ExperimentFilter) ([]domain.Experiment, error) {
	return e.st.ListExperiments(ctx, filter)
}

// GetExperiment looks up an experiment by (repoSlug, expSlug).
func (e *Engine) GetExperiment(ctx context.Context, repoSlug, expSlug domain.Slug) (domain.Experiment, error) {
	return e.st.GetExperiment(ctx, repoSlug, expSlug)
}

// SetExperimentEnabled enables or disables an experiment by (repoSlug, expSlug).
func (e *Engine) SetExperimentEnabled(ctx context.Context, repoSlug, expSlug domain.Slug, enabled bool) error {
	exp, err := e.st.GetExperiment(ctx, repoSlug, expSlug)
	if err != nil {
		return err
	}
	if err := e.st.SetExperimentEnabled(ctx, exp.ID, enabled); err != nil {
		return err
	}
	e.refreshCachedCounts(ctx)
	return nil
}

// GetProfile returns the rolling resource profile for expID.
func (e *Engine) GetProfile(ctx context.Context, expID int64) (domain.ResourceProfile, error) {
	return e.st.GetResourceProfile(ctx, expID)
}

// ListProfiles returns all rolling resource profiles.
func (e *Engine) ListProfiles(ctx context.Context) ([]domain.ResourceProfile, error) {
	return e.st.ListResourceProfiles(ctx)
}

// ListRuns returns runs matching filter.
func (e *Engine) ListRuns(ctx context.Context, filter store.RunFilter) ([]domain.Run, error) {
	return e.st.ListRuns(ctx, filter)
}

// GetRun returns a run and its optional RunResource (nil if not yet recorded).
func (e *Engine) GetRun(ctx context.Context, runID int64) (domain.Run, *domain.RunResource, error) {
	run, err := e.st.GetRun(ctx, runID)
	if err != nil {
		return domain.Run{}, nil, err
	}
	rr, err := e.st.GetRunResource(ctx, runID)
	if errors.Is(err, store.ErrNotFound) {
		return run, nil, nil
	}
	if err != nil {
		return domain.Run{}, nil, err
	}
	return run, &rr, nil
}

// Query executes a bounded read-only SQL statement against the store.
func (e *Engine) Query(ctx context.Context, sqlText string, limit int, timeout time.Duration) (*store.QueryResult, error) {
	return e.st.Query(ctx, sqlText, limit, timeout)
}

// ---- Immediate Execution & Replay ----

// RunNow executes an experiment immediately without queueing, persists run and
// resource measurements in SQLite, recomputes its rolling resource profile,
// emits telemetry, and returns the completed Run and RunResource.
func (e *Engine) RunNow(ctx context.Context, opts RunNowOpts) (domain.Run, domain.RunResource, error) {
	exp, err := e.st.GetExperiment(ctx, opts.RepoSlug, opts.ExpSlug)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	repo, err := e.st.GetRepoByID(ctx, exp.RepoID)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}

	backend := exp.Backend
	if opts.BackendOverride != "" {
		if !opts.BackendOverride.Valid() {
			return domain.Run{}, domain.RunResource{}, fmt.Errorf("%w: invalid backend override %q", domain.ErrInvalid, opts.BackendOverride)
		}
		backend = opts.BackendOverride
	}

	seedBase, seedCount, duration, err := resolveRunInputs(exp, opts)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}

	runCtx, slotKey, release, err := e.reserveForegroundSlot(ctx, repo, exp, backend)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	defer release()

	e.accepted.Add(1)
	return e.executeRun(runCtx, runExecParams{
		slotKey:            slotKey,
		repo:               repo,
		exp:                exp,
		backend:            backend,
		attempt:            1,
		seedBase:           seedBase,
		seedCount:          seedCount,
		duration:           duration,
		stopOnFirstFailure: opts.StopOnFirstFailure,
		logStream:          opts.LogStream,
	})
}

// Replay loads a prior run and its experiment, re-runs the exact recorded seed
// range (or single overridden seed), links traceability via Attempt = prev+1
// and a run.replayed event, and persists the new Run and RunResource.
func (e *Engine) Replay(ctx context.Context, runID int64, seedOverride *int64, logStream io.Writer) (domain.Run, domain.RunResource, error) {
	return e.ReplayWith(ctx, runID, seedOverride, logStream, ReplayOptions{})
}

// ReplayWith is Replay with options. For an artifact-bound run it defaults to
// the bundle of the recorded artifact commit (rebuilt if it was collected,
// refused if the rebuilt digest differs); opts.Current runs the newest bundle.
func (e *Engine) ReplayWith(ctx context.Context, runID int64, seedOverride *int64, logStream io.Writer, opts ReplayOptions) (domain.Run, domain.RunResource, error) {
	prevRun, err := e.st.GetRun(ctx, runID)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	exp, err := e.st.GetExperimentByID(ctx, prevRun.ExperimentID)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	repo, err := e.st.GetRepoByID(ctx, exp.RepoID)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}

	var seedBase, seedCount *int64
	if seedOverride != nil {
		if *seedOverride <= 0 {
			return domain.Run{}, domain.RunResource{}, fmt.Errorf("%w: seed override must be > 0, got %d", domain.ErrInvalid, *seedOverride)
		}
		b := *seedOverride
		c := int64(1)
		seedBase = &b
		seedCount = &c
	} else if prevRun.SeedBase != nil && prevRun.SeedCount != nil {
		b := *prevRun.SeedBase
		c := *prevRun.SeedCount
		seedBase = &b
		seedCount = &c
	}

	inputs, err := e.st.GetReplayInputs(ctx, runID)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	var duration time.Duration
	stopOnFailure := seedOverride != nil
	if inputs != nil {
		exp.Kind, exp.SeedMode, exp.Spec = inputs.Kind, inputs.SeedMode, inputs.Spec
		duration = inputs.Duration
		stopOnFailure = stopOnFailure || inputs.StopOnFirstFailure
	} else if exp.SeedMode == domain.SeedModeDuration {
		if prevRun.QueueItemID != nil {
			if qi, qerr := e.st.GetQueueItem(ctx, *prevRun.QueueItemID); qerr == nil && qi.DurationSec != nil && *qi.DurationSec > 0 {
				duration = time.Duration(*qi.DurationSec) * time.Second
			}
		}
		if duration <= 0 {
			duration = time.Duration(resolveDurationSec(exp, 0)) * time.Second
		}
	}

	backend := prevRun.Backend
	if !backend.Valid() {
		backend = exp.Backend
	}

	pin, err := e.replayPin(ctx, prevRun, repo, opts)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}

	runCtx, slotKey, release, err := e.reserveForegroundSlot(ctx, repo, exp, backend)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	defer release()

	e.accepted.Add(1)
	newRun, resource, runErr := e.executeRun(runCtx, runExecParams{
		slotKey:            slotKey,
		repo:               repo,
		exp:                exp,
		backend:            backend,
		campaignID:         prevRun.CampaignID,
		attempt:            prevRun.Attempt + 1,
		seedBase:           seedBase,
		seedCount:          seedCount,
		duration:           duration,
		stopOnFirstFailure: stopOnFailure,
		logStream:          logStream,
		pin:                pin,
	})
	if newRun.ID > 0 {
		rid := newRun.ID
		payload := map[string]any{
			"source_run_id": prevRun.ID,
			"attempt":       newRun.Attempt,
			"seed_override": seedOverride != nil,
		}
		if seedBase != nil {
			payload["seed_base"] = *seedBase
		}
		if seedCount != nil {
			payload["seed_count"] = *seedCount
		}
		if _, evErr := e.st.AppendEvent(context.WithoutCancel(ctx), domain.Event{
			EntityType:  "run",
			EntityID:    &rid,
			EventType:   "run.replayed",
			PayloadJSON: domain.EncodePayload(payload),
		}); evErr != nil {
			e.logger.Warn("failed to append run.replayed event", "run_id", newRun.ID, "err", evErr)
		}
	}
	return newRun, resource, runErr
}

func resolveRunInputs(exp domain.Experiment, opts RunNowOpts) (*int64, *int64, time.Duration, error) {
	if opts.Duration < 0 {
		return nil, nil, 0, fmt.Errorf("%w: duration must be >= 0", domain.ErrInvalid)
	}
	if opts.Seed != nil && (opts.SeedBase != nil || opts.SeedCount != nil) {
		return nil, nil, 0, fmt.Errorf("%w: cannot specify both seed and seed_base/seed_count", domain.ErrInvalid)
	}

	var seedBase, seedCount *int64
	switch {
	case opts.Seed != nil:
		if *opts.Seed <= 0 {
			return nil, nil, 0, fmt.Errorf("%w: seed must be > 0, got %d", domain.ErrInvalid, *opts.Seed)
		}
		b := *opts.Seed
		c := int64(1)
		seedBase = &b
		seedCount = &c
	case opts.SeedBase != nil || opts.SeedCount != nil:
		var b, c int64
		if opts.SeedBase != nil {
			b = *opts.SeedBase
		} else {
			b = 1
		}
		if opts.SeedCount != nil {
			c = *opts.SeedCount
		} else {
			c = 1
		}
		if err := domain.ValidateSeedRange(b, c); err != nil {
			return nil, nil, 0, err
		}
		seedBase = &b
		seedCount = &c
	case exp.SeedMode.UsesSeeds():
		_, defChunk, _ := exp.Spec.EffectiveChunkBounds()
		b := exp.SeedCursor
		if b <= 0 {
			b = 1
		}
		c := int64(defChunk)
		if err := domain.ValidateSeedRange(b, c); err != nil {
			return nil, nil, 0, err
		}
		seedBase = &b
		seedCount = &c
	}

	duration := opts.Duration
	if exp.SeedMode == domain.SeedModeDuration && duration == 0 {
		duration = time.Duration(resolveDurationSec(exp, 0)) * time.Second
	}
	return seedBase, seedCount, duration, nil
}

type runExecParams struct {
	leaseHolder        string
	slotKey            int64
	repo               domain.Repo
	exp                domain.Experiment
	backend            domain.Backend
	queueItemID        *int64
	campaignID         *int64
	attempt            int
	seedBase           *int64
	seedCount          *int64
	duration           time.Duration
	stopOnFirstFailure bool
	logStream          io.Writer
	pin                *artifactPin // replay: run this artifact commit, not the current one
	cycle              int64
	cyclePosition      int
}

func (e *Engine) executeRun(ctx context.Context, p runExecParams) (domain.Run, domain.RunResource, error) {
	r, ok := e.runners[p.backend]
	if !ok {
		return domain.Run{}, domain.RunResource{}, fmt.Errorf("%w: %s", ErrNoRunner, p.backend)
	}

	if p.attempt <= 0 {
		p.attempt = 1
	}

	// Resolve the code this run executes and its identity (plan B13, B7)
	// before any row exists: an artifact-bound item with nothing to run skips
	// its turn instead of burning a run.
	tn, err := e.resolveTurn(ctx, p.repo, p.leaseHolder != "", p.pin)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}
	p.repo = tn.repo

	// Capture host metrics at run start if guard is configured (best effort).
	var hostLoadStart float64
	var hostMemAvailMB int64
	if e.guard != nil {
		if dec, err := e.guard.Check(ctx); err == nil {
			hostLoadStart = dec.Reading.Load1m
			hostMemAvailMB = dec.Reading.MemAvailMB
		}
	}

	startedAt := e.now()
	createdRun, err := e.createRunWithArtifactDir(ctx, p, tn, startedAt)
	if err != nil {
		return domain.Run{}, domain.RunResource{}, err
	}

	e.updateActiveSlotRunID(p.slotKey, createdRun.ID)
	e.recordRepoRunTime(p.repo.ID, startedAt)

	expCopy := p.exp
	expCopy.Backend = p.backend
	expCopy.Spec = p.exp.Spec.Clone()

	req := runner.Request{
		RunID:              createdRun.ID,
		Repo:               p.repo,
		Experiment:         expCopy,
		SeedBase:           p.seedBase,
		SeedCount:          p.seedCount,
		Duration:           p.duration,
		ArtifactDir:        createdRun.ArtifactDir,
		StopOnFirstFailure: p.stopOnFirstFailure,
		LogStream:          p.logStream,
		Identity:           tn.identity,
		Cycle:              p.cycle,
		CyclePosition:      p.cyclePosition,
	}

	var res runner.Result
	var execErr error
	if tn.refusal != nil {
		res, execErr = refuseRun(req, expCopy.Spec.Command.Argv, tn.refusal, startedAt, e.now())
	} else {
		res, execErr = r.Execute(ctx, req)
	}

	// Always finalize the run row using a bounded non-canceled cleanup context
	// so shutdown/cancellation never leaves orphaned "running" rows.
	finalizeCtx, cancelFinalize := context.WithTimeout(context.WithoutCancel(ctx), finalizeGraceTimeout)
	defer cancelFinalize()

	finishedAt := e.now()
	if execErr == nil && !res.FinishedAt.IsZero() {
		finishedAt = res.FinishedAt.UTC()
	}
	if finishedAt.Before(createdRun.StartedAt) {
		finishedAt = createdRun.StartedAt
	}
	durMS := finishedAt.Sub(createdRun.StartedAt).Milliseconds()
	if durMS < 0 {
		durMS = 0
	}

	var update store.RunFinishUpdate
	var resource domain.RunResource

	if execErr != nil {
		update = store.RunFinishUpdate{
			RunID:              createdRun.ID,
			Status:             domain.RunInfraError,
			FailureFingerprint: "runner_error",
			FailureClass:       domain.InfraClass("runner"),
			FinishedAt:         finishedAt,
			DurationMS:         durMS,
		}
		resource = domain.RunResource{
			RunID:           createdRun.ID,
			WallMS:          durMS,
			HostLoad1mStart: hostLoadStart,
			HostMemAvailMB:  hostMemAvailMB,
			RecordedAt:      finishedAt,
		}
	} else {
		status := res.Status
		if !status.Terminal() {
			status = domain.RunInfraError
		}
		update = store.RunFinishUpdate{
			RunID:     createdRun.ID,
			Status:    status,
			GitCommit: res.GitCommit, ImageDigest: res.ImageDigest, Toolchain: res.Toolchain, ResolvedArgv: res.ResolvedArgv,
			ExitCode:           res.ExitCode,
			Signal:             res.Signal,
			SeedsPassed:        res.Parsed.SeedsPassed,
			SeedsFailed:        res.Parsed.SeedsFailed,
			SeedsSkipped:       res.Parsed.SeedsSkipped,
			FailureFingerprint: res.Parsed.FailureFingerprint,
			ReplayCmd:          res.Parsed.ReplayCmd,
			FinishedAt:         finishedAt,
			DurationMS:         durMS,
		}
		if status == domain.RunFailed || status == domain.RunIncomplete || status == domain.RunInfraError {
			update.FailureClass = res.Parsed.FailureClass
			update.FailedSeeds = res.Parsed.FailedSeeds
		}
		resource = res.Resource
		resource.RunID = createdRun.ID
		if resource.WallMS == 0 {
			resource.WallMS = durMS
		}
		if resource.HostLoad1mStart == 0 && hostLoadStart > 0 {
			resource.HostLoad1mStart = hostLoadStart
		}
		if resource.HostMemAvailMB == 0 && hostMemAvailMB > 0 {
			resource.HostMemAvailMB = hostMemAvailMB
		}
		if resource.RecordedAt.IsZero() {
			resource.RecordedAt = finishedAt
		}
	}

	finishedRun, finErr := e.st.FinishRun(finalizeCtx, update, resource)
	if finErr != nil {
		return createdRun, resource, errors.Join(execErr, fmt.Errorf("finish run %d: %w", createdRun.ID, finErr))
	}

	e.processed.Add(1)
	if finishedRun.Status != domain.RunPassed {
		e.failed.Add(1)
	}
	e.writeRepro(p, finishedRun, update.FailedSeeds, execErr)
	e.recordRepoRunTime(p.repo.ID, finishedAt)

	// Recompute rolling resource profile (best effort; does not fail a completed run).
	if err := e.recomputeProfile(finalizeCtx, p.exp); err != nil {
		e.logger.Warn("failed to recompute resource profile", "experiment_id", p.exp.ID, "err", err)
	}

	// Emit run telemetry + flush (best effort; never inverts core SLA).
	e.emitRunTelemetry(finalizeCtx, p.repo, p.exp, finishedRun, resource)

	if execErr != nil {
		return finishedRun, resource, execErr
	}
	return finishedRun, resource, nil
}

func (e *Engine) createRunWithArtifactDir(ctx context.Context, p runExecParams, tn turn, startedAt time.Time) (domain.Run, error) {
	baseDir := filepath.Join(e.cfg.ArtifactRoot, p.repo.Slug.String(), p.exp.Slug.String())
	run := domain.Run{
		QueueItemID:   p.queueItemID,
		CampaignID:    p.campaignID,
		ExperimentID:  p.exp.ID,
		Attempt:       p.attempt,
		Backend:       p.backend,
		Argv:          p.exp.Spec.Command.Argv,
		SeedBase:      p.seedBase,
		SeedCount:     p.seedCount,
		Status:        domain.RunRunning,
		ArtifactDir:   baseDir,
		StartedAt:     startedAt,
		Cycle:         p.cycle,
		CyclePosition: p.cyclePosition,
	}
	tn.applyTo(&run)
	// B4: the run row carries the assertions state the runner will apply.
	state := domain.AssertionsStateFor(p.exp.Spec, p.backend)
	run.AssertionsMode, run.AssertionsOn = state.Mode, state.On
	inputs := store.ReplayInputs{
		Kind: p.exp.Kind, SeedMode: p.exp.SeedMode, Spec: p.exp.Spec,
		Duration: p.duration, StopOnFirstFailure: p.stopOnFirstFailure,
	}
	if p.leaseHolder != "" {
		return e.st.CreateQueuedExecution(ctx, run, inputs, p.leaseHolder)
	}
	return e.st.CreateExecution(ctx, run, inputs)
}

func (e *Engine) recomputeProfile(ctx context.Context, exp domain.Experiment) error {
	samples, err := e.st.RecentCompletedRunsForProfile(ctx, exp.ID, e.cfg.ProfileWindow)
	if err != nil {
		return err
	}
	prev, err := e.st.GetResourceProfile(ctx, exp.ID)
	if errors.Is(err, store.ErrNotFound) {
		prev = domain.ResourceProfile{ExperimentID: exp.ID}
	} else if err != nil {
		return err
	}
	prof := domain.ComputeResourceProfile(samples, exp.Spec, prev)
	prof.ExperimentID = exp.ID
	_, err = e.st.UpsertResourceProfile(ctx, prof)
	return err
}

func (e *Engine) emitRunTelemetry(ctx context.Context, repo domain.Repo, exp domain.Experiment, run domain.Run, res domain.RunResource) {
	tctx, cancel := context.WithTimeout(ctx, telemetryOpTimeout)
	defer cancel()

	seedCursor := exp.SeedCursor
	if freshExp, err := e.st.GetExperimentByID(tctx, exp.ID); err == nil {
		seedCursor = freshExp.SeedCursor
	}

	var dur time.Duration
	if run.DurationMS != nil && *run.DurationMS > 0 {
		dur = time.Duration(*run.DurationMS) * time.Millisecond
	} else if res.WallMS > 0 {
		dur = time.Duration(res.WallMS) * time.Millisecond
	}
	finishedAt := e.now()
	if run.FinishedAt != nil {
		finishedAt = *run.FinishedAt
	}

	rec := telemetry.RunRecord{
		Repo:         repo.Slug.String(),
		Experiment:   exp.Slug.String(),
		Kind:         exp.Kind,
		Backend:      run.Backend,
		Status:       run.Status,
		Duration:     dur,
		CPUSeconds:   float64(res.CPUUserMS+res.CPUSysMS) / 1000.0,
		PeakRSSBytes: res.PeakRSSBytes,
		SeedsPassed:  run.SeedsPassed,
		SeedsFailed:  run.SeedsFailed,
		SeedsSkipped: run.SeedsSkipped,
		SeedCursor:   seedCursor,
		FinishedAt:   finishedAt,
	}

	if err := e.emitter.RecordRun(tctx, rec); err != nil {
		e.logger.Warn("telemetry RecordRun failed", "run_id", run.ID, "err", err)
	}
	if err := e.emitter.Flush(tctx); err != nil {
		e.logger.Warn("telemetry Flush failed", "run_id", run.ID, "err", err)
	}
}

func (e *Engine) reserveForegroundSlot(ctx context.Context, repo domain.Repo, exp domain.Experiment, backend domain.Backend) (context.Context, int64, func(), error) {
	if e.guard != nil {
		decision, err := e.guard.Check(ctx)
		if ctx.Err() != nil {
			return nil, 0, nil, ctx.Err()
		}
		if err != nil {
			return nil, 0, nil, fmt.Errorf("%w: %v", ErrHostGuardBlocked, err)
		}
		if !decision.Allowed {
			e.rejected.Add(1)
			return nil, 0, nil, fmt.Errorf("%w: %s", ErrHostGuardBlocked, strings.Join(decision.Reasons, ", "))
		}
	}

	holder := rand.Text()
	slot, ok := e.reserveSlot(repo, exp, backend, nil, holder)
	if !ok {
		e.rejected.Add(1)
		return nil, 0, nil, fmt.Errorf("%w: experiment exceeds available scheduler capacity", ErrHostGuardBlocked)
	}
	admission := e.admission()
	admission.Cost = domain.Budget{CPUMillis: exp.Spec.Resources.EstCPUMillis, MemoryMB: exp.Spec.Resources.EstMemoryMB}
	admission.Exclusive = exp.Exclusive
	if err := e.st.AcquireForegroundLease(ctx, holder, exp.ID, e.cfg.LeaseTTL, admission); err != nil {
		e.removeActiveSlot(slot)
		if errors.Is(err, store.ErrCapacity) {
			e.rejected.Add(1)
			err = fmt.Errorf("%w: %w", ErrHostGuardBlocked, err)
		}
		return nil, 0, nil, err
	}
	runCtx, stopRenewal := e.renewExecutionLease(ctx, func(ctx context.Context) error {
		return e.st.RenewForegroundLease(ctx, holder, e.cfg.LeaseTTL)
	})
	return runCtx, slot, func() {
		defer e.removeActiveSlot(slot)
		stopRenewal()
		finalize, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeGraceTimeout)
		defer cancel()
		if err := e.st.ReleaseForegroundLease(finalize, holder); err != nil {
			e.logger.Warn("release foreground lease failed", "holder", holder, "err", err)
		}
	}, nil
}

func (e *Engine) admission() store.Admission {
	return store.Admission{Budget: e.cfg.Budget, MaxRuns: e.cfg.MaxConcurrentRuns}
}

// reserveSlot checks and records capacity under one lock. An HTTP replay
// may arrive after the daemon has planned its batch and before it dispatches.
func (e *Engine) reserveSlot(repo domain.Repo, exp domain.Experiment, backend domain.Backend, item *domain.QueueItem, holder string) (int64, bool) {
	info := ActiveRunInfo{
		leaseHolder:  holder,
		ExperimentID: exp.ID, RepoID: repo.ID, RepoSlug: repo.Slug.String(),
		ExperimentSlug: exp.Slug.String(), Backend: backend, Exclusive: exp.Exclusive,
		EstCPUMillis: exp.Spec.Resources.EstCPUMillis, EstMemMB: exp.Spec.Resources.EstMemoryMB,
		StartedAt: e.now(),
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.activeSlots) >= e.cfg.MaxConcurrentRuns || (info.Exclusive && len(e.activeSlots) > 0) {
		return 0, false
	}
	remaining := e.cfg.Budget
	for _, active := range e.activeSlots {
		if active.Exclusive {
			return 0, false
		}
		remaining.CPUMillis -= active.EstCPUMillis
		remaining.MemoryMB -= active.EstMemMB
	}
	var key int64
	if item != nil {
		key = item.ID
		if _, exists := e.activeSlots[key]; exists {
			return 0, false
		}
		info.QueueItemID = &item.ID
		info.EstCPUMillis, info.EstMemMB = item.EstCPUMillis, item.EstMemMB
	} else {
		e.nextSyntheticSlot--
		key = e.nextSyntheticSlot
	}
	if info.EstCPUMillis > remaining.CPUMillis || info.EstMemMB > remaining.MemoryMB {
		return 0, false
	}
	e.activeSlots[key] = info
	return key, true
}

func (e *Engine) updateActiveSlotRunID(slotKey, runID int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if info, ok := e.activeSlots[slotKey]; ok {
		info.RunID = runID
		e.activeSlots[slotKey] = info
	}
}

func (e *Engine) removeActiveSlot(slotKey int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.activeSlots, slotKey)
}

func (e *Engine) recordRepoRunTime(repoID int64, ts time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if prev, ok := e.repoLastRun[repoID]; !ok || ts.After(prev) {
		e.repoLastRun[repoID] = ts
	}
}

// ---- Campaigns & Queue ----

// CreateCampaign creates a campaign and expands bounded goals (once,
// seed_range, seed_count, duration) into initial queue items sized from the
// experiment's resource profile (or cold-start spec defaults). Continuous
// campaigns are refilled incrementally by RefillContinuous.
func (e *Engine) CreateCampaign(ctx context.Context, opts CreateCampaignOpts) (domain.Campaign, []domain.QueueItem, error) {
	if !opts.GoalType.Valid() {
		return domain.Campaign{}, nil, fmt.Errorf("%w: invalid campaign goal_type %q", domain.ErrInvalid, opts.GoalType)
	}
	if opts.ChunkSize < 0 {
		return domain.Campaign{}, nil, fmt.Errorf("%w: chunk_size must be >= 0", domain.ErrInvalid)
	}
	if opts.Duration < 0 {
		return domain.Campaign{}, nil, fmt.Errorf("%w: duration must be >= 0", domain.ErrInvalid)
	}
	if opts.TargetSeeds < 0 {
		return domain.Campaign{}, nil, fmt.Errorf("%w: target_seeds must be >= 0", domain.ErrInvalid)
	}
	if opts.Priority != nil && (*opts.Priority < 0 || *opts.Priority > domain.MaxPriority) {
		return domain.Campaign{}, nil, fmt.Errorf("%w: priority %d outside [0, %d]", domain.ErrInvalid, *opts.Priority, domain.MaxPriority)
	}

	exp, err := e.st.GetExperiment(ctx, opts.RepoSlug, opts.ExpSlug)
	if err != nil {
		return domain.Campaign{}, nil, err
	}

	prof, profErr := e.st.GetResourceProfile(ctx, exp.ID)
	hasProf := profErr == nil
	if profErr != nil && !errors.Is(profErr, store.ErrNotFound) {
		return domain.Campaign{}, nil, profErr
	}

	priority := exp.Priority
	if opts.Priority != nil {
		priority = *opts.Priority
	}

	chunkSize := resolveChunkSize(exp, prof, hasProf, opts.ChunkSize)

	slug := opts.Slug
	if slug.IsZero() {
		slug, err = e.generateCampaignSlug(exp.Slug)
		if err != nil {
			return domain.Campaign{}, nil, err
		}
	}

	paramsObj := map[string]any{}
	if len(opts.ParamsJSON) > 0 {
		if err := json.Unmarshal(opts.ParamsJSON, &paramsObj); err != nil {
			return domain.Campaign{}, nil, fmt.Errorf("%w: campaign params_json must be a JSON object", domain.ErrInvalid)
		}
	}
	if opts.ChunkSize > 0 {
		paramsObj["chunk_size"] = opts.ChunkSize
	}
	if opts.Priority != nil {
		paramsObj["priority"] = *opts.Priority
	}
	if opts.TargetSeeds > 0 {
		paramsObj["target_seeds"] = opts.TargetSeeds
	}

	camp := domain.Campaign{
		Slug:         slug,
		ExperimentID: exp.ID,
		GoalType:     opts.GoalType,
		Status:       domain.CampaignActive,
		ParamsJSON:   domain.EncodePayload(paramsObj),
	}

	var savedCamp domain.Campaign
	var enqueued []domain.QueueItem
	err = e.st.WriteQueue(ctx, func(w *store.QueueWriter) error {
		var plannedItems []domain.QueueItem

		switch opts.GoalType {
		case domain.GoalOnce:
			var sBase, sCount *int64
			var durSec *int
			if exp.SeedMode.UsesSeeds() {
				b := int64(1)
				if opts.SeedStart != nil {
					b = *opts.SeedStart
				}
				c := int64(1)
				if opts.SeedCount != nil {
					c = *opts.SeedCount
				}
				if err := domain.ValidateSeedRange(b, c); err != nil {
					return err
				}
				sBase, sCount = &b, &c
			} else if exp.SeedMode == domain.SeedModeDuration {
				d := resolveDurationSec(exp, opts.Duration)
				durSec = &d
			}
			estCPU, estMem, estDur := estimateQueueResources(exp, prof, hasProf, durSec)
			plannedItems = append(plannedItems, domain.QueueItem{
				ExperimentID:   exp.ID,
				Priority:       priority,
				SeedBase:       sBase,
				SeedCount:      sCount,
				DurationSec:    durSec,
				EstCPUMillis:   estCPU,
				EstMemMB:       estMem,
				EstDurationSec: estDur,
				Status:         domain.QueueQueued,
			})

		case domain.GoalSeedRange:
			if opts.SeedStart == nil || opts.SeedEnd == nil {
				return fmt.Errorf("%w: seed_range campaign requires seed_start and seed_end", domain.ErrInvalid)
			}
			if *opts.SeedStart <= 0 || *opts.SeedEnd < *opts.SeedStart || *opts.SeedEnd == math.MaxInt64 {
				return fmt.Errorf("%w: invalid seed_range [%d, %d]", domain.ErrInvalid, *opts.SeedStart, *opts.SeedEnd)
			}
			totalCount := *opts.SeedEnd - *opts.SeedStart + 1
			sr, err := domain.NewSeedRange(*opts.SeedStart, totalCount)
			if err != nil {
				return err
			}
			chunks, err := splitBounded(sr, int64(chunkSize))
			if err != nil {
				return err
			}
			start, end := *opts.SeedStart, *opts.SeedEnd
			camp.SeedStart = &start
			camp.SeedEnd = &end
			estCPU, estMem, estDur := estimateQueueResources(exp, prof, hasProf, nil)
			for _, ch := range chunks {
				b, c := ch.Base, ch.Count
				plannedItems = append(plannedItems, domain.QueueItem{
					ExperimentID:   exp.ID,
					Priority:       priority,
					SeedBase:       &b,
					SeedCount:      &c,
					EstCPUMillis:   estCPU,
					EstMemMB:       estMem,
					EstDurationSec: estDur,
					Status:         domain.QueueQueued,
				})
			}

		case domain.GoalSeedCount:
			var count int64
			switch {
			case opts.SeedCount != nil:
				count = *opts.SeedCount
			case opts.SeedStart != nil && opts.SeedEnd != nil && *opts.SeedEnd >= *opts.SeedStart:
				count = *opts.SeedEnd - *opts.SeedStart + 1
			default:
				return fmt.Errorf("%w: seed_count campaign requires positive seed_count", domain.ErrInvalid)
			}
			if count <= 0 {
				return fmt.Errorf("%w: seed_count must be > 0, got %d", domain.ErrInvalid, count)
			}

			// Pre-check chunk count bound before advancing cursor.
			numChunks := 1 + (count-1)/int64(chunkSize)
			if numChunks > MaxCampaignInitialChunks {
				return fmt.Errorf("%w: campaign expands to %d chunks, max is %d", domain.ErrInvalid, numChunks, MaxCampaignInitialChunks)
			}

			var sr domain.SeedRange
			if opts.SeedStart != nil {
				sr, err = domain.NewSeedRange(*opts.SeedStart, count)
				if err != nil {
					return err
				}
			} else {
				sr, err = w.AdvanceSeedCursor(ctx, exp.ID, count)
				if err != nil {
					return err
				}
			}
			chunks, err := splitBounded(sr, int64(chunkSize))
			if err != nil {
				return err
			}
			start, end := sr.Base, sr.Last()
			camp.SeedStart = &start
			camp.SeedEnd = &end
			estCPU, estMem, estDur := estimateQueueResources(exp, prof, hasProf, nil)
			for _, ch := range chunks {
				b, c := ch.Base, ch.Count
				plannedItems = append(plannedItems, domain.QueueItem{
					ExperimentID:   exp.ID,
					Priority:       priority,
					SeedBase:       &b,
					SeedCount:      &c,
					EstCPUMillis:   estCPU,
					EstMemMB:       estMem,
					EstDurationSec: estDur,
					Status:         domain.QueueQueued,
				})
			}

		case domain.GoalDuration:
			if opts.Duration <= 0 {
				return fmt.Errorf("%w: duration campaign requires positive duration", domain.ErrInvalid)
			}
			d := max(1, int(math.Ceil(opts.Duration.Seconds())))
			camp.DurationSec = &d
			estCPU, estMem, estDur := estimateQueueResources(exp, prof, hasProf, &d)
			plannedItems = append(plannedItems, domain.QueueItem{
				ExperimentID:   exp.ID,
				Priority:       priority,
				DurationSec:    &d,
				EstCPUMillis:   estCPU,
				EstMemMB:       estMem,
				EstDurationSec: estDur,
				Status:         domain.QueueQueued,
			})

		case domain.GoalContinuous:
			if opts.Duration > 0 {
				d := max(1, int(math.Ceil(opts.Duration.Seconds())))
				camp.DurationSec = &d
			}
			if opts.TargetSeeds > 0 {
				t := opts.TargetSeeds
				camp.SeedEnd = &t
			}
		}

		savedCamp, err = w.CreateCampaign(ctx, camp)
		if err != nil {
			return err
		}

		enqueued = make([]domain.QueueItem, 0, len(plannedItems))
		cid := savedCamp.ID
		for _, qi := range plannedItems {
			qi.CampaignID = &cid
			savedQI, err := w.EnqueueItem(ctx, qi)
			if err != nil {
				return fmt.Errorf("enqueue campaign %s item: %w", savedCamp.Slug, err)
			}
			enqueued = append(enqueued, savedQI)
		}
		return nil
	})
	if err != nil {
		return domain.Campaign{}, nil, err
	}

	if len(enqueued) > 0 {
		e.accepted.Add(int64(len(enqueued)))
	}
	e.refreshCachedCounts(ctx)
	return savedCamp, enqueued, nil
}

func splitBounded(sr domain.SeedRange, chunkSize int64) ([]domain.SeedRange, error) {
	if chunkSize <= 0 {
		return nil, fmt.Errorf("%w: chunk size must be > 0", domain.ErrInvalid)
	}
	numChunks := 1 + (sr.Count-1)/chunkSize
	if numChunks > MaxCampaignInitialChunks {
		return nil, fmt.Errorf("%w: campaign expands to %d chunks, max is %d", domain.ErrInvalid, numChunks, MaxCampaignInitialChunks)
	}
	return sr.Split(chunkSize)
}

func (e *Engine) generateCampaignSlug(expSlug domain.Slug) (domain.Slug, error) {
	suffix := fmt.Sprintf("-%s-%s", e.now().Format("20060102t150405"), strings.ToLower(rand.Text()))
	prefix := expSlug.String()
	maxPrefix := domain.MaxSlugLen - len(suffix)
	if maxPrefix < 1 {
		prefix = "c"
	} else if len(prefix) > maxPrefix {
		prefix = strings.TrimRight(prefix[:maxPrefix], "._-")
		if prefix == "" {
			prefix = "c"
		}
	}
	return domain.ParseSlug(prefix + suffix)
}

func resolveChunkSize(exp domain.Experiment, prof domain.ResourceProfile, hasProf bool, override int) int {
	minChunk, defChunk, maxChunk := exp.Spec.EffectiveChunkBounds()
	if override > 0 {
		return override
	}
	if hasProf && prof.SampleCount > 0 && prof.RecommendedChunkSize > 0 {
		v := prof.RecommendedChunkSize
		if v < minChunk {
			return minChunk
		}
		if v > maxChunk {
			return maxChunk
		}
		return v
	}
	return defChunk
}

func resolveDurationSec(exp domain.Experiment, override time.Duration) int {
	if override > 0 {
		return max(1, int(math.Ceil(override.Seconds())))
	}
	if exp.Spec.TargetDurationSec > 0 {
		return exp.Spec.TargetDurationSec
	}
	if exp.Backend == domain.BackendK8sScenario {
		// Leave room inside the overall deadline for setup and assertions.
		return max(1, min(domain.DefaultTargetDurationSec, exp.Spec.Resources.TimeoutSec/2))
	}
	return max(1, exp.Spec.Resources.TimeoutSec)
}

func estimateQueueResources(exp domain.Experiment, prof domain.ResourceProfile, hasProf bool, durSec *int) (cpuMillis, memMB, durationSec int) {
	cpuMillis = exp.Spec.Resources.EstCPUMillis
	if hasProf && prof.SampleCount > 0 && prof.P95CPUMillis > 0 {
		if prof.P95CPUMillis > math.MaxInt32 {
			cpuMillis = math.MaxInt32
		} else {
			cpuMillis = int(prof.P95CPUMillis)
		}
	}
	if cpuMillis <= 0 {
		cpuMillis = 1
	}

	memMB = exp.Spec.Resources.EstMemoryMB
	if hasProf && prof.SampleCount > 0 && prof.P95PeakRSSBytes > 0 {
		mb := (prof.P95PeakRSSBytes-1)/bytesPerMiB + 1
		if mb > math.MaxInt32 {
			memMB = math.MaxInt32
		} else if mb > 0 {
			memMB = int(mb)
		}
	}
	if memMB <= 0 {
		memMB = 1
	}

	switch {
	case durSec != nil && *durSec > 0:
		durationSec = *durSec
	case hasProf && prof.SampleCount > 0 && prof.P90DurationMS > 0:
		durationSec = max(1, int((prof.P90DurationMS+999)/1000))
	case exp.Spec.TargetDurationSec > 0:
		durationSec = exp.Spec.TargetDurationSec
	default:
		durationSec = max(1, exp.Spec.Resources.TimeoutSec)
	}
	return cpuMillis, memMB, durationSec
}

// ListCampaigns returns campaigns matching filter.
func (e *Engine) ListCampaigns(ctx context.Context, filter store.CampaignFilter) ([]domain.Campaign, error) {
	return e.st.ListCampaigns(ctx, filter)
}

// GetCampaign returns a campaign by slug.
func (e *Engine) GetCampaign(ctx context.Context, slug domain.Slug) (domain.Campaign, error) {
	return e.st.GetCampaign(ctx, slug)
}

// PauseCampaign transitions a campaign to paused.
func (e *Engine) PauseCampaign(ctx context.Context, slug domain.Slug) (domain.Campaign, error) {
	camp, err := e.st.GetCampaign(ctx, slug)
	if err != nil {
		return domain.Campaign{}, err
	}
	if err := e.st.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignPaused); err != nil {
		return domain.Campaign{}, err
	}
	return e.st.GetCampaignByID(ctx, camp.ID)
}

// ResumeCampaign transitions a paused campaign back to active.
func (e *Engine) ResumeCampaign(ctx context.Context, slug domain.Slug) (domain.Campaign, error) {
	camp, err := e.st.GetCampaign(ctx, slug)
	if err != nil {
		return domain.Campaign{}, err
	}
	if err := e.st.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignActive); err != nil {
		return domain.Campaign{}, err
	}
	return e.st.GetCampaignByID(ctx, camp.ID)
}

// CancelCampaign cancels a campaign and all of its currently queued items.
func (e *Engine) CancelCampaign(ctx context.Context, slug domain.Slug) (domain.Campaign, int, error) {
	camp, err := e.st.GetCampaign(ctx, slug)
	if err != nil {
		return domain.Campaign{}, 0, err
	}
	if err := e.st.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignCanceled); err != nil {
		return domain.Campaign{}, 0, err
	}
	items, err := e.st.ListQueueItems(ctx, store.QueueFilter{
		CampaignID: camp.ID,
		Status:     domain.QueueQueued,
	})
	if err != nil {
		return domain.Campaign{}, 0, err
	}
	canceled := 0
	for _, qi := range items {
		if err := e.st.CancelQueueItem(ctx, qi.ID); err != nil {
			if errors.Is(err, store.ErrInvalidState) {
				continue
			}
			return domain.Campaign{}, canceled, err
		}
		canceled++
	}
	e.refreshCachedCounts(ctx)
	updated, err := e.st.GetCampaignByID(ctx, camp.ID)
	return updated, canceled, err
}

// ListQueue returns queue items matching filter.
func (e *Engine) ListQueue(ctx context.Context, filter store.QueueFilter) ([]domain.QueueItem, error) {
	return e.st.ListQueueItems(ctx, filter)
}

// CancelQueueItem cancels a single non-terminal queue item.
func (e *Engine) CancelQueueItem(ctx context.Context, id int64) error {
	if err := e.st.CancelQueueItem(ctx, id); err != nil {
		return err
	}
	e.refreshCachedCounts(ctx)
	return nil
}

// PlanQueue computes a side-effect-free dry-run scheduling plan using
// budgetOverride (when non-nil) or the engine's configured Budget.
func (e *Engine) PlanQueue(ctx context.Context, budgetOverride *domain.Budget) (PlanResult, error) {
	budget := e.cfg.Budget
	if budgetOverride != nil {
		if err := budgetOverride.Validate(); err != nil {
			return PlanResult{}, err
		}
		budget = *budgetOverride
	}

	active, candidates, repoLastRun, _, _, err := e.gatherSchedulingInputs(ctx)
	if err != nil {
		return PlanResult{}, err
	}
	return PlanBatch(budget, e.cfg.MaxConcurrentRuns, active, candidates, repoLastRun, e.now(), e.cfg.AgingWeightPerMin), nil
}

func (e *Engine) gatherSchedulingInputs(ctx context.Context) (
	active []ActiveSlot,
	candidates []Candidate,
	repoLastRun map[int64]time.Time,
	expByID map[int64]domain.Experiment,
	repoByID map[int64]domain.Repo,
	err error,
) {
	now := e.now()

	exps, err := e.st.ListExperiments(ctx, store.ExperimentFilter{})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	expByID = make(map[int64]domain.Experiment, len(exps))
	for _, ex := range exps {
		expByID[ex.ID] = ex
	}

	repos, err := e.st.ListRepos(ctx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	repoByID = make(map[int64]domain.Repo, len(repos))
	for _, rp := range repos {
		repoByID[rp.ID] = rp
	}

	campaigns, err := e.st.ListCampaigns(ctx, store.CampaignFilter{})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	campStatus := make(map[int64]domain.CampaignStatus, len(campaigns))
	for _, c := range campaigns {
		campStatus[c.ID] = c.Status
	}

	// Build active slots from in-memory tracked slots plus any foreign live leases.
	seenQueueIDs := make(map[int64]struct{})
	seenForeground := make(map[string]struct{})
	e.mu.Lock()
	for _, info := range e.activeSlots {
		var qid int64
		if info.QueueItemID != nil {
			qid = *info.QueueItemID
			seenQueueIDs[qid] = struct{}{}
		} else {
			seenForeground[info.leaseHolder] = struct{}{}
		}
		active = append(active, ActiveSlot{
			QueueItemID:  qid,
			RunID:        info.RunID,
			ExperimentID: info.ExperimentID,
			RepoID:       info.RepoID,
			EstCPUMillis: info.EstCPUMillis,
			EstMemMB:     info.EstMemMB,
			Exclusive:    info.Exclusive,
		})
	}
	repoLastRun = make(map[int64]time.Time, len(e.repoLastRun))
	maps.Copy(repoLastRun, e.repoLastRun)
	e.mu.Unlock()

	liveLeased, err := e.st.ListQueueItems(ctx, store.QueueFilter{
		Statuses: []domain.QueueStatus{domain.QueueLeased, domain.QueueRunning},
	})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, qi := range liveLeased {
		if _, exists := seenQueueIDs[qi.ID]; exists {
			continue
		}
		if !qi.LeaseLive(now) {
			continue
		}
		exp, ok := expByID[qi.ExperimentID]
		if !ok {
			continue
		}
		active = append(active, ActiveSlot{
			QueueItemID:  qi.ID,
			ExperimentID: qi.ExperimentID,
			RepoID:       exp.RepoID,
			EstCPUMillis: qi.EstCPUMillis,
			EstMemMB:     qi.EstMemMB,
			Exclusive:    exp.Exclusive,
		})
	}

	foreground, err := e.st.ListForegroundLeases(ctx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, lease := range foreground {
		if _, seen := seenForeground[lease.Holder]; seen {
			continue
		}
		if lease.QueueItemID != nil {
			if _, seen := seenQueueIDs[*lease.QueueItemID]; seen {
				continue
			}
		}
		exp, ok := expByID[lease.ExperimentID]
		if !ok {
			continue
		}
		active = append(active, ActiveSlot{
			ExperimentID: exp.ID, RepoID: exp.RepoID,
			EstCPUMillis: lease.Cost.CPUMillis, EstMemMB: lease.Cost.MemoryMB, Exclusive: lease.Exclusive,
		})
	}

	// Seed repoLastRun from recent runs for any repo not yet cached.
	recentRuns, err := e.st.ListRuns(ctx, store.RunFilter{Limit: 100})
	if err == nil {
		for _, r := range recentRuns {
			exp, ok := expByID[r.ExperimentID]
			if !ok {
				continue
			}
			ts := r.StartedAt
			if r.FinishedAt != nil && r.FinishedAt.After(ts) {
				ts = *r.FinishedAt
			}
			if prev, exists := repoLastRun[exp.RepoID]; !exists || ts.After(prev) {
				repoLastRun[exp.RepoID] = ts
			}
		}
	}

	queued, err := e.st.ListQueueItems(ctx, store.QueueFilter{
		Status:  domain.QueueQueued,
		ReadyAt: &now,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}

	candidates = make([]Candidate, 0, len(queued))
	for _, qi := range queued {
		if _, activeLocally := seenQueueIDs[qi.ID]; activeLocally {
			continue
		}
		exp, ok := expByID[qi.ExperimentID]
		if !ok || !exp.Enabled {
			continue
		}
		if qi.CampaignID != nil {
			if st, ok := campStatus[*qi.CampaignID]; ok && st != domain.CampaignActive {
				continue
			}
		}
		candidates = append(candidates, Candidate{
			Item:      qi,
			RepoID:    exp.RepoID,
			RepoSlug:  exp.RepoSlug.String(),
			ExpSlug:   exp.Slug.String(),
			Exclusive: exp.Exclusive,
		})
	}

	return active, candidates, repoLastRun, expByID, repoByID, nil
}

func (e *Engine) maybeCompleteCampaign(ctx context.Context, campaignID int64) {
	camp, err := e.st.GetCampaignByID(ctx, campaignID)
	if err != nil || camp.Status != domain.CampaignActive {
		return
	}
	if camp.GoalType == domain.GoalContinuous {
		return
	}
	remaining, err := e.st.ListQueueItems(ctx, store.QueueFilter{
		CampaignID: campaignID,
		Statuses:   []domain.QueueStatus{domain.QueueQueued, domain.QueueLeased, domain.QueueRunning},
		Limit:      1,
	})
	if err != nil || len(remaining) > 0 {
		return
	}
	if err := e.st.UpdateCampaignStatus(ctx, campaignID, domain.CampaignCompleted); err != nil {
		e.logger.Warn("failed to mark campaign completed", "campaign_id", campaignID, "err", err)
	}
}

// writeRepro writes REPRO.md and context.json into the artifact dir of every
// failed, incomplete or infra_error run (a canceled run has no failure to
// reproduce). Best effort: a write error is logged, never fails the run.
func (e *Engine) writeRepro(p runExecParams, run domain.Run, failedSeeds []domain.FailedSeed, execErr error) {
	switch run.Status {
	case domain.RunFailed, domain.RunIncomplete, domain.RunInfraError:
	default:
		return
	}
	var stdout, stderr io.Reader
	if f, err := os.Open(filepath.Join(run.ArtifactDir, "stdout.log")); err == nil {
		defer f.Close()
		stdout = f
	}
	if f, err := os.Open(filepath.Join(run.ArtifactDir, "stderr.log")); err == nil {
		defer f.Close()
		stderr = f
	}
	lines := parser.FailureExcerpt(p.exp.Spec.Command.Parser, stdout, stderr, parser.MaxExcerptLines)
	c := runner.NewReproContext(run, p.repo.Slug.String()+"/"+p.exp.Slug.String(), p.exp.Spec, failedSeeds, lines)
	if execErr != nil {
		c.Error = execErr.Error()
	}
	if c.Artifact != nil && p.repo.Artifact != "" {
		c.Artifact.Store = artifactStoreRoot(p.repo)
		c.HarnessDir = filepath.Join(c.Artifact.Store, "artifacts", c.Artifact.Name, c.Artifact.Commit, p.exp.Spec.Command.WorkDir)
	} else if p.repo.LocalPath != "" {
		c.HarnessDir = filepath.Join(p.repo.LocalPath, p.exp.Spec.Command.WorkDir)
	}
	// Name this run's store in every labexp command (Stage 1 fresh-agent
	// reproduction: a bare `labexp replay` would use the default store).
	c.DB, c.ArtifactRoot = e.st.Path(), e.cfg.ArtifactRoot
	if c.DB != "" {
		prefix := "LABEXP_DB=" + shellQuote(c.DB) + " LABEXP_ARTIFACTS=" + shellQuote(c.ArtifactRoot) + " "
		if c.Artifact != nil && c.Artifact.Store != "" {
			prefix += "LABEXT_STORE=" + shellQuote(c.Artifact.Store) + " "
		}
		c.ReplayAll = prefix + c.ReplayAll
		for i := range c.FailedSeeds {
			c.FailedSeeds[i].LabexpReplay = prefix + c.FailedSeeds[i].LabexpReplay
		}
	}
	if err := runner.WriteRepro(run.ArtifactDir, c); err != nil {
		e.logger.Warn("failed to write REPRO.md", "run_id", run.ID, "err", err)
	}
}

// shellQuote single-quotes s for a POSIX shell when it holds anything but
// plain path characters.
func shellQuote(s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r == '/' || r == '.' || r == '_' || r == '-' || r == '+' || r == ':' || r == '@' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
