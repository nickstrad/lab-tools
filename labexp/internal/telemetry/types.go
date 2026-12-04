package telemetry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Sentinel errors returned by telemetry constructors and emitters.
var (
	ErrInvalidConfig       = errors.New("invalid telemetry config")
	ErrInvalidRecord       = errors.New("invalid telemetry record")
	ErrDisallowedAttribute = errors.New("disallowed telemetry attribute")
	ErrClosed              = errors.New("telemetry emitter closed")
)

// MaxAttrValueLen bounds every emitted metric label value so label cardinality
// and payload size stay strictly bounded.
const MaxAttrValueLen = 128

// Static allowlist of permitted metric attribute keys. No other attribute key
// may ever be emitted.
const (
	AttrRepo       = "repo"
	AttrExperiment = "experiment"
	AttrKind       = "kind"
	AttrBackend    = "backend"
	AttrOutcome    = "outcome"
	AttrState      = "state"
	AttrResource   = "resource"
	AttrInstance   = "instance"
)

// Static bounded values for state, resource, and seed-outcome attributes.
const (
	StateQueued         = "queued"
	StateRunning        = "running"
	StatePausedFailures = "paused_failures"

	ResourceCPU    = "cpu"
	ResourceMemory = "memory"

	SeedOutcomePassed  = "passed"
	SeedOutcomeFailed  = "failed"
	SeedOutcomeSkipped = "skipped"
)

var allowedAttributeKeys = []string{
	AttrRepo,
	AttrExperiment,
	AttrKind,
	AttrBackend,
	AttrOutcome,
	AttrState,
	AttrResource,
	AttrInstance,
}

var allowedAttributeSet = map[string]struct{}{
	AttrRepo:       {},
	AttrExperiment: {},
	AttrKind:       {},
	AttrBackend:    {},
	AttrOutcome:    {},
	AttrState:      {},
	AttrResource:   {},
	AttrInstance:   {},
}

// AllowedAttributeKeys returns a fresh copy of the static attribute key allowlist.
func AllowedAttributeKeys() []string {
	out := make([]string, len(allowedAttributeKeys))
	copy(out, allowedAttributeKeys)
	return out
}

// IsAllowedAttributeKey reports whether key is in the static attribute allowlist.
func IsAllowedAttributeKey(key string) bool {
	_, ok := allowedAttributeSet[key]
	return ok
}

// ValidateAttributes verifies that every attribute key belongs to the static
// allowlist and every value is non-empty, valid single-line UTF-8 within
// MaxAttrValueLen.
func ValidateAttributes(attrs map[string]string) error {
	for k, v := range attrs {
		if !IsAllowedAttributeKey(k) {
			return fmt.Errorf("%w: key %q is not in allowlist", ErrDisallowedAttribute, k)
		}
		if err := validateAttrValue(k, v); err != nil {
			return err
		}
	}
	return nil
}

func validateAttrValue(key, val string) error {
	if !utf8.ValidString(val) {
		return fmt.Errorf("%w: attribute %q is not valid UTF-8", ErrDisallowedAttribute, key)
	}
	if strings.ContainsRune(val, 0) || strings.ContainsAny(val, "\r\n") {
		return fmt.Errorf("%w: attribute %q must be a single line without NUL", ErrDisallowedAttribute, key)
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return fmt.Errorf("%w: attribute %q must not be empty", ErrDisallowedAttribute, key)
	}
	if len(trimmed) > MaxAttrValueLen {
		return fmt.Errorf("%w: attribute %q exceeds %d bytes", ErrDisallowedAttribute, key, MaxAttrValueLen)
	}
	return nil
}

// RunRecord is a plain immutable snapshot of a completed experiment run.
type RunRecord struct {
	Repo         string
	Experiment   string
	Kind         domain.ExperimentKind
	Backend      domain.Backend
	Status       domain.RunStatus
	Duration     time.Duration
	CPUSeconds   float64
	PeakRSSBytes int64
	SeedsPassed  int64
	SeedsFailed  int64
	SeedsSkipped int64
	SeedCursor   int64
	FinishedAt   time.Time
}

