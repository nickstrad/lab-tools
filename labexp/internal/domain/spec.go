package domain

import (
	"maps"
	"strings"
	"time"
)

// Default chunk sizing bounds when omitted from a manifest.
const (
	DefaultChunkSize         = 1
	DefaultMaxChunkSize      = 1000
	DefaultTargetDurationSec = 240
)

// CommandSpec describes how a local or k8s experiment command is invoked.
// Commands are strict argv arrays (never concatenated through a shell).
type CommandSpec struct {
	Argv              []string          `json:"argv"`
	Env               map[string]string `json:"env,omitempty"`
	WorkDir           string            `json:"work_dir,omitempty"`
	Parser            ParserKind        `json:"parser"`
	WritableWorkspace bool              `json:"writable_workspace,omitempty"`
	ExportPaths       []string          `json:"export_paths,omitempty"`
	Image             string            `json:"image,omitempty"`
}

// Clone returns a deep copy of c.
func (c CommandSpec) Clone() CommandSpec {
	out := c
	if c.Argv != nil {
		out.Argv = make([]string, len(c.Argv))
		copy(out.Argv, c.Argv)
	}
	if c.Env != nil {
		out.Env = make(map[string]string, len(c.Env))
		maps.Copy(out.Env, c.Env)
	}
	if c.ExportPaths != nil {
		out.ExportPaths = make([]string, len(c.ExportPaths))
		copy(out.ExportPaths, c.ExportPaths)
	}
	return out
}

// Validate checks CommandSpec invariants for the given backend.
func (c CommandSpec) Validate(backend Backend) error {
	if len(c.Argv) == 0 {
		return invalid("command.argv must be non-empty")
	}
	if len(c.Argv) > MaxArgvItems {
		return invalid("command.argv has %d items, max is %d", len(c.Argv), MaxArgvItems)
	}
	for i, arg := range c.Argv {
		if i == 0 && strings.TrimSpace(arg) == "" {
			return invalid("command.argv[0] must be non-empty")
		}
		if _, err := CleanText("command.argv", arg, MaxArgLen); err != nil {
			return err
		}
	}
	if len(c.Env) > MaxEnvEntries {
		return invalid("command.env has %d entries, max is %d", len(c.Env), MaxEnvEntries)
	}
	for k, v := range c.Env {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") {
			return invalid("command.env key %q is invalid", k)
		}
		if _, err := CleanLine("command.env key", k, MaxLineLen); err != nil {
			return err
		}
		if _, err := CleanText("command.env value", v, MaxArgLen); err != nil {
			return err
		}
	}
	if c.WorkDir != "" {
		if _, err := CleanLine("command.work_dir", c.WorkDir, MaxPathLen); err != nil {
			return err
		}
	}
	if !c.Parser.Valid() {
		return invalid("command.parser %q is invalid", c.Parser)
	}
	if len(c.ExportPaths) > MaxExportPaths {
		return invalid("command.export_paths has %d entries, max is %d", len(c.ExportPaths), MaxExportPaths)
	}
	for _, p := range c.ExportPaths {
		if err := validateRelativePath("command.export_paths", p); err != nil {
			return err
		}
	}
	if backend == BackendK8s {
		img, err := CleanLine("command.image", c.Image, MaxLineLen)
		if err != nil {
			return err
		}
		if img == "" || strings.ContainsAny(img, " \t") {
			return invalid("command.image is required for k8s backend and must not contain whitespace")
		}
	} else if c.Image != "" {
		if _, err := CleanLine("command.image", c.Image, MaxLineLen); err != nil {
			return err
		}
	}
	return nil
}

func validateRelativePath(field, p string) error {
	p, err := CleanLine(field, p, MaxPathLen)
	if err != nil {
		return err
	}
	if p == "" {
		return invalid("%s entry must be non-empty", field)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return invalid("%s entry %q must be a relative path", field, p)
	}
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return invalid("%s entry %q must not contain parent traversal '..'", field, p)
		}
	}
	return nil
}

// ResourceSpec defines estimated and maximum resource requirements.
type ResourceSpec struct {
	EstCPUMillis int  `json:"est_cpu_millis"`
	EstMemoryMB  int  `json:"est_memory_mb"`
	MaxMemoryMB  int  `json:"max_memory_mb"`
	TimeoutSec   int  `json:"timeout_sec"`
	Exclusive    bool `json:"exclusive,omitempty"`
}

