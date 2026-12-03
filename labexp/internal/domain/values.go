package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Sentinel errors returned for invalid external inputs or disallowed operations.
var (
	ErrInvalid    = errors.New("invalid input")
	ErrOverflow   = errors.New("integer overflow")
	ErrTransition = errors.New("invalid state transition")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Field length and collection bounds keep database rows, logs, and fuzzed
// inputs strictly bounded.
const (
	MaxSlugLen       = 64
	MaxActorLen      = 64
	MaxLineLen       = 1024
	MaxPathLen       = 4096
	MaxTextLen       = 64 * 1024
	MaxArgvItems     = 256
	MaxArgLen        = 4096
	MaxEnvEntries    = 256
	MaxExportPaths   = 64
	MaxDrivers       = 32
	MaxFaults        = 128
	MaxAssertions    = 64
	MaxCustomMetrics = 128
	MaxPriority      = 1000
)

func isLowerAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

// CleanText validates UTF-8 text without NUL bytes, trimming surrounding
// whitespace and enforcing max byte length.
func CleanText(field, s string, max int) (string, error) {
	Assert(max > 0, "CleanText max must be positive")
	if !utf8.ValidString(s) {
		return "", invalid("%s is not valid UTF-8", field)
	}
	if strings.ContainsRune(s, 0) {
		return "", invalid("%s contains a NUL byte", field)
	}
	if len(s) > max {
		return "", invalid("%s longer than %d bytes", field, max)
	}
	return strings.TrimSpace(s), nil
}

// CleanLine is CleanText for single-line fields; it rejects CR and LF.
func CleanLine(field, s string, max int) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", invalid("%s must be a single line", field)
	}
	return CleanText(field, s, max)
}

// Slug is a validated identifier matching [a-z0-9][a-z0-9._-]{0,63}.
type Slug struct {
	s string
}

// ParseSlug validates and constructs a Slug.
func ParseSlug(raw string) (Slug, error) {
	if raw == "" {
		return Slug{}, invalid("slug is required")
	}
	if len(raw) > MaxSlugLen {
		return Slug{}, invalid("slug %q exceeds %d bytes", raw, MaxSlugLen)
	}
	for i, r := range raw {
		ok := isLowerAlnum(r) || (i > 0 && (r == '.' || r == '_' || r == '-'))
		if !ok {
			return Slug{}, invalid("slug %q must match [a-z0-9][a-z0-9._-]{0,63}", raw)
		}
	}
	sl := Slug{s: raw}
	sl.AssertValid()
	return sl, nil
}

// MustSlug constructs a Slug and panics on invalid input. Intended for tests
// and compile-time constants.
func MustSlug(raw string) Slug {
	sl, err := ParseSlug(raw)
	Assertf(err == nil, "MustSlug(%q): %v", raw, err)
	return sl
}

// AssertValid asserts that s holds a non-empty, well-formed slug.
func (s Slug) AssertValid() {
	Assert(s.s != "" && len(s.s) <= MaxSlugLen, "slug must be non-empty and within MaxSlugLen")
}

// String returns the canonical slug string.
func (s Slug) String() string { return s.s }

// IsZero reports whether the slug is the zero value.
func (s Slug) IsZero() bool { return s.s == "" }

// MarshalText implements encoding.TextMarshaler.
func (s Slug) MarshalText() ([]byte, error) {
	if s.IsZero() {
		return []byte{}, nil
	}
	return []byte(s.s), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Slug) UnmarshalText(b []byte) error {
	parsed, err := ParseSlug(string(b))
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// MarshalJSON implements json.Marshaler.
func (s Slug) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.s)
}

// UnmarshalJSON implements json.Unmarshaler.
func (s *Slug) UnmarshalJSON(b []byte) error {
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return invalid("slug must be a JSON string: %v", err)
	}
	if raw == "" {
		*s = Slug{}
		return nil
	}
	parsed, err := ParseSlug(raw)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// ExperimentKind categorizes an experiment harness.