// Validate checks all RunRecord invariants before emission.
func (r RunRecord) Validate() error {
	if err := validateAttrValue(AttrRepo, r.Repo); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	if err := validateAttrValue(AttrExperiment, r.Experiment); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	if !r.Kind.Valid() {
		return fmt.Errorf("%w: invalid kind %q", ErrInvalidRecord, r.Kind)
	}
	if !r.Backend.Valid() {
		return fmt.Errorf("%w: invalid backend %q", ErrInvalidRecord, r.Backend)
	}
	if !r.Status.Terminal() {
		return fmt.Errorf("%w: run status %q must be terminal", ErrInvalidRecord, r.Status)
	}
	if r.Duration < 0 {
		return fmt.Errorf("%w: duration must be >= 0, got %s", ErrInvalidRecord, r.Duration)
	}
	if r.CPUSeconds < 0 || math.IsNaN(r.CPUSeconds) || math.IsInf(r.CPUSeconds, 0) {
		return fmt.Errorf("%w: cpu_seconds must be finite and >= 0, got %v", ErrInvalidRecord, r.CPUSeconds)
	}
	if r.PeakRSSBytes < 0 {
		return fmt.Errorf("%w: peak_rss_bytes must be >= 0, got %d", ErrInvalidRecord, r.PeakRSSBytes)
	}
	if r.SeedsPassed < 0 || r.SeedsFailed < 0 || r.SeedsSkipped < 0 {
		return fmt.Errorf("%w: seed counters must be >= 0", ErrInvalidRecord)
	}
	if r.SeedCursor < 0 {
		return fmt.Errorf("%w: seed_cursor must be >= 0, got %d", ErrInvalidRecord, r.SeedCursor)
	}
	return nil
}

// StatusCode maps a terminal RunStatus to the labexp_experiment_last_status
// gauge encoding: 1=passed, 0=failed, -1=incomplete/canceled/infra_error.
func StatusCode(status domain.RunStatus) int64 {
	domain.Assertf(status.Terminal(), "StatusCode requires terminal RunStatus, got %q", status)
	switch status {
	case domain.RunPassed:
		return 1
	case domain.RunFailed:
		return 0
	default:
		return -1
	}
}

// SchedulerSnapshot is a plain immutable snapshot of scheduler queue depth,
// budget utilization, and vital-sign admission counters.
type SchedulerSnapshot struct {
	Queued  int
	Running int
	// PausedFailures counts items in the quarantined state (labexp_queue_depth
	// state="paused_failures"); items on probation are not counted.
	PausedFailures int
	// Quarantine lists one 0/1 sample per registered item for
	// labexp_item_quarantined{repo,experiment}.
	Quarantine []ItemQuarantine
	// RotationCycle is the current rotation cycle number for the
	// labexp_rotation_cycle gauge (no labels); 0 means not yet started and is not emitted.
	RotationCycle  int64
	CPUBudgetRatio float64
	MemBudgetRatio float64
	Accepted       int64
	Processed      int64
	Rejected       int64
	Dropped        int64
	CapturedAt     time.Time
}

// ItemQuarantine is one labexp_item_quarantined sample. Labels are bounded by
// the registry size (repo and experiment slugs only).
type ItemQuarantine struct {
	Repo        string
	Experiment  string
	Quarantined bool
}