// Validate checks resource bounds.
func (r ResourceSpec) Validate() error {
	if r.EstCPUMillis <= 0 {
		return invalid("resources.est_cpu_millis must be > 0, got %d", r.EstCPUMillis)
	}
	if r.EstMemoryMB <= 0 {
		return invalid("resources.est_memory_mb must be > 0, got %d", r.EstMemoryMB)
	}
	if r.MaxMemoryMB <= 0 {
		return invalid("resources.max_memory_mb must be > 0, got %d", r.MaxMemoryMB)
	}
	if r.MaxMemoryMB < r.EstMemoryMB {
		return invalid("resources.max_memory_mb (%d) must be >= est_memory_mb (%d)", r.MaxMemoryMB, r.EstMemoryMB)
	}
	if r.TimeoutSec <= 0 {
		return invalid("resources.timeout_sec must be > 0, got %d", r.TimeoutSec)
	}
	return nil
}

// ContinuousSpec controls automatic continuous seed refill in the daemon.
type ContinuousSpec struct {
	Enabled     bool  `json:"enabled,omitempty"`
	Priority    int   `json:"priority,omitempty"`
	TargetSeeds int64 `json:"target_seeds,omitempty"`
}

// Validate checks continuous scheduling settings.
func (c ContinuousSpec) Validate() error {
	if c.Priority < 0 || c.Priority > MaxPriority {
		return invalid("continuous.priority %d outside [0, %d]", c.Priority, MaxPriority)
	}
	if c.TargetSeeds < 0 {
		return invalid("continuous.target_seeds must be >= 0, got %d", c.TargetSeeds)
	}
	return nil
}

// Rotation weight bounds (plan section 4).
const (
	DefaultRotationWeight = 1
	MaxRotationWeight     = 10
)

// RotationSpec opts an item into the daemon's explicit cycle scheduler. An item
// with Enabled set is driven by the cycle, not by ContinuousSpec's refill.
type RotationSpec struct {
	Enabled        bool `json:"enabled,omitempty"`
	Weight         int  `json:"weight,omitempty"` // turns per cycle; 0 means DefaultRotationWeight
	PerCommit      bool `json:"per_commit,omitempty"`
	MinIntervalSec int  `json:"min_interval_sec,omitempty"`
}

// Active reports whether r is non-nil and enabled; it is safe on a nil receiver.
func (r *RotationSpec) Active() bool { return r != nil && r.Enabled }

// EffectiveWeight resolves an omitted weight to the default.
func (r RotationSpec) EffectiveWeight() int {
	if r.Weight <= 0 {
		return DefaultRotationWeight
	}
	return r.Weight
}

// Validate checks rotation settings against the item's seed mode and its
// continuous block. perCommit and minIntervalSec pace seedless and
// time-boxed turns only; a seeded item always takes the next chunk.
func (r RotationSpec) Validate(seedMode SeedMode, c ContinuousSpec) error {
	if r.Weight < 0 || r.Weight > MaxRotationWeight {
		return invalid("rotation.weight %d outside [1, %d] (0 selects the default %d)", r.Weight, MaxRotationWeight, DefaultRotationWeight)
	}
	if r.MinIntervalSec < 0 {
		return invalid("rotation.min_interval_sec must be >= 0, got %d", r.MinIntervalSec)
	}
	if seedMode.UsesSeeds() && (r.PerCommit || r.MinIntervalSec > 0) {
		return invalid("rotation.perCommit and rotation.minIntervalSec are only valid for seedMode none or duration, not %q", seedMode)
	}
	if r.Enabled && c.Enabled {
		return invalid("rotation.enabled and continuous.enabled are mutually exclusive: a rotation item is driven by the cycle")
	}
	return nil
}

// Scenario teardown policies.
const (
	TeardownAlways    = "always"
	TeardownOnSuccess = "on-success"
	TeardownNever     = "never"
)

// Supported scenario fault actions.
const (
	FaultK8sPodDelete     = "k8s-pod-delete"
	FaultK8sNetpolIsolate = "k8s-netpol-isolate"
	FaultK8sScale         = "k8s-scale"
)

// Supported scenario assertion types.
const (
	AssertionDriverExitZero = "driver-exit-zero"
	AssertionPromQL         = "promql"
)

// ScenarioSetup defines how the SUT is deployed for a k8s-scenario run.
type ScenarioSetup struct {
	KustomizeRef        string `json:"kustomize_ref,omitempty"`
	ManifestPath        string `json:"manifest_path,omitempty"`
	WaitReadyTimeoutSec int    `json:"wait_ready_timeout_sec,omitempty"`
}

// ScenarioDriver defines a workload or canary container in a k8s-scenario run.
type ScenarioDriver struct {
	Name  string            `json:"name"`
	Image string            `json:"image"`
	Argv  []string          `json:"argv"`
	Env   map[string]string `json:"env,omitempty"`
}

