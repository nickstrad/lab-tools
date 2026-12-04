package domain

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// Repo represents a registered source repository containing experiments.
type Repo struct {
	ID        int64  `json:"id"`
	Slug      Slug   `json:"slug"`
	GitURL    string `json:"git_url"`
	LocalPath string `json:"local_path"`
	// Artifact names a labext artifact the repo's items run from (plan B13).
	// It is the alternative to LocalPath: the daemon resolves the artifact
	// store's current pointer once per run. ArtifactStore is the store root
	// ("" means the default).
	Artifact      string          `json:"artifact,omitempty"`
	ArtifactStore string          `json:"artifact_store,omitempty"`
	DefaultRef    string          `json:"default_ref"`
	MetadataJSON  json.RawMessage `json:"metadata_json"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// Validate checks Repo invariants. ID == 0 means not yet persisted.
func (r Repo) Validate() error {
	if r.ID < 0 {
		return invalid("repo.id must be >= 0")
	}
	if r.Slug.IsZero() {
		return invalid("repo.slug is required")
	}
	if _, err := CleanLine("repo.git_url", r.GitURL, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("repo.local_path", r.LocalPath, MaxPathLen); err != nil {
		return err
	}
	if _, err := CleanLine("repo.default_ref", r.DefaultRef, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("repo.artifact", r.Artifact, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("repo.artifact_store", r.ArtifactStore, MaxPathLen); err != nil {
		return err
	}
	if r.Artifact != "" && r.LocalPath != "" {
		return invalid("repo %s sets both artifact and local_path; use exactly one", r.Slug)
	}
	if r.Artifact == "" && r.ArtifactStore != "" {
		return invalid("repo.artifact_store requires repo.artifact")
	}
	if err := validateJSONObject("repo.metadata_json", r.MetadataJSON); err != nil {
		return err
	}
	if !r.CreatedAt.IsZero() && !r.UpdatedAt.IsZero() && r.UpdatedAt.Before(r.CreatedAt) {
		return invalid("repo.updated_at precedes created_at")
	}
	return nil
}

// Experiment represents a registered experiment definition under a repo.
type Experiment struct {
	ID         int64          `json:"id"`
	RepoID     int64          `json:"repo_id"`
	RepoSlug   Slug           `json:"repo_slug,omitempty"`
	Slug       Slug           `json:"slug"`
	Kind       ExperimentKind `json:"kind"`
	Backend    Backend        `json:"backend"`
	SeedMode   SeedMode       `json:"seed_mode"`
	Spec       ExperimentSpec `json:"spec"`
	Enabled    bool           `json:"enabled"`
	Priority   int            `json:"priority"`
	Exclusive  bool           `json:"exclusive"`
	SeedCursor int64          `json:"seed_cursor"`
	SeedTarget int64          `json:"seed_target"`
	// Quarantine is the automatic failure quarantine, separate from Enabled.
	// It is owned by the engine and never written by manifest apply.
	Quarantine Quarantine `json:"quarantine"`
	// QueuePosition is the item's 1-based position in labexp/labext/queue.yaml,
	// set by `labexp registry sync` (B1); nil when the item is not listed. The
	// rotation's round-robin order follows it.
	QueuePosition *int      `json:"queue_position,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Validate checks Experiment invariants.
func (e Experiment) Validate() error {
	if e.ID < 0 {
		return invalid("experiment.id must be >= 0")
	}
	if e.RepoID <= 0 {
		return invalid("experiment.repo_id must be > 0")
	}
	if e.Slug.IsZero() {
		return invalid("experiment.slug is required")
	}
	if err := e.Spec.Validate(e.Kind, e.Backend, e.SeedMode); err != nil {
		return err
	}
	if e.Priority < 0 || e.Priority > MaxPriority {
		return invalid("experiment.priority %d outside [0, %d]", e.Priority, MaxPriority)
	}
	if e.SeedCursor < 1 {
		return invalid("experiment.seed_cursor must be >= 1, got %d", e.SeedCursor)
	}
	if e.SeedTarget < 0 {
		return invalid("experiment.seed_target must be >= 0, got %d", e.SeedTarget)
	}
	if err := e.Quarantine.Validate(); err != nil {
		return err
	}
	if !e.CreatedAt.IsZero() && !e.UpdatedAt.IsZero() && e.UpdatedAt.Before(e.CreatedAt) {
		return invalid("experiment.updated_at precedes created_at")
	}
	return nil
}

// Campaign represents a goal-oriented series of runs for an experiment.
type Campaign struct {
	ID           int64            `json:"id"`
	Slug         Slug             `json:"slug"`
	ExperimentID int64            `json:"experiment_id"`
	GoalType     CampaignGoalType `json:"goal_type"`
	SeedStart    *int64           `json:"seed_start,omitempty"`
	SeedEnd      *int64           `json:"seed_end,omitempty"`
	DurationSec  *int             `json:"duration_sec,omitempty"`
	Status       CampaignStatus   `json:"status"`
	ParamsJSON   json.RawMessage  `json:"params_json"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
	CompletedAt  *time.Time       `json:"completed_at,omitempty"`
}

// Validate checks Campaign invariants.
func (c Campaign) Validate() error {
	if c.ID < 0 {
		return invalid("campaign.id must be >= 0")
	}
	if c.Slug.IsZero() {
		return invalid("campaign.slug is required")
	}
	if c.ExperimentID <= 0 {
		return invalid("campaign.experiment_id must be > 0")
	}
	if !c.GoalType.Valid() {
		return invalid("campaign.goal_type %q is invalid", c.GoalType)
	}
	if !c.Status.Valid() {
		return invalid("campaign.status %q is invalid", c.Status)
	}
	switch c.GoalType {
	case GoalSeedRange:
		if c.SeedStart == nil || c.SeedEnd == nil {
			return invalid("seed_range campaign requires seed_start and seed_end")
		}
		if *c.SeedStart <= 0 || *c.SeedEnd < *c.SeedStart {
			return invalid("seed_range requires 0 < seed_start <= seed_end")
		}
		if *c.SeedEnd == math.MaxInt64 {
			return invalid("seed_end must be < MaxInt64 to prevent overflow")
		}
	case GoalSeedCount:
		if c.SeedStart != nil && *c.SeedStart <= 0 {
			return invalid("seed_count seed_start must be > 0")
		}
		if c.SeedEnd != nil && *c.SeedEnd <= 0 {
			return invalid("seed_count seed_end must be > 0")
		}
	case GoalDuration:
		if c.DurationSec == nil || *c.DurationSec <= 0 {
			return invalid("duration campaign requires duration_sec > 0")
		}
	case GoalOnce, GoalContinuous:
		if c.DurationSec != nil && *c.DurationSec <= 0 {
			return invalid("campaign duration_sec must be > 0 when set")
		}
	}
	if err := validateJSONObject("campaign.params_json", c.ParamsJSON); err != nil {
		return err
	}
	if !c.CreatedAt.IsZero() && !c.UpdatedAt.IsZero() && c.UpdatedAt.Before(c.CreatedAt) {
		return invalid("campaign.updated_at precedes created_at")
	}
	if c.CompletedAt != nil && !c.CreatedAt.IsZero() && c.CompletedAt.Before(c.CreatedAt) {
		return invalid("campaign.completed_at precedes created_at")
	}
	return nil
}

// QueueItem is a schedulable unit of work awaiting or holding a lease.
type QueueItem struct {
	ID             int64           `json:"id"`
	CampaignID     *int64          `json:"campaign_id,omitempty"`
	ExperimentID   int64           `json:"experiment_id"`
	Priority       int             `json:"priority"`
	SeedBase       *int64          `json:"seed_base,omitempty"`
	SeedCount      *int64          `json:"seed_count,omitempty"`
	DurationSec    *int            `json:"duration_sec,omitempty"`
	ParamsJSON     json.RawMessage `json:"params_json"`
	EstCPUMillis   int             `json:"est_cpu_millis"`
	EstMemMB       int             `json:"est_mem_mb"`
	EstDurationSec int             `json:"est_duration_sec"`
	Status         QueueStatus     `json:"status"`
	LeaseHolder    string          `json:"lease_holder,omitempty"`
	LeaseExpiresAt *time.Time      `json:"lease_expires_at,omitempty"`
	NotBefore      *time.Time      `json:"not_before,omitempty"`
	Cycle          int64           `json:"cycle,omitempty"`          // rotation cycle that issued the turn; 0 = none
	CyclePosition  int             `json:"cycle_position,omitempty"` // 1-based turn index within the cycle
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// Validate checks QueueItem invariants.
func (q QueueItem) Validate() error {
	if q.ID < 0 {
		return invalid("queue_item.id must be >= 0")
	}
	if q.CampaignID != nil && *q.CampaignID <= 0 {
		return invalid("queue_item.campaign_id must be > 0 when set")
	}
	if q.ExperimentID <= 0 {
		return invalid("queue_item.experiment_id must be > 0")
	}
	if q.Cycle < 0 || q.CyclePosition < 0 || (q.Cycle == 0) != (q.CyclePosition == 0) {
		return invalid("queue_item.cycle and cycle_position must both be > 0 or both be 0")
	}
	if q.Priority < 0 || q.Priority > MaxPriority {
		return invalid("queue_item.priority %d outside [0, %d]", q.Priority, MaxPriority)
	}
	if (q.SeedBase == nil) != (q.SeedCount == nil) {
		return invalid("queue_item.seed_base and seed_count must be set together")
	}
	if q.SeedBase != nil {
		if err := ValidateSeedRange(*q.SeedBase, *q.SeedCount); err != nil {
			return err
		}
	}
	if q.DurationSec != nil && *q.DurationSec <= 0 {
		return invalid("queue_item.duration_sec must be > 0 when set")
	}
	if err := validateJSONObject("queue_item.params_json", q.ParamsJSON); err != nil {
		return err
	}
	if q.EstCPUMillis <= 0 {
		return invalid("queue_item.est_cpu_millis must be > 0")
	}
	if q.EstMemMB <= 0 {
		return invalid("queue_item.est_mem_mb must be > 0")
	}
	if q.EstDurationSec <= 0 {
		return invalid("queue_item.est_duration_sec must be > 0")
	}
	if !q.Status.Valid() {
		return invalid("queue_item.status %q is invalid", q.Status)
	}
	if q.Status == QueueLeased || q.Status == QueueRunning {
		if strings.TrimSpace(q.LeaseHolder) == "" || q.LeaseExpiresAt == nil {
			return invalid("queue_item in status %s requires lease_holder and lease_expires_at", q.Status)
		}
	}
	if q.LeaseHolder != "" {
		if _, err := CleanLine("queue_item.lease_holder", q.LeaseHolder, MaxActorLen); err != nil {
			return err
		}
	}
	if !q.CreatedAt.IsZero() && !q.UpdatedAt.IsZero() && q.UpdatedAt.Before(q.CreatedAt) {
		return invalid("queue_item.updated_at precedes created_at")
	}
	return nil
}

// LeaseLive reports whether the queue item currently holds an unexpired lease.
func (q QueueItem) LeaseLive(now time.Time) bool {
	return (q.Status == QueueLeased || q.Status == QueueRunning) &&
		q.LeaseHolder != "" && q.LeaseExpiresAt != nil && q.LeaseExpiresAt.After(now)
}

// LeaseExpired reports whether the queue item is leased/running with an expired lease.
func (q QueueItem) LeaseExpired(now time.Time) bool {
	return (q.Status == QueueLeased || q.Status == QueueRunning) &&
		q.LeaseExpiresAt != nil && !q.LeaseExpiresAt.After(now)
}

// Run records one concrete execution attempt of an experiment.
type Run struct {
	ID                 int64        `json:"id"`
	QueueItemID        *int64       `json:"queue_item_id,omitempty"`
	CampaignID         *int64       `json:"campaign_id,omitempty"`
	ExperimentID       int64        `json:"experiment_id"`
	Attempt            int          `json:"attempt"`
	Backend            Backend      `json:"backend"`
	GitCommit          string       `json:"git_commit"`
	ImageDigest        string       `json:"image_digest"`
	Toolchain          string       `json:"toolchain"`
	Argv               []string     `json:"argv"`
	SeedBase           *int64       `json:"seed_base,omitempty"`
	SeedCount          *int64       `json:"seed_count,omitempty"`
	SeedsPassed        int64        `json:"seeds_passed"`
	SeedsFailed        int64        `json:"seeds_failed"`
	SeedsSkipped       int64        `json:"seeds_skipped"`
	Status             RunStatus    `json:"status"`
	ExitCode           *int         `json:"exit_code,omitempty"`
	Signal             string       `json:"signal,omitempty"`
	FailureFingerprint string       `json:"failure_fingerprint"`
	FailureClass       FailureClass `json:"failure_class,omitempty"`
	ReplayCmd          string       `json:"replay_cmd"`
	ArtifactDir        string       `json:"artifact_dir"`
	StartedAt          time.Time    `json:"started_at"`
	FinishedAt         *time.Time   `json:"finished_at,omitempty"`
	DurationMS         *int64       `json:"duration_ms,omitempty"`
	// Run identity (plan B7, B13): which code and which labexp produced it.
	ArtifactName    string `json:"artifact_name,omitempty"`
	ArtifactCommit  string `json:"artifact_commit,omitempty"`
	ArtifactDigest  string `json:"artifact_digest,omitempty"`
	GitDirty        bool   `json:"git_dirty,omitempty"`
	GitStatusDigest string `json:"git_status_digest,omitempty"`
	LabexpVersion   string `json:"labexp_version,omitempty"`

	AssertionsMode AssertionMode `json:"assertions_mode,omitempty"`
	AssertionsOn   *bool         `json:"assertions_on,omitempty"` // nil: unknown

	Cycle         int64 `json:"cycle,omitempty"`
	CyclePosition int   `json:"cycle_position,omitempty"`
}

// Validate checks Run invariants.
func (r Run) Validate() error {
	if r.AssertionsMode != "" && !r.AssertionsMode.Valid() {
		return invalid("run.assertions_mode %q is invalid", r.AssertionsMode)
	}
	if r.AssertionsOn != nil && r.AssertionsMode == "" {
		return invalid("run.assertions_on is set without an assertions mode")
	}
	if r.ID < 0 {
		return invalid("run.id must be >= 0")
	}
	if r.QueueItemID != nil && *r.QueueItemID <= 0 {
		return invalid("run.queue_item_id must be > 0 when set")
	}
	if r.CampaignID != nil && *r.CampaignID <= 0 {
		return invalid("run.campaign_id must be > 0 when set")
	}
	if r.ExperimentID <= 0 {
		return invalid("run.experiment_id must be > 0")
	}
	if r.Cycle < 0 || r.CyclePosition < 0 || (r.Cycle == 0) != (r.CyclePosition == 0) {
		return invalid("run.cycle and cycle_position must both be > 0 or both be 0")
	}
	if r.Attempt <= 0 {
		return invalid("run.attempt must be > 0")
	}
	if !r.Backend.Valid() {
		return invalid("run.backend %q is invalid", r.Backend)
	}
	if len(r.Argv) > MaxArgvItems {
		return invalid("run.argv has %d items, max is %d", len(r.Argv), MaxArgvItems)
	}
	for _, a := range r.Argv {
		if _, err := CleanText("run.argv", a, MaxArgLen); err != nil {
			return err
		}
	}
	if (r.SeedBase == nil) != (r.SeedCount == nil) {
		return invalid("run.seed_base and seed_count must be set together")
	}
	if r.SeedBase != nil {
		if err := ValidateSeedRange(*r.SeedBase, *r.SeedCount); err != nil {
			return err
		}
	}
	if r.SeedsPassed < 0 || r.SeedsFailed < 0 || r.SeedsSkipped < 0 {
		return invalid("run seed counters must be >= 0")
	}
	if !r.Status.Valid() {
		return invalid("run.status %q is invalid", r.Status)
	}
	if _, err := CleanLine("run.artifact_dir", r.ArtifactDir, MaxPathLen); err != nil || strings.TrimSpace(r.ArtifactDir) == "" {
		return invalid("run.artifact_dir is required")
	}
	if err := r.FailureClass.Validate(); err != nil {
		return err
	}
	if r.Status == RunPassed && r.FailureClass != ClassNone {
		return invalid("run.failure_class %q is set on a passed run", r.FailureClass)
	}
	for _, field := range []struct {
		name  string
		value string
		limit int
	}{
		{"run.git_commit", r.GitCommit, MaxLineLen},
		{"run.image_digest", r.ImageDigest, MaxLineLen},
		{"run.toolchain", r.Toolchain, MaxLineLen},
		{"run.signal", r.Signal, MaxLineLen},
		{"run.failure_fingerprint", r.FailureFingerprint, MaxLineLen},
		{"run.replay_cmd", r.ReplayCmd, MaxTextLen},
		{"run.artifact_name", r.ArtifactName, MaxLineLen},
		{"run.artifact_commit", r.ArtifactCommit, MaxLineLen},
		{"run.artifact_digest", r.ArtifactDigest, MaxLineLen},
		{"run.git_status_digest", r.GitStatusDigest, MaxLineLen},
		{"run.labexp_version", r.LabexpVersion, MaxLineLen},
	} {
		if _, err := CleanLine(field.name, field.value, field.limit); err != nil {
			return err
		}
	}
	if r.FinishedAt != nil && !r.StartedAt.IsZero() && r.FinishedAt.Before(r.StartedAt) {
		return invalid("run.finished_at precedes started_at")
	}
	if r.DurationMS != nil && *r.DurationMS < 0 {
		return invalid("run.duration_ms must be >= 0")
	}
	return nil
}

// RunResource stores measured resource consumption for a completed run.
type RunResource struct {
	RunID                int64     `json:"run_id"`
	WallMS               int64     `json:"wall_ms"`
	CPUUserMS            int64     `json:"cpu_user_ms"`
	CPUSysMS             int64     `json:"cpu_sys_ms"`
	PeakRSSBytes         int64     `json:"peak_rss_bytes"`
	DiskWrittenBytes     int64     `json:"disk_written_bytes"`
	OOMKilled            bool      `json:"oom_killed"`
	HostLoad1mStart      float64   `json:"host_load_1m_start"`
	HostMemAvailMB       int64     `json:"host_mem_avail_mb"`
	K8sPodName           string    `json:"k8s_pod_name"`
	K8sTerminationReason string    `json:"k8s_termination_reason"`
	RecordedAt           time.Time `json:"recorded_at"`
}

// Validate checks RunResource invariants.
func (rr RunResource) Validate() error {
	if rr.RunID <= 0 {
		return invalid("run_resource.run_id must be > 0")
	}
	if rr.WallMS < 0 || rr.CPUUserMS < 0 || rr.CPUSysMS < 0 || rr.PeakRSSBytes < 0 || rr.DiskWrittenBytes < 0 {
		return invalid("run_resource measurements must be >= 0")
	}
	if rr.HostLoad1mStart < 0 || math.IsNaN(rr.HostLoad1mStart) || math.IsInf(rr.HostLoad1mStart, 0) {
		return invalid("run_resource.host_load_1m_start must be finite and >= 0")
	}
	if rr.HostMemAvailMB < 0 {
		return invalid("run_resource.host_mem_avail_mb must be >= 0")
	}
	if _, err := CleanLine("run_resource.k8s_pod_name", rr.K8sPodName, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("run_resource.k8s_termination_reason", rr.K8sTerminationReason, MaxLineLen); err != nil {
		return err
	}
	return nil
}

// ResourceProfile stores rolling learned cost estimates for an experiment.
type ResourceProfile struct {
	ExperimentID         int64     `json:"experiment_id"`
	SampleCount          int       `json:"sample_count"`
	P50DurationMS        int64     `json:"p50_duration_ms"`
	P90DurationMS        int64     `json:"p90_duration_ms"`
	MSPerSeedP90         float64   `json:"ms_per_seed_p90"`
	P95PeakRSSBytes      int64     `json:"p95_peak_rss_bytes"`
	P95CPUMillis         int64     `json:"p95_cpu_millis"`
	OOMCount             int       `json:"oom_count"`
	RecommendedChunkSize int       `json:"recommended_chunk_size"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// Validate checks ResourceProfile invariants.
func (p ResourceProfile) Validate() error {
	if p.ExperimentID <= 0 {
		return invalid("resource_profile.experiment_id must be > 0")
	}
	if p.SampleCount < 0 {
		return invalid("resource_profile.sample_count must be >= 0")
	}
	if p.P50DurationMS < 0 || p.P90DurationMS < 0 || p.P90DurationMS < p.P50DurationMS {
		return invalid("resource_profile duration percentiles must satisfy 0 <= p50 <= p90")
	}
	if p.MSPerSeedP90 < 0 || math.IsNaN(p.MSPerSeedP90) || math.IsInf(p.MSPerSeedP90, 0) {
		return invalid("resource_profile.ms_per_seed_p90 must be finite and >= 0")
	}
	if p.P95PeakRSSBytes < 0 || p.P95CPUMillis < 0 {
		return invalid("resource_profile peak RSS and CPU must be >= 0")
	}
	if p.OOMCount < 0 {
		return invalid("resource_profile.oom_count must be >= 0")
	}
	if p.RecommendedChunkSize < 1 {
		return invalid("resource_profile.recommended_chunk_size must be >= 1")
	}
	return nil
}

// Event is an append-only audit record stored in the events table.
type Event struct {
	ID          int64           `json:"id"`
	TS          time.Time       `json:"ts"`
	Actor       string          `json:"actor"`
	EntityType  string          `json:"entity_type"`
	EntityID    *int64          `json:"entity_id,omitempty"`
	EventType   string          `json:"event_type"`
	PayloadJSON json.RawMessage `json:"payload_json"`
}

// Validate checks Event invariants.
func (e Event) Validate() error {
	if e.ID < 0 {
		return invalid("event.id must be >= 0")
	}
	if _, err := CleanLine("event.actor", e.Actor, MaxActorLen); err != nil || strings.TrimSpace(e.Actor) == "" {
		return invalid("event.actor is required")
	}
	if _, err := CleanLine("event.entity_type", e.EntityType, MaxSlugLen); err != nil || strings.TrimSpace(e.EntityType) == "" {
		return invalid("event.entity_type is required")
	}
	if e.EntityID != nil && *e.EntityID <= 0 {
		return invalid("event.entity_id must be > 0 when set")
	}
	if _, err := CleanLine("event.event_type", e.EventType, MaxSlugLen); err != nil || strings.TrimSpace(e.EventType) == "" {
		return invalid("event.event_type is required")
	}
	if err := validateJSONObject("event.payload_json", e.PayloadJSON); err != nil {
		return err
	}
	return nil
}

// ParseResult holds structured outcome data extracted by an output parser.
type ParseResult struct {
	SeedsPassed        int64              `json:"seeds_passed"`
	SeedsFailed        int64              `json:"seeds_failed"`
	SeedsSkipped       int64              `json:"seeds_skipped"`
	FailureFingerprint string             `json:"failure_fingerprint,omitempty"`
	ReplayCmd          string             `json:"replay_cmd,omitempty"`
	Metrics            map[string]float64 `json:"metrics,omitempty"`
	// FailureClass is set by parsers that can classify from output alone;
	// the runner may refine it with signal, timeout and cgroup evidence.
	FailureClass FailureClass `json:"failure_class,omitempty"`
	// FailedSeeds lists every failing seed found in the output. ReplayCmd
	// keeps the first one's command.
	FailedSeeds []FailedSeed `json:"failed_seeds,omitempty"`
	// LastRunningTest is the test that had started but not finished when the
	// output ended (go-test-json); the runner uses it for exit, oom and
	// timeout-hard fingerprints.
	LastRunningTest string `json:"last_running_test,omitempty"`
}

// Clone returns a deep copy of p.
func (p ParseResult) Clone() ParseResult {
	out := p
	out.FailedSeeds = slices.Clone(p.FailedSeeds)
	if p.Metrics != nil {
		out.Metrics = make(map[string]float64, len(p.Metrics))
		maps.Copy(out.Metrics, p.Metrics)
	}
	return out
}

// Validate checks ParseResult invariants.
func (p ParseResult) Validate() error {
	if p.SeedsPassed < 0 || p.SeedsFailed < 0 || p.SeedsSkipped < 0 {
		return invalid("parse_result seed counts must be >= 0")
	}
	if _, err := CleanLine("parse_result.failure_fingerprint", p.FailureFingerprint, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("parse_result.replay_cmd", p.ReplayCmd, MaxTextLen); err != nil {
		return err
	}
	if err := p.FailureClass.Validate(); err != nil {
		return err
	}
	if len(p.FailedSeeds) > MaxFailedSeeds {
		return invalid("parse_result.failed_seeds has %d entries, max is %d", len(p.FailedSeeds), MaxFailedSeeds)
	}
	for _, fs := range p.FailedSeeds {
		if err := fs.Validate(); err != nil {
			return err
		}
	}
	if _, err := CleanLine("parse_result.last_running_test", p.LastRunningTest, MaxLineLen); err != nil {
		return err
	}
	if len(p.Metrics) > MaxCustomMetrics {
		return invalid("parse_result.metrics has %d entries, max is %d", len(p.Metrics), MaxCustomMetrics)
	}
	for k, v := range p.Metrics {
		if _, err := CleanLine("parse_result.metrics key", k, MaxLineLen); err != nil || strings.TrimSpace(k) == "" {
			return invalid("parse_result.metrics key %q is invalid", k)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return invalid("parse_result.metrics[%q] must be finite", k)
		}
	}
	return nil
}

func validateJSONObject(field string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil // store defaults empty raw JSON to "{}"
	}
	if len(raw) > MaxTextLen {
		return invalid("%s exceeds %d bytes", field, MaxTextLen)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return invalid("%s must be a valid JSON object", field)
	}
	return nil
}

// EncodePayload marshals a map into a canonical JSON object payload.
func EncodePayload(fields map[string]any) json.RawMessage {
	if fields == nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(fields)
	Assertf(err == nil, "EncodePayload failed: %v", err)
	return json.RawMessage(b)
}