type ExperimentKind string

const (
	KindDST       ExperimentKind = "dst"
	KindProperty  ExperimentKind = "property"
	KindFuzz      ExperimentKind = "fuzz"
	KindSoak      ExperimentKind = "soak"
	KindReleaseIt ExperimentKind = "release-it"
	KindRace      ExperimentKind = "race"
	KindBench     ExperimentKind = "bench"
	KindScript    ExperimentKind = "script"
)

var experimentKinds = []ExperimentKind{
	KindDST, KindProperty, KindFuzz, KindSoak,
	KindReleaseIt, KindRace, KindBench, KindScript,
}

// AllExperimentKinds returns a fresh copy of all supported experiment kinds.
func AllExperimentKinds() []ExperimentKind {
	out := make([]ExperimentKind, len(experimentKinds))
	copy(out, experimentKinds)
	return out
}

// ParseExperimentKind validates s as an ExperimentKind.
func ParseExperimentKind(s string) (ExperimentKind, error) {
	for _, k := range experimentKinds {
		if string(k) == s {
			return k, nil
		}
	}
	return "", invalid("unknown experiment kind %q", s)
}

// Valid reports whether k is a known ExperimentKind.
func (k ExperimentKind) Valid() bool {
	_, err := ParseExperimentKind(string(k))
	return err == nil
}

// Backend identifies where an experiment executes.
type Backend string

const (
	BackendLocal       Backend = "local"
	BackendK8s         Backend = "k8s"
	BackendK8sScenario Backend = "k8s-scenario"
)

var backends = []Backend{BackendLocal, BackendK8s, BackendK8sScenario}

// AllBackends returns a fresh copy of all supported backends.
func AllBackends() []Backend {
	out := make([]Backend, len(backends))
	copy(out, backends)
	return out
}

// ParseBackend validates s as a Backend.
func ParseBackend(s string) (Backend, error) {
	for _, b := range backends {
		if string(b) == s {
			return b, nil
		}
	}
	return "", invalid("unknown backend %q", s)
}

// Valid reports whether b is a known Backend.
func (b Backend) Valid() bool {
	_, err := ParseBackend(string(b))
	return err == nil
}

// SeedMode specifies how seeds or run duration are supplied to an experiment.
type SeedMode string

const (
	SeedModeNone     SeedMode = "none"
	SeedModeLoop     SeedMode = "loop"
	SeedModeRange    SeedMode = "range"
	SeedModeDuration SeedMode = "duration"
)

var seedModes = []SeedMode{SeedModeNone, SeedModeLoop, SeedModeRange, SeedModeDuration}

// AllSeedModes returns a fresh copy of all supported seed modes.
func AllSeedModes() []SeedMode {
	out := make([]SeedMode, len(seedModes))
	copy(out, seedModes)
	return out
}

// ParseSeedMode validates s as a SeedMode.
func ParseSeedMode(s string) (SeedMode, error) {
	for _, m := range seedModes {
		if string(m) == s {
			return m, nil
		}
	}
	return "", invalid("unknown seed mode %q", s)
}

// Valid reports whether m is a known SeedMode.
func (m SeedMode) Valid() bool {
	_, err := ParseSeedMode(string(m))
	return err == nil
}

// UsesSeeds reports whether the mode sweeps integer seeds.
func (m SeedMode) UsesSeeds() bool {
	return m == SeedModeLoop || m == SeedModeRange
}

// CampaignGoalType defines the completion criterion for a campaign.
type CampaignGoalType string

const (
	GoalOnce       CampaignGoalType = "once"
	GoalSeedRange  CampaignGoalType = "seed_range"
	GoalSeedCount  CampaignGoalType = "seed_count"
	GoalDuration   CampaignGoalType = "duration"
	GoalContinuous CampaignGoalType = "continuous"
)