// Clone returns a deep copy of d.
func (d ScenarioDriver) Clone() ScenarioDriver {
	out := d
	if d.Argv != nil {
		out.Argv = make([]string, len(d.Argv))
		copy(out.Argv, d.Argv)
	}
	if d.Env != nil {
		out.Env = make(map[string]string, len(d.Env))
		maps.Copy(out.Env, d.Env)
	}
	return out
}

// ScenarioFault defines a timed fault injection action.
type ScenarioFault struct {
	At       string `json:"at"`
	Action   string `json:"action"`
	Selector string `json:"selector"`
	Duration string `json:"duration,omitempty"`
	Replicas *int   `json:"replicas,omitempty"`
}

// Clone returns a deep copy of f.
func (f ScenarioFault) Clone() ScenarioFault {
	out := f
	if f.Replicas != nil {
		v := *f.Replicas
		out.Replicas = &v
	}
	return out
}

// ScenarioAssertion defines a post-run or continuous verification rule.
type ScenarioAssertion struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Driver string `json:"driver,omitempty"`
	Query  string `json:"query,omitempty"`
}

// ScenarioSpec defines a Release-It! multi-phase soak/fault scenario on k3s.
type ScenarioSpec struct {
	Namespace  string              `json:"namespace"`
	Setup      ScenarioSetup       `json:"setup"`
	Drivers    []ScenarioDriver    `json:"drivers"`
	Faults     []ScenarioFault     `json:"faults,omitempty"`
	Assertions []ScenarioAssertion `json:"assertions,omitempty"`
	Teardown   string              `json:"teardown,omitempty"`
}

// Clone returns a deep copy of s.
func (s *ScenarioSpec) Clone() *ScenarioSpec {
	if s == nil {
		return nil
	}
	out := *s
	if s.Drivers != nil {
		out.Drivers = make([]ScenarioDriver, len(s.Drivers))
		for i, d := range s.Drivers {
			out.Drivers[i] = d.Clone()
		}
	}
	if s.Faults != nil {
		out.Faults = make([]ScenarioFault, len(s.Faults))
		for i, f := range s.Faults {
			out.Faults[i] = f.Clone()
		}
	}
	if s.Assertions != nil {
		out.Assertions = make([]ScenarioAssertion, len(s.Assertions))
		copy(out.Assertions, s.Assertions)
	}
	return &out
}

