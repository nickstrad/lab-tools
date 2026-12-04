package domain

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// AssertionsState is what a run recorded about its assertions switch.
//
//   - Mode is the declared mode, or "" when the item declares none.
//   - On is nil when the state is unknown (no declaration, or a backend that
//     cannot apply the switch), otherwise whether assertions were on.
type AssertionsState struct {
	Mode AssertionMode `json:"mode,omitempty"`
	On   *bool         `json:"on,omitempty"`
}

// Known reports whether the state says assertions were on or off.
func (s AssertionsState) Known() bool { return s.On != nil }

// ApplyAssertions applies the "on" side of the assertions switch to a command
// and reports the resulting state. It is a pure function: argv and env are not
// modified, and the returned values never alias them.
//
//   - nil spec: unchanged, state unknown.
//   - always: unchanged, on (no switch exists).
//   - none: unchanged, off (a bench item; labexp never turns assertions on).
//   - env: on is merged into env and overrides the same keys from command.env.
//   - tag: -tags=<on> is added to a `go test|build|vet` argv, merged with any
//     existing -tags list. An existing off tag is an error, and so is a non-go
//     argv.
//   - flag: the on flags are appended before the first "-args" or "--"
//     separator (or at the end). An off flag already in argv is an error.
func ApplyAssertions(a *AssertionsSpec, argv []string, env map[string]string) ([]string, map[string]string, AssertionsState, error) {
	outArgv := slices.Clone(argv)
	outEnv := maps.Clone(env)
	if a == nil {
		return outArgv, outEnv, AssertionsState{}, nil
	}
	on, off := true, false
	state := AssertionsState{Mode: a.Mode, On: &on}
	switch a.Mode {
	case AssertionModeAlways:
	case AssertionModeNone:
		state.On = &off
	case AssertionModeEnv:
		if a.Env == nil {
			return nil, nil, AssertionsState{}, invalid("assertions mode env requires an env block")
		}
		if outEnv == nil && len(a.Env.On) > 0 {
			outEnv = make(map[string]string, len(a.Env.On))
		}
		maps.Copy(outEnv, a.Env.On)
	case AssertionModeTag:
		if a.Tag == nil {
			return nil, nil, AssertionsState{}, invalid("assertions mode tag requires a tag block")
		}
		var err error
		if outArgv, err = applyTags(outArgv, a.Tag); err != nil {
			return nil, nil, AssertionsState{}, err
		}
	case AssertionModeFlag:
		if a.Flag == nil {
			return nil, nil, AssertionsState{}, invalid("assertions mode flag requires a flag block")
		}
		var err error
		if outArgv, err = applyFlags(outArgv, a.Flag); err != nil {
			return nil, nil, AssertionsState{}, err
		}
	default:
		return nil, nil, AssertionsState{}, invalid("assertions mode %q is unknown", a.Mode)
	}
	return outArgv, outEnv, state, nil
}

// goTagSubcommands are the go subcommands whose -tags flag selects build tags.
var goTagSubcommands = []string{"test", "build", "vet"}

// IsGoTagCommand reports whether argv is `go test`, `go build` or `go vet`,
// the commands a build-tag switch can be added to.
func IsGoTagCommand(argv []string) bool {
	return len(argv) >= 2 && path.Base(argv[0]) == "go" && slices.Contains(goTagSubcommands, argv[1])
}

