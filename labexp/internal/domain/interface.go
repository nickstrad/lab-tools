package domain

import (
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
)

// InterfaceVersion is the only repo-interface contract version accepted.
const InterfaceVersion = 1

// Repo-interface bounds.
const (
	MaxKnobs          = 32
	MaxKnobValues     = 64
	MaxKnobValueLen   = 128
	MaxKnobRangeSteps = 10000
)

// AssertionMode selects how runtime assertions are switched on or off.
type AssertionMode string

// Supported assertion modes.
const (
	AssertionModeAlways AssertionMode = "always"
	AssertionModeEnv    AssertionMode = "env"
	AssertionModeTag    AssertionMode = "tag"
	AssertionModeFlag   AssertionMode = "flag"
	AssertionModeNone   AssertionMode = "none"
)

// Valid reports whether m is a known AssertionMode.
func (m AssertionMode) Valid() bool {
	switch m {
	case AssertionModeAlways, AssertionModeEnv, AssertionModeTag, AssertionModeFlag, AssertionModeNone:
		return true
	}
	return false
}

var (
	knobNameRe        = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,31}$`)
	buildTagRe        = regexp.MustCompile(`^[A-Za-z0-9_.]+$`)
	assertionEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// InterfaceSpec is the optional repo-interface contract an experiment
// declares. Capabilities and knobs are validated and persisted only; the
// assertions switch is applied to every run (ApplyAssertions).
type InterfaceSpec struct {
	Version      int             `json:"version"`
	Capabilities []Capability    `json:"capabilities"`
	Assertions   *AssertionsSpec `json:"assertions,omitempty"`
	Knobs        []KnobSpec      `json:"knobs,omitempty"`
}

// AssertionsSpec describes how to switch runtime assertions on or off.
type AssertionsSpec struct {
	Mode AssertionMode      `json:"mode"`
	Env  *AssertionEnvSpec  `json:"env,omitempty"`
	Tag  *AssertionTagSpec  `json:"tag,omitempty"`
	Flag *AssertionFlagSpec `json:"flag,omitempty"`
}

// AssertionEnvSpec switches assertions with environment variables.
type AssertionEnvSpec struct {
	On  map[string]string `json:"on"`
	Off map[string]string `json:"off,omitempty"`
}

// AssertionTagSpec switches assertions with Go build tag lists.
type AssertionTagSpec struct {
	On  string `json:"on,omitempty"`
	Off string `json:"off,omitempty"`
}

// AssertionFlagSpec switches assertions with extra argv flags.
type AssertionFlagSpec struct {
	On  []string `json:"on"`
	Off []string `json:"off,omitempty"`
}

// KnobSpec is one tunable config knob: exactly one of Values or Range.
type KnobSpec struct {
	Name   string     `json:"name"`
	Values []string   `json:"values,omitempty"`
	Range  *KnobRange `json:"range,omitempty"`
}

// KnobRange is a numeric knob domain [Min, Max] sampled at Step.
type KnobRange struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Step float64 `json:"step"`
}

// Clone returns a deep copy of s (nil-safe).
func (s *InterfaceSpec) Clone() *InterfaceSpec {
	if s == nil {
		return nil
	}
	out := *s
	out.Capabilities = slices.Clone(s.Capabilities)
	if s.Assertions != nil {
		a := *s.Assertions
		if a.Env != nil {
			e := AssertionEnvSpec{On: maps.Clone(a.Env.On), Off: maps.Clone(a.Env.Off)}
			a.Env = &e
		}
		if a.Tag != nil {
			t := *a.Tag
			a.Tag = &t
		}
		if a.Flag != nil {
			f := AssertionFlagSpec{On: slices.Clone(a.Flag.On), Off: slices.Clone(a.Flag.Off)}
			a.Flag = &f
		}
		out.Assertions = &a
	}
	if s.Knobs != nil {
		out.Knobs = make([]KnobSpec, len(s.Knobs))
		for i, k := range s.Knobs {
			k.Values = slices.Clone(k.Values)
			if k.Range != nil {
				r := *k.Range
				k.Range = &r
			}
			out.Knobs[i] = k
		}
	}
	return out.assertCloned(s)
}

func (s *InterfaceSpec) assertCloned(orig *InterfaceSpec) *InterfaceSpec {
	Assert(s != orig, "InterfaceSpec.Clone must return a new value")
	Assert(len(s.Capabilities) == len(orig.Capabilities) && len(s.Knobs) == len(orig.Knobs), "InterfaceSpec.Clone preserves lengths")
	return s
}

// Has reports whether capability c is declared.
func (s InterfaceSpec) Has(c Capability) bool {
	return slices.Contains(s.Capabilities, c)
}

// Validate checks the interface block and its cross-field consistency with
// the experiment's backend, seed mode and command.
func (s InterfaceSpec) Validate(backend Backend, seedMode SeedMode, cmd CommandSpec) error {
	if s.Version != InterfaceVersion {
		return invalid("interface.version must be %d, got %d", InterfaceVersion, s.Version)
	}
	if len(s.Capabilities) == 0 {
		return invalid("interface.capabilities must be non-empty")
	}
	seen := make(map[Capability]struct{}, len(s.Capabilities))
	for _, c := range s.Capabilities {
		if _, ok := LookupCapability(string(c)); !ok {
			return invalid("interface.capabilities: unknown capability %q", c)
		}
		if _, dup := seen[c]; dup {
			return invalid("interface.capabilities: duplicate capability %q", c)
		}
		seen[c] = struct{}{}
	}
	Assert(len(seen) <= len(capabilityRegistry), "unique known capabilities bounded by registry")
	if !s.Has(CapRun) {
		return invalid("interface.capabilities must include %q", CapRun)
	}

	if (s.Has(CapSeededSweep) || s.Has(CapProperty)) && seedMode != SeedModeRange && seedMode != SeedModeLoop {
		return invalid("interface capabilities %q/%q require seedMode range or loop, got %q", CapSeededSweep, CapProperty, seedMode)
	}
	if s.Has(CapFuzz) && cmd.Parser != ParserGoFuzz {
		return invalid("interface capability %q requires command.parser %q", CapFuzz, ParserGoFuzz)
	}
	if s.Has(CapCorpusExport) && (!cmd.WritableWorkspace || len(cmd.ExportPaths) == 0) {
		return invalid("interface capability %q requires command.writableWorkspace and non-empty command.exportPaths", CapCorpusExport)
	}
	if s.Has(CapSummaryJSON) && cmd.Parser != ParserCustomJSON {
		return invalid("interface capability %q requires command.parser %q", CapSummaryJSON, ParserCustomJSON)
	}
	for _, c := range []Capability{CapScenario, CapStopFile} {
		if s.Has(c) && backend != BackendK8sScenario {
			return invalid("interface capability %q requires backend %q", c, BackendK8sScenario)
		}
	}
	if s.Has(CapSoak) && seedMode != SeedModeDuration && seedMode != SeedModeNone {
		return invalid("interface capability %q requires seedMode duration or none, got %q", CapSoak, seedMode)
	}

	switch {
	case s.Has(CapAssertions) && s.Assertions == nil:
		return invalid("interface capability %q requires an assertions block", CapAssertions)
	case !s.Has(CapAssertions) && s.Assertions != nil:
		return invalid("interface.assertions requires capability %q", CapAssertions)
	case s.Assertions != nil:
		if err := s.Assertions.Validate(); err != nil {
			return err
		}
		if backend != BackendK8sScenario {
			if err := s.Assertions.ValidateAgainstArgv(cmd.Argv); err != nil {
				return err
			}
		}
	}

	switch {
	case s.Has(CapConfigKnobs) && len(s.Knobs) == 0:
		return invalid("interface capability %q requires a non-empty knobs list", CapConfigKnobs)
	case !s.Has(CapConfigKnobs) && len(s.Knobs) > 0:
		return invalid("interface.knobs requires capability %q", CapConfigKnobs)
	}
	if len(s.Knobs) > MaxKnobs {
		return invalid("interface.knobs has %d entries, max is %d", len(s.Knobs), MaxKnobs)
	}
	names := make(map[string]struct{}, len(s.Knobs))
	for i, k := range s.Knobs {
		if err := k.Validate(); err != nil {
			return invalid("interface.knobs[%d]: %v", i, err)
		}
		if _, dup := names[k.Name]; dup {
			return invalid("interface.knobs: duplicate knob name %q", k.Name)
		}
		names[k.Name] = struct{}{}
	}
	return nil
}

// Validate checks the assertions switch: mode always/none carries no
// sub-block; env/tag/flag carry exactly their matching sub-block.
func (a AssertionsSpec) Validate() error {
	if !a.Mode.Valid() {
		return invalid("interface.assertions.mode %q must be always, env, tag, flag or none", a.Mode)
	}
	present := []struct {
		mode AssertionMode
		set  bool
	}{
		{AssertionModeEnv, a.Env != nil},
		{AssertionModeTag, a.Tag != nil},
		{AssertionModeFlag, a.Flag != nil},
	}
	for _, p := range present {
		if p.set && p.mode != a.Mode {
			return invalid("interface.assertions.%s is not allowed with mode %q", p.mode, a.Mode)
		}
	}
	switch a.Mode {
	case AssertionModeEnv:
		if a.Env == nil {
			return invalid("interface.assertions mode env requires an env block")
		}
		if len(a.Env.On) == 0 {
			return invalid("interface.assertions.env.on must be non-empty")
		}
		if err := validateAssertionEnv("interface.assertions.env.on", a.Env.On); err != nil {
			return err
		}
		if err := validateAssertionEnv("interface.assertions.env.off", a.Env.Off); err != nil {
			return err
		}
		if len(a.Env.Off) > 0 && maps.Equal(a.Env.On, a.Env.Off) {
			return invalid("interface.assertions.env.on and off must differ")
		}
	case AssertionModeTag:
		if a.Tag == nil {
			return invalid("interface.assertions mode tag requires a tag block")
		}
		if a.Tag.On == "" && a.Tag.Off == "" {
			return invalid("interface.assertions.tag requires on or off")
		}
		if err := validateBuildTags("interface.assertions.tag.on", a.Tag.On); err != nil {
			return err
		}
		if err := validateBuildTags("interface.assertions.tag.off", a.Tag.Off); err != nil {
			return err
		}
		if a.Tag.On == a.Tag.Off {
			return invalid("interface.assertions.tag.on and off must differ")
		}
		for _, tag := range splitTags(a.Tag.On) {
			if slices.Contains(splitTags(a.Tag.Off), tag) {
				return invalid("interface.assertions.tag %q is in both on and off", tag)
			}
		}
	case AssertionModeFlag:
		if a.Flag == nil {
			return invalid("interface.assertions mode flag requires a flag block")
		}
		if len(a.Flag.On) == 0 {
			return invalid("interface.assertions.flag.on must be non-empty")
		}
		if err := validateAssertionFlags("interface.assertions.flag.on", a.Flag.On); err != nil {
			return err
		}
		if err := validateAssertionFlags("interface.assertions.flag.off", a.Flag.Off); err != nil {
			return err
		}
		if slices.Equal(a.Flag.On, a.Flag.Off) {
			return invalid("interface.assertions.flag.on and off must differ")
		}
		for _, flag := range a.Flag.On {
			if slices.Contains(a.Flag.Off, flag) {
				return invalid("interface.assertions.flag %q is in both on and off", flag)
			}
		}
	case AssertionModeAlways, AssertionModeNone:
		// No sub-block allowed; enforced above.
	default:
		Assertf(false, "unhandled assertion mode %q", a.Mode)
	}
	return nil
}

func validateAssertionEnv(field string, env map[string]string) error {
	if len(env) > MaxEnvEntries {
		return invalid("%s has %d entries, max is %d", field, len(env), MaxEnvEntries)
	}
	for k, v := range env {
		if !assertionEnvKeyRe.MatchString(k) {
			return invalid("%s key %q must match [A-Za-z_][A-Za-z0-9_]*", field, k)
		}
		if strings.HasPrefix(k, "LABEXP_") {
			return invalid("%s key %q uses the reserved LABEXP_ prefix", field, k)
		}
		if _, err := CleanText(field+" value", v, MaxArgLen); err != nil {
			return err
		}
	}
	return nil
}

func validateBuildTags(field, tags string) error {
	if tags == "" {
		return nil
	}
	for _, t := range strings.Split(tags, ",") {
		if !buildTagRe.MatchString(t) {
			return invalid("%s %q must be comma-separated build tags matching [A-Za-z0-9_.]+", field, tags)
		}
	}
	return nil
}

func validateAssertionFlags(field string, flags []string) error {
	if len(flags) > MaxArgvItems {
		return invalid("%s has %d items, max is %d", field, len(flags), MaxArgvItems)
	}
	for _, f := range flags {
		clean, err := CleanLine(field, f, MaxArgLen)
		if err != nil {
			return err
		}
		if clean == "" {
			return invalid("%s entries must be non-empty", field)
		}
		if clean != f {
			return invalid("%s entry %q has surrounding whitespace", field, f)
		}
	}
	return nil
}

// Validate checks one knob: name shape and exactly one of values or range.
func (k KnobSpec) Validate() error {
	if !knobNameRe.MatchString(k.Name) {
		return invalid("knob name %q must match %s", k.Name, knobNameRe.String())
	}
	hasValues, hasRange := len(k.Values) > 0, k.Range != nil
	if hasValues == hasRange {
		return invalid("knob %q must set exactly one of values or range", k.Name)
	}
	if hasValues {
		if len(k.Values) > MaxKnobValues {
			return invalid("knob %q has %d values, max is %d", k.Name, len(k.Values), MaxKnobValues)
		}
		seen := make(map[string]struct{}, len(k.Values))
		for _, v := range k.Values {
			if v == "" || len(v) > MaxKnobValueLen {
				return invalid("knob %q values must be 1..%d bytes", k.Name, MaxKnobValueLen)
			}
			clean, err := CleanLine("knob value", v, MaxKnobValueLen)
			if err == nil && clean != v {
				return invalid("knob %q value %q has surrounding whitespace", k.Name, v)
			}
			if err != nil {
				return err
			}
			if _, dup := seen[v]; dup {
				return invalid("knob %q has duplicate value %q", k.Name, v)
			}
			seen[v] = struct{}{}
		}
		return nil
	}
	return k.Range.Validate()
}

// Validate checks a numeric knob range.
func (r KnobRange) Validate() error {
	for _, f := range []float64{r.Min, r.Max, r.Step} {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return invalid("knob range values must be finite")
		}
	}
	if r.Min >= r.Max {
		return invalid("knob range min (%g) must be < max (%g)", r.Min, r.Max)
	}
	if r.Step <= 0 {
		return invalid("knob range step must be > 0, got %g", r.Step)
	}
	// Relative tolerance: decimal widths such as 0.3-0.1 round below 0.2.
	if r.Step > (r.Max-r.Min)*(1+1e-9) {
		return invalid("knob range step (%g) must be <= max-min (%g)", r.Step, r.Max-r.Min)
	}
	if r.Min+r.Step <= r.Min {
		return invalid("knob range step (%g) is below the float64 resolution at min (%g)", r.Step, r.Min)
	}
	steps := (r.Max - r.Min) / r.Step
	if math.IsNaN(steps) || math.IsInf(steps, 0) || steps > MaxKnobRangeSteps {
		return invalid("knob range has more than %d steps", MaxKnobRangeSteps)
	}
	return nil
}