var campaignGoalTypes = []CampaignGoalType{
	GoalOnce, GoalSeedRange, GoalSeedCount, GoalDuration, GoalContinuous,
}

// AllCampaignGoalTypes returns a fresh copy of all supported goal types.
func AllCampaignGoalTypes() []CampaignGoalType {
	out := make([]CampaignGoalType, len(campaignGoalTypes))
	copy(out, campaignGoalTypes)
	return out
}

// ParseCampaignGoalType validates s as a CampaignGoalType.
func ParseCampaignGoalType(s string) (CampaignGoalType, error) {
	for _, g := range campaignGoalTypes {
		if string(g) == s {
			return g, nil
		}
	}
	return "", invalid("unknown campaign goal type %q", s)
}

// Valid reports whether g is a known CampaignGoalType.
func (g CampaignGoalType) Valid() bool {
	_, err := ParseCampaignGoalType(string(g))
	return err == nil
}

// CampaignStatus tracks the lifecycle of a campaign.
type CampaignStatus string

const (
	CampaignActive    CampaignStatus = "active"
	CampaignPaused    CampaignStatus = "paused"
	CampaignCompleted CampaignStatus = "completed"
	CampaignFailed    CampaignStatus = "failed"
	CampaignCanceled  CampaignStatus = "canceled"
)

var campaignStatuses = []CampaignStatus{
	CampaignActive, CampaignPaused, CampaignCompleted, CampaignFailed, CampaignCanceled,
}

// ParseCampaignStatus validates s as a CampaignStatus.
func ParseCampaignStatus(s string) (CampaignStatus, error) {
	for _, st := range campaignStatuses {
		if string(st) == s {
			return st, nil
		}
	}
	return "", invalid("unknown campaign status %q", s)
}

// Valid reports whether s is a known CampaignStatus.
func (s CampaignStatus) Valid() bool {
	_, err := ParseCampaignStatus(string(s))
	return err == nil
}

// Terminal reports whether no further state transitions are permitted.
func (s CampaignStatus) Terminal() bool {
	return s == CampaignCompleted || s == CampaignFailed || s == CampaignCanceled
}

// CanTransitionCampaignStatus reports whether moving from -> to is allowed.
func CanTransitionCampaignStatus(from, to CampaignStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	if from == to {
		return !from.Terminal()
	}
	switch from {
	case CampaignActive:
		return to == CampaignPaused || to == CampaignCompleted || to == CampaignFailed || to == CampaignCanceled
	case CampaignPaused:
		return to == CampaignActive || to == CampaignCanceled || to == CampaignFailed
	default:
		return false
	}
}

// ValidateCampaignTransition validates a campaign status transition.
func ValidateCampaignTransition(from, to CampaignStatus) error {
	if !from.Valid() {
		return invalid("unknown campaign status %q", from)
	}
	if !to.Valid() {
		return invalid("unknown campaign status %q", to)
	}
	if !CanTransitionCampaignStatus(from, to) {
		return fmt.Errorf("%w: campaign cannot transition from %s to %s", ErrTransition, from, to)
	}
	return nil
}

// QueueStatus tracks the lifecycle of a queue_items row.
type QueueStatus string

const (
	QueueQueued   QueueStatus = "queued"
	QueueLeased   QueueStatus = "leased"
	QueueRunning  QueueStatus = "running"
	QueueDone     QueueStatus = "done"
	QueueCanceled QueueStatus = "canceled"
)

var queueStatuses = []QueueStatus{
	QueueQueued, QueueLeased, QueueRunning, QueueDone, QueueCanceled,
}

// ParseQueueStatus validates s as a QueueStatus.
func ParseQueueStatus(s string) (QueueStatus, error) {
	for _, st := range queueStatuses {
		if string(st) == s {
			return st, nil
		}
	}
	return "", invalid("unknown queue status %q", s)
}