// Validate checks ScenarioSpec invariants.
func (s ScenarioSpec) Validate() error {
	if _, err := ParseSlug(s.Namespace); err != nil {
		return invalid("scenario.namespace: %v", err)
	}
	if strings.ContainsAny(s.Namespace, "._") {
		return invalid("scenario.namespace %q must be a valid DNS label (lowercase letters, digits, '-')", s.Namespace)
	}
	if strings.TrimSpace(s.Setup.KustomizeRef) == "" && strings.TrimSpace(s.Setup.ManifestPath) == "" {
		return invalid("scenario.setup requires kustomize_ref or manifest_path")
	}
	if s.Setup.KustomizeRef != "" {
		if _, err := CleanLine("scenario.setup.kustomize_ref", s.Setup.KustomizeRef, MaxPathLen); err != nil {
			return err
		}
	}
	if s.Setup.ManifestPath != "" {
		if _, err := CleanLine("scenario.setup.manifest_path", s.Setup.ManifestPath, MaxPathLen); err != nil {
			return err
		}
	}
	if s.Setup.WaitReadyTimeoutSec < 0 {
		return invalid("scenario.setup.wait_ready_timeout_sec must be >= 0")
	}
	if len(s.Drivers) == 0 {
		return invalid("scenario.drivers must have at least one driver")
	}
	if len(s.Drivers) > MaxDrivers {
		return invalid("scenario.drivers has %d entries, max is %d", len(s.Drivers), MaxDrivers)
	}
	driverNames := make(map[string]struct{}, len(s.Drivers))
	for _, d := range s.Drivers {
		if _, err := ParseSlug(d.Name); err != nil {
			return invalid("scenario.driver.name: %v", err)
		}
		if _, dup := driverNames[d.Name]; dup {
			return invalid("duplicate scenario driver %q", d.Name)
		}
		driverNames[d.Name] = struct{}{}
		img, err := CleanLine("scenario.driver.image", d.Image, MaxLineLen)
		if err != nil || img == "" || strings.ContainsAny(img, " \t") {
			return invalid("scenario.driver %q requires a valid image", d.Name)
		}
		if len(d.Argv) == 0 || len(d.Argv) > MaxArgvItems {
			return invalid("scenario.driver %q requires 1..%d argv items", d.Name, MaxArgvItems)
		}
		if strings.TrimSpace(d.Argv[0]) == "" {
			return invalid("scenario.driver %q requires a non-empty argv[0]", d.Name)
		}
		for _, a := range d.Argv {
			if _, err := CleanText("scenario.driver.argv", a, MaxArgLen); err != nil {
				return err
			}
		}
		if len(d.Env) > MaxEnvEntries {
			return invalid("scenario.driver %q has %d env entries, max is %d", d.Name, len(d.Env), MaxEnvEntries)
		}
		for k, v := range d.Env {
			if k == "" || strings.ContainsAny(k, "=\x00\r\n") {
				return invalid("scenario.driver %q has invalid env key %q", d.Name, k)
			}
			if _, err := CleanLine("scenario.driver.env key", k, MaxLineLen); err != nil {
				return err
			}
			if _, err := CleanText("scenario.driver.env", v, MaxArgLen); err != nil {
				return err
			}
		}
	}
	if len(s.Faults) > MaxFaults {
		return invalid("scenario.faults has %d entries, max is %d", len(s.Faults), MaxFaults)
	}
	for i, f := range s.Faults {
		at, err := time.ParseDuration(strings.TrimSpace(f.At))
		if err != nil || at < 0 {
			return invalid("scenario.faults[%d].at %q must be a non-negative duration", i, f.At)
		}
		switch f.Action {
		case FaultK8sPodDelete, FaultK8sNetpolIsolate, FaultK8sScale:
		default:
			return invalid("scenario.faults[%d].action %q is unsupported", i, f.Action)
		}
		sel, err := CleanLine("scenario.fault.selector", f.Selector, MaxLineLen)
		if err != nil || sel == "" {
			return invalid("scenario.faults[%d].selector is required", i)
		}
		if f.Duration != "" {
			dur, err := time.ParseDuration(strings.TrimSpace(f.Duration))
			if err != nil || dur <= 0 {
				return invalid("scenario.faults[%d].duration %q must be a positive duration", i, f.Duration)
			}
		} else if f.Action == FaultK8sNetpolIsolate {
			return invalid("scenario.faults[%d] (%s) requires duration", i, f.Action)
		}
		if f.Action == FaultK8sScale && (f.Replicas == nil || *f.Replicas < 0) {
			return invalid("scenario.faults[%d] (%s) requires non-negative replicas", i, f.Action)
		}
	}
	if len(s.Assertions) > MaxAssertions {
		return invalid("scenario.assertions has %d entries, max is %d", len(s.Assertions), MaxAssertions)
	}
	assertionNames := make(map[string]struct{}, len(s.Assertions))
	for i, a := range s.Assertions {
		if _, err := ParseSlug(a.Name); err != nil {
			return invalid("scenario.assertions[%d].name: %v", i, err)
		}
		if _, dup := assertionNames[a.Name]; dup {
			return invalid("duplicate scenario assertion %q", a.Name)
		}
		assertionNames[a.Name] = struct{}{}
		switch a.Type {
		case AssertionDriverExitZero:
			if _, ok := driverNames[a.Driver]; !ok {
				return invalid("scenario.assertions[%d] references unknown driver %q", i, a.Driver)
			}
		case AssertionPromQL:
			q, err := CleanText("scenario.assertion.query", a.Query, MaxTextLen)
			if err != nil || q == "" {
				return invalid("scenario.assertions[%d] (promql) requires non-empty query", i)
			}
		default:
			return invalid("scenario.assertions[%d].type %q is unsupported", i, a.Type)
		}
	}
	switch s.Teardown {
	case "", TeardownAlways, TeardownOnSuccess, TeardownNever:
	default:
		return invalid("scenario.teardown %q must be always, on-success, or never", s.Teardown)
	}
	return nil
}

// ExperimentSpec is the canonical JSON-serializable specification stored in
// experiments.spec_json.
type ExperimentSpec struct {
	DefaultChunkSize  int            `json:"default_chunk_size,omitempty"`
	MinChunkSize      int            `json:"min_chunk_size,omitempty"`
	MaxChunkSize      int            `json:"max_chunk_size,omitempty"`
	TargetDurationSec int            `json:"target_duration_sec,omitempty"`
	Command           CommandSpec    `json:"command"`
	Resources         ResourceSpec   `json:"resources"`
	Continuous        ContinuousSpec `json:"continuous,omitempty"`
	Rotation          *RotationSpec  `json:"rotation,omitempty"`
	Scenario          *ScenarioSpec  `json:"scenario,omitempty"`
	Interface         *InterfaceSpec `json:"interface,omitempty"`
}