// Validate checks all SchedulerSnapshot invariants before emission.
func (s SchedulerSnapshot) Validate() error {
	if s.Queued < 0 || s.Running < 0 || s.PausedFailures < 0 {
		return fmt.Errorf("%w: queue depth counts must be >= 0", ErrInvalidRecord)
	}
	if s.RotationCycle < 0 {
		return fmt.Errorf("%w: rotation_cycle must be >= 0", ErrInvalidRecord)
	}
	for _, q := range s.Quarantine {
		if err := validateAttrValue(AttrRepo, q.Repo); err != nil {
			return fmt.Errorf("%w: quarantine sample: %v", ErrInvalidRecord, err)
		}
		if err := validateAttrValue(AttrExperiment, q.Experiment); err != nil {
			return fmt.Errorf("%w: quarantine sample: %v", ErrInvalidRecord, err)
		}
	}
	if s.CPUBudgetRatio < 0 || math.IsNaN(s.CPUBudgetRatio) || math.IsInf(s.CPUBudgetRatio, 0) {
		return fmt.Errorf("%w: cpu_budget_ratio must be finite and >= 0, got %v", ErrInvalidRecord, s.CPUBudgetRatio)
	}
	if s.MemBudgetRatio < 0 || math.IsNaN(s.MemBudgetRatio) || math.IsInf(s.MemBudgetRatio, 0) {
		return fmt.Errorf("%w: mem_budget_ratio must be finite and >= 0, got %v", ErrInvalidRecord, s.MemBudgetRatio)
	}
	if s.Accepted < 0 || s.Processed < 0 || s.Rejected < 0 || s.Dropped < 0 {
		return fmt.Errorf("%w: vital-sign counters must be >= 0", ErrInvalidRecord)
	}
	return nil
}

// Emitter is the decoupled edge telemetry sink interface consumed by core
// orchestration and daemon packages.
type Emitter interface {
	RecordRun(ctx context.Context, rec RunRecord) error
	RecordScheduler(ctx context.Context, snap SchedulerSnapshot) error
	RecordHeartbeat(ctx context.Context, instance string) error
	Flush(ctx context.Context) error
	Close(ctx context.Context) error
}

// NoopEmitter implements Emitter by discarding all events without error.
type NoopEmitter struct{}

func (NoopEmitter) RecordRun(context.Context, RunRecord) error               { return nil }
func (NoopEmitter) RecordScheduler(context.Context, SchedulerSnapshot) error { return nil }
func (NoopEmitter) RecordHeartbeat(context.Context, string) error            { return nil }
func (NoopEmitter) Flush(context.Context) error                              { return nil }
func (NoopEmitter) Close(context.Context) error                              { return nil }

// MultiEmitter fans out every Emitter call to multiple child sinks and joins
// any returned errors so a failure in one sink never blocks another.
type MultiEmitter struct {
	emitters []Emitter
}

// NewMultiEmitter constructs a MultiEmitter from the given sinks, ignoring nil
// entries and copying the slice at the ownership boundary.
func NewMultiEmitter(emitters ...Emitter) *MultiEmitter {
	filtered := make([]Emitter, 0, len(emitters))
	for _, e := range emitters {
		if e != nil {
			filtered = append(filtered, e)
		}
	}
	return &MultiEmitter{emitters: filtered}
}

// RecordRun forwards rec to every configured child emitter.
func (m *MultiEmitter) RecordRun(ctx context.Context, rec RunRecord) error {
	var errs []error
	for _, e := range m.emitters {
		if err := e.RecordRun(ctx, rec); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RecordScheduler forwards snap to every configured child emitter.
func (m *MultiEmitter) RecordScheduler(ctx context.Context, snap SchedulerSnapshot) error {
	var errs []error
	for _, e := range m.emitters {
		if err := e.RecordScheduler(ctx, snap); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RecordHeartbeat forwards instance to every configured child emitter.
func (m *MultiEmitter) RecordHeartbeat(ctx context.Context, instance string) error {
	var errs []error
	for _, e := range m.emitters {
		if err := e.RecordHeartbeat(ctx, instance); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Flush flushes every configured child emitter.
func (m *MultiEmitter) Flush(ctx context.Context) error {
	var errs []error
	for _, e := range m.emitters {
		if err := e.Flush(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close closes every configured child emitter.
func (m *MultiEmitter) Close(ctx context.Context) error {
	var errs []error
	for _, e := range m.emitters {
		if err := e.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