// Valid reports whether s is a known QueueStatus.
func (s QueueStatus) Valid() bool {
	_, err := ParseQueueStatus(string(s))
	return err == nil
}

// Terminal reports whether s is a terminal queue state.
func (s QueueStatus) Terminal() bool {
	return s == QueueDone || s == QueueCanceled
}

// CanTransitionQueueStatus reports whether moving from -> to is valid.
func CanTransitionQueueStatus(from, to QueueStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case QueueQueued:
		return to == QueueLeased || to == QueueCanceled
	case QueueLeased:
		return to == QueueQueued || to == QueueLeased || to == QueueRunning || to == QueueDone || to == QueueCanceled
	case QueueRunning:
		return to == QueueQueued || to == QueueDone || to == QueueCanceled
	default:
		return false
	}
}

// ValidateQueueTransition validates a queue status transition.
func ValidateQueueTransition(from, to QueueStatus) error {
	if !from.Valid() {
		return invalid("unknown queue status %q", from)
	}
	if !to.Valid() {
		return invalid("unknown queue status %q", to)
	}
	if !CanTransitionQueueStatus(from, to) {
		return fmt.Errorf("%w: queue item cannot transition from %s to %s", ErrTransition, from, to)
	}
	return nil
}

// RunStatus records the execution state or outcome of a single run.
type RunStatus string

const (
	RunRunning    RunStatus = "running"
	RunPassed     RunStatus = "passed"
	RunFailed     RunStatus = "failed"
	RunIncomplete RunStatus = "incomplete"
	RunCanceled   RunStatus = "canceled"
	RunInfraError RunStatus = "infra_error"
)

var runStatuses = []RunStatus{
	RunRunning, RunPassed, RunFailed, RunIncomplete, RunCanceled, RunInfraError,
}

// ParseRunStatus validates s as a RunStatus.
func ParseRunStatus(s string) (RunStatus, error) {
	for _, st := range runStatuses {
		if string(st) == s {
			return st, nil
		}
	}
	return "", invalid("unknown run status %q", s)
}

// Valid reports whether s is a known RunStatus.
func (s RunStatus) Valid() bool {
	_, err := ParseRunStatus(string(s))
	return err == nil
}

// Terminal reports whether s is a final run outcome.
func (s RunStatus) Terminal() bool {
	return s.Valid() && s != RunRunning
}

// ParserKind selects how experiment output is parsed into a ParseResult.
type ParserKind string

const (
	ParserExitCode   ParserKind = "exit-code"
	ParserGoTestJSON ParserKind = "go-test-json"
	ParserGoFuzz     ParserKind = "go-fuzz"
	ParserCSVAssert  ParserKind = "csv-assert"
	ParserCustomJSON ParserKind = "custom-json"
)

var parserKinds = []ParserKind{
	ParserExitCode, ParserGoTestJSON, ParserGoFuzz, ParserCSVAssert, ParserCustomJSON,
}

// AllParserKinds returns a fresh copy of all supported parser kinds.
func AllParserKinds() []ParserKind {
	out := make([]ParserKind, len(parserKinds))
	copy(out, parserKinds)
	return out
}

// ParseParserKind validates s as a ParserKind.
func ParseParserKind(s string) (ParserKind, error) {
	for _, p := range parserKinds {
		if string(p) == s {
			return p, nil
		}
	}
	return "", invalid("unknown parser kind %q", s)
}

// Valid reports whether p is a known ParserKind.
func (p ParserKind) Valid() bool {
	_, err := ParseParserKind(string(p))
	return err == nil
}

// TimeLayout is the fixed-width UTC RFC3339Nano storage format so timestamps
// sort chronologically as plain text in SQLite.
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

// FormatTime formats t in UTC using fixed-width RFC3339Nano.
func FormatTime(t time.Time) string {
	return t.UTC().Format(TimeLayout)
}