// Clone returns a deep copy of s.
func (s ExperimentSpec) Clone() ExperimentSpec {
	out := s
	out.Command = s.Command.Clone()
	out.Scenario = s.Scenario.Clone()
	out.Interface = s.Interface.Clone()
	if s.Rotation != nil {
		r := *s.Rotation
		out.Rotation = &r
	}
	return out
}

// EffectiveChunkBounds resolves omitted chunk bounds to safe defaults and
// guarantees 1 <= minChunk <= defChunk <= maxChunk.
func (s ExperimentSpec) EffectiveChunkBounds() (minChunk, defChunk, maxChunk int) {
	minChunk = s.MinChunkSize
	if minChunk <= 0 {
		minChunk = DefaultChunkSize
	}
	defChunk = s.DefaultChunkSize
	if defChunk <= 0 {
		defChunk = max(minChunk, DefaultChunkSize)
	}
	maxChunk = s.MaxChunkSize
	if maxChunk <= 0 {
		maxChunk = max(defChunk, DefaultMaxChunkSize)
	}
	if defChunk < minChunk {
		defChunk = minChunk
	}
	if maxChunk < defChunk {
		maxChunk = defChunk
	}
	Assert(minChunk >= 1 && minChunk <= defChunk && defChunk <= maxChunk, "effective chunk bounds ordered")
	return minChunk, defChunk, maxChunk
}

// Validate validates the ExperimentSpec against the experiment's kind,
// backend, and seed mode.
func (s ExperimentSpec) Validate(kind ExperimentKind, backend Backend, seedMode SeedMode) error {
	if !kind.Valid() {
		return invalid("experiment kind %q is invalid", kind)
	}
	if !backend.Valid() {
		return invalid("backend %q is invalid", backend)
	}
	if !seedMode.Valid() {
		return invalid("seed mode %q is invalid", seedMode)
	}
	if s.MinChunkSize < 0 {
		return invalid("min_chunk_size must be >= 0, got %d", s.MinChunkSize)
	}
	if s.DefaultChunkSize < 0 {
		return invalid("default_chunk_size must be >= 0, got %d", s.DefaultChunkSize)
	}
	if s.MaxChunkSize < 0 {
		return invalid("max_chunk_size must be >= 0, got %d", s.MaxChunkSize)
	}
	if s.MinChunkSize > 0 && s.MaxChunkSize > 0 && s.MinChunkSize > s.MaxChunkSize {
		return invalid("min_chunk_size (%d) must be <= max_chunk_size (%d)", s.MinChunkSize, s.MaxChunkSize)
	}
	if s.DefaultChunkSize > 0 {
		if s.MinChunkSize > 0 && s.DefaultChunkSize < s.MinChunkSize {
			return invalid("default_chunk_size (%d) must be >= min_chunk_size (%d)", s.DefaultChunkSize, s.MinChunkSize)
		}
		if s.MaxChunkSize > 0 && s.DefaultChunkSize > s.MaxChunkSize {
			return invalid("default_chunk_size (%d) must be <= max_chunk_size (%d)", s.DefaultChunkSize, s.MaxChunkSize)
		}
	}
	if s.TargetDurationSec < 0 {
		return invalid("target_duration_sec must be >= 0, got %d", s.TargetDurationSec)
	}
	if err := s.Resources.Validate(); err != nil {
		return err
	}
	if err := s.Continuous.Validate(); err != nil {
		return err
	}
	if s.Rotation != nil {
		if err := s.Rotation.Validate(seedMode, s.Continuous); err != nil {
			return err
		}
	}
	switch backend {
	case BackendLocal, BackendK8s:
		if s.Scenario != nil {
			return invalid("scenario spec is only valid for k8s-scenario backend")
		}
		if err := s.Command.Validate(backend); err != nil {
			return err
		}
	case BackendK8sScenario:
		if s.Scenario == nil {
			return invalid("scenario spec is required for k8s-scenario backend")
		}
		if err := s.Scenario.Validate(); err != nil {
			return err
		}
		if len(s.Command.Argv) > 0 {
			if err := s.Command.Validate(backend); err != nil {
				return err
			}
		}
	default:
		Assertf(false, "unhandled backend %q", backend)
	}
	if s.Interface != nil {
		if err := s.Interface.Validate(backend, seedMode, s.Command); err != nil {
			return err
		}
	}
	return nil
}