func splitTags(s string) []string {
	var out []string
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// tagFlagValue recognises -tags=v, --tags=v, -tags v and --tags v at argv[i].
// It returns the value, how many argv entries the flag spans (0 when argv[i] is
// not a tags flag) and whether the value was missing.
func tagFlagValue(argv []string, i int) (value string, span int, missing bool) {
	a := argv[i]
	for _, p := range []string{"-tags", "--tags"} {
		if a == p {
			if i+1 >= len(argv) {
				return "", 1, true
			}
			return argv[i+1], 2, false
		}
		if v, ok := strings.CutPrefix(a, p+"="); ok {
			return v, 1, false
		}
	}
	return "", 0, false
}

func applyTags(argv []string, t *AssertionTagSpec) ([]string, error) {
	if !IsGoTagCommand(argv) {
		return nil, invalid("assertions mode tag needs a go test, go build or go vet argv")
	}
	on, off := splitTags(t.On), splitTags(t.Off)
	var existing []string
	flagAt, flagSpan := -1, 0
	for i := 2; i < len(argv); i++ {
		if argv[i] == "-args" || argv[i] == "--" {
			break
		}
		v, span, missing := tagFlagValue(argv, i)
		if span == 0 {
			continue
		}
		if missing {
			return nil, invalid("argv has -tags without a value")
		}
		existing = append(existing, splitTags(v)...)
		if flagAt < 0 {
			flagAt, flagSpan = i, span
		}
		i += span - 1
	}
	for _, tag := range existing {
		if slices.Contains(off, tag) {
			return nil, invalid("argv has build tag %q, which switches assertions off", tag)
		}
	}
	if len(on) == 0 {
		return slices.Clone(argv), nil
	}
	merged := slices.Clone(existing)
	for _, tag := range on {
		if !slices.Contains(merged, tag) {
			merged = append(merged, tag)
		}
	}
	joined := "-tags=" + strings.Join(merged, ",")
	if flagAt < 0 {
		return slices.Insert(slices.Clone(argv), 2, joined), nil
	}
	// Rewrite the first -tags flag and drop any later duplicates.
	rebuilt := slices.Clone(argv[:flagAt])
	rebuilt = append(rebuilt, joined)
	for i := flagAt + flagSpan; i < len(argv); i++ {
		if argv[i] == "-args" || argv[i] == "--" {
			rebuilt = append(rebuilt, argv[i:]...)
			break
		}
		if _, span, _ := tagFlagValue(argv, i); span > 0 {
			i += span - 1
			continue
		}
		rebuilt = append(rebuilt, argv[i])
	}
	return rebuilt, nil
}

func flagSeparatorIndex(argv []string) int {
	for i, a := range argv {
		if a == "-args" || a == "--" {
			return i
		}
	}
	return len(argv)
}

func applyFlags(argv []string, f *AssertionFlagSpec) ([]string, error) {
	for _, bad := range f.Off {
		if slices.Contains(argv, bad) {
			return nil, invalid("argv has flag %q, which switches assertions off", bad)
		}
	}
	if len(f.On) == 0 || containsRun(argv, f.On) {
		return slices.Clone(argv), nil
	}
	at := flagSeparatorIndex(argv)
	out := make([]string, 0, len(argv)+len(f.On))
	out = append(out, argv[:at]...)
	out = append(out, f.On...)
	return append(out, argv[at:]...), nil
}

// containsRun reports whether sub appears as a contiguous run in s.
func containsRun(s, sub []string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// ValidateAgainstArgv checks the switch against the item's command: tag mode
// needs a go test/build/vet argv, and the argv must not already carry an off
// flag or tag. Templates in argv are not expanded here.
func (a AssertionsSpec) ValidateAgainstArgv(argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	if _, _, _, err := ApplyAssertions(&a, argv, nil); err != nil {
		return invalid("interface.assertions: %v", err)
	}
	return nil
}

// AssertionsStateFor reports what ApplyAssertions records for spec on the
// given backend. The k8s-scenario backend runs drivers labexp does not
// rewrite, so an env, tag or flag switch is unknown there.
func AssertionsStateFor(spec ExperimentSpec, backend Backend) AssertionsState {
	if spec.Interface == nil || spec.Interface.Assertions == nil {
		return AssertionsState{}
	}
	a := spec.Interface.Assertions
	on, off := true, false
	switch a.Mode {
	case AssertionModeAlways:
		return AssertionsState{Mode: a.Mode, On: &on}
	case AssertionModeNone:
		return AssertionsState{Mode: a.Mode, On: &off}
	}
	if backend == BackendK8sScenario {
		return AssertionsState{Mode: a.Mode}
	}
	return AssertionsState{Mode: a.Mode, On: &on}
}

// DescribeAssertions renders the REPRO.md value, for example
// "on (mode env: K=1)", "off (mode none)" or "unknown (no assertions declaration)".
func DescribeAssertions(st AssertionsState, a *AssertionsSpec) string {
	if st.Mode == "" {
		return "unknown (no assertions declaration)"
	}
	state := "unknown"
	if st.On != nil {
		state = "off"
		if *st.On {
			state = "on"
		}
	}
	detail := "mode " + string(st.Mode)
	if a != nil && st.On != nil && *st.On {
		switch {
		case st.Mode == AssertionModeEnv && a.Env != nil:
			keys := slices.Sorted(maps.Keys(a.Env.On))
			pairs := make([]string, len(keys))
			for i, k := range keys {
				pairs[i] = k + "=" + a.Env.On[k]
			}
			detail += ": " + strings.Join(pairs, " ")
		case st.Mode == AssertionModeTag && a.Tag != nil:
			if a.Tag.On != "" {
				detail += ": -tags=" + a.Tag.On
			} else {
				detail += ": no tag needed"
			}
		case st.Mode == AssertionModeFlag && a.Flag != nil:
			detail += ": " + strings.Join(a.Flag.On, " ")
		}
	}
	return fmt.Sprintf("%s (%s)", state, detail)
}

// AssertionLintWarnings returns the lint warnings about an item's assertions
// declaration. A lint command prints them; they do not block registration.
func AssertionLintWarnings(spec ExperimentSpec) []string {
	if spec.Interface == nil || spec.Interface.Assertions == nil {
		return []string{"no assertions declaration: runs will record assertions_on as unknown; declare interface.assertions (mode always, env, tag, flag or none)"}
	}
	return nil
}