// ParseTime parses a fixed-width UTC RFC3339Nano timestamp.
func ParseTime(s string) (time.Time, error) {
	if len(s) != len(TimeLayout) {
		return time.Time{}, invalid("timestamp %q must match fixed-width UTC RFC3339Nano", s)
	}
	t, err := time.Parse(TimeLayout, s)
	if err != nil {
		return time.Time{}, invalid("timestamp %q: %v", s, err)
	}
	return t.UTC(), nil
}

// SeedRange represents a half-open integer seed interval [Base, Base+Count).
// Both Base and Count must be strictly positive, and Base+Count must not
// overflow int64 so cursor advancement is always safe.
type SeedRange struct {
	Base  int64 `json:"base"`
	Count int64 `json:"count"`
}

// ValidateSeedRange checks that base > 0, count > 0, and base + count does not
// overflow int64.
func ValidateSeedRange(base, count int64) error {
	if base <= 0 {
		return invalid("seed base must be > 0, got %d", base)
	}
	if count <= 0 {
		return invalid("seed count must be > 0, got %d", count)
	}
	if base > math.MaxInt64-count {
		return fmt.Errorf("%w: seed range [%d, +%d) overflows int64", ErrOverflow, base, count)
	}
	return nil
}

// NewSeedRange validates and returns a SeedRange.
func NewSeedRange(base, count int64) (SeedRange, error) {
	if err := ValidateSeedRange(base, count); err != nil {
		return SeedRange{}, err
	}
	sr := SeedRange{Base: base, Count: count}
	sr.AssertValid()
	return sr, nil
}

// AssertValid asserts the SeedRange invariants.
func (r SeedRange) AssertValid() {
	Assert(r.Base > 0, "SeedRange.Base must be > 0")
	Assert(r.Count > 0, "SeedRange.Count must be > 0")
	Assert(r.Base <= math.MaxInt64-r.Count, "SeedRange.Base + SeedRange.Count must not overflow int64")
}

// End returns the exclusive upper bound Base + Count (also the next cursor).
func (r SeedRange) End() int64 {
	r.AssertValid()
	end := r.Base + r.Count
	Assert(end > r.Base, "SeedRange.End must exceed Base")
	return end
}

// Last returns the inclusive upper bound Base + Count - 1.
func (r SeedRange) Last() int64 {
	r.AssertValid()
	last := r.Base + (r.Count - 1)
	Assert(last >= r.Base, "SeedRange.Last must be >= Base")
	return last
}

// Split partitions r into contiguous, non-overlapping SeedRanges of at most
// chunkSize seeds whose union equals r.
func (r SeedRange) Split(chunkSize int64) ([]SeedRange, error) {
	if err := ValidateSeedRange(r.Base, r.Count); err != nil {
		return nil, err
	}
	if chunkSize <= 0 {
		return nil, invalid("chunk size must be > 0, got %d", chunkSize)
	}
	var chunks []SeedRange
	cur := r.Base
	rem := r.Count
	for rem > 0 {
		n := min(rem, chunkSize)
		part, err := NewSeedRange(cur, n)
		Assertf(err == nil, "SeedRange.Split produced invalid chunk [%d, +%d): %v", cur, n, err)
		chunks = append(chunks, part)
		cur = part.End()
		rem -= n
	}
	// Postconditions: contiguous partition covering [r.Base, r.End()).
	Assert(len(chunks) > 0, "Split must produce at least one chunk")
	Assert(chunks[0].Base == r.Base, "first chunk must start at Base")
	Assert(chunks[len(chunks)-1].End() == r.End(), "last chunk must end at End")
	var total int64
	for i, c := range chunks {
		if i > 0 {
			Assert(chunks[i-1].End() == c.Base, "chunks must be contiguous and non-overlapping")
		}
		total += c.Count
	}
	Assert(total == r.Count, "sum of chunk counts must equal total Count")
	return chunks, nil
}
