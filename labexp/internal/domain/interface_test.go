package domain

import (
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestCapabilityRegistry(t *testing.T) {
	caps := Capabilities()
	if len(caps) != 17 {
		t.Fatalf("registry has %d capabilities, want 17", len(caps))
	}
	// Statuses must match labexp/INTERFACE.md section 9.
	wantStatus := map[Capability]CapabilityStatus{
		CapAssertions:       CapabilitySupported,
		CapConfigKnobs:      CapabilityDeclared,
		CapBench:            CapabilityReserved,
		CapDeterminismCheck: CapabilityReserved,
	}
	seen := map[Capability]bool{}
	for _, c := range caps {
		if c.Name == "" || seen[c.Name] {
			t.Fatalf("empty or duplicate capability name %q", c.Name)
		}
		seen[c.Name] = true
		if strings.TrimSpace(c.Requires) == "" {
			t.Errorf("capability %q has empty Requires", c.Name)
		}
		if !c.Status.Valid() {
			t.Errorf("capability %q has invalid status %q", c.Name, c.Status)
		}
		want := CapabilitySupported
		if w, ok := wantStatus[c.Name]; ok {
			want = w
		}
		if c.Status != want {
			t.Errorf("capability %q status = %q, want %q", c.Name, c.Status, want)
		}
		got, ok := LookupCapability(string(c.Name))
		if !ok || got != c {
			t.Errorf("LookupCapability(%q) = %+v, %v", c.Name, got, ok)
		}
	}
	if _, ok := LookupCapability("nope"); ok {
		t.Fatal("LookupCapability accepted unknown name")
	}
	caps[0].Name = "mutated"
	if Capabilities()[0].Name != CapRun {
		t.Fatal("Capabilities() did not return a copy")
	}
}

type ifaceCase struct {
	name     string
	backend  Backend
	seedMode SeedMode
	cmd      CommandSpec
	spec     InterfaceSpec
	ok       bool
}

func caps(cs ...Capability) []Capability { return cs }

func TestInterfaceSpecValidate(t *testing.T) {
	exitCmd := CommandSpec{Argv: []string{"x"}, Parser: ParserExitCode}
	goTestCmd := CommandSpec{Argv: []string{"go", "test", "./..."}, Parser: ParserGoTestJSON}
	fuzzCmd := CommandSpec{Argv: []string{"x"}, Parser: ParserGoFuzz, WritableWorkspace: true, ExportPaths: []string{"testdata/fuzz"}}
	jsonCmd := CommandSpec{Argv: []string{"x"}, Parser: ParserCustomJSON}
	base := func(c ...Capability) InterfaceSpec { return InterfaceSpec{Version: 1, Capabilities: c} }
	withA := func(a *AssertionsSpec) InterfaceSpec {
		s := base(CapRun, CapAssertions)
		s.Assertions = a
		return s
	}
	withK := func(k ...KnobSpec) InterfaceSpec {
		s := base(CapRun, CapConfigKnobs)
		s.Knobs = k
		return s
	}
	rng := func(lo, hi, st float64) *KnobRange { return &KnobRange{Min: lo, Max: hi, Step: st} }

	cases := []ifaceCase{
		// Core shape.
		{name: "minimal", spec: base(CapRun), ok: true},
		{name: "full supported set", spec: base(CapRun, CapSeededSweep, CapReplayLine, CapPinnedSeeds, CapArtifactsDir, CapRace, CapProperty, CapDeterminismCheck, CapBench), ok: true},
		{name: "version 0", spec: InterfaceSpec{Capabilities: caps(CapRun)}},
		{name: "version 2", spec: InterfaceSpec{Version: 2, Capabilities: caps(CapRun)}},
		{name: "no capabilities", spec: base()},
		{name: "missing run", spec: base(CapReplayLine)},
		{name: "unknown capability", spec: base(CapRun, "teleport")},
		{name: "duplicate capability", spec: base(CapRun, CapRun)},
		// Seeds.
		{name: "seeded-sweep range", seedMode: SeedModeRange, spec: base(CapRun, CapSeededSweep), ok: true},
		{name: "seeded-sweep loop", seedMode: SeedModeLoop, spec: base(CapRun, CapSeededSweep), ok: true},
		{name: "seeded-sweep none", seedMode: SeedModeNone, spec: base(CapRun, CapSeededSweep)},
		{name: "property duration", seedMode: SeedModeDuration, spec: base(CapRun, CapProperty)},
		{name: "soak duration", seedMode: SeedModeDuration, spec: base(CapRun, CapSoak), ok: true},
		{name: "soak none", seedMode: SeedModeNone, spec: base(CapRun, CapSoak), ok: true},
		{name: "soak range", seedMode: SeedModeRange, spec: base(CapRun, CapSoak)},
		// Parser / command.
		{name: "fuzz go-fuzz", cmd: fuzzCmd, spec: base(CapRun, CapFuzz, CapCorpusExport), ok: true},
		{name: "fuzz wrong parser", spec: base(CapRun, CapFuzz)},
		{name: "corpus-export no writable", cmd: CommandSpec{Parser: ParserGoFuzz, ExportPaths: []string{"a"}}, spec: base(CapRun, CapCorpusExport)},
		{name: "corpus-export no paths", cmd: CommandSpec{Parser: ParserGoFuzz, WritableWorkspace: true}, spec: base(CapRun, CapCorpusExport)},
		{name: "summary-json custom-json", cmd: jsonCmd, spec: base(CapRun, CapSummaryJSON), ok: true},
		{name: "summary-json wrong parser", spec: base(CapRun, CapSummaryJSON)},
		// Backend.
		{name: "scenario k8s-scenario", backend: BackendK8sScenario, seedMode: SeedModeDuration, spec: base(CapRun, CapScenario, CapStopFile, CapSoak), ok: true},
		{name: "scenario local", spec: base(CapRun, CapScenario)},
		{name: "stop-file k8s", backend: BackendK8s, spec: base(CapRun, CapStopFile)},
		// Assertions.
		{name: "assertions cap without block", spec: base(CapRun, CapAssertions)},
		{name: "assertions block without cap", spec: InterfaceSpec{Version: 1, Capabilities: caps(CapRun), Assertions: &AssertionsSpec{Mode: AssertionModeAlways}}},
		{name: "assert always", spec: withA(&AssertionsSpec{Mode: AssertionModeAlways}), ok: true},
		{name: "assert none", spec: withA(&AssertionsSpec{Mode: AssertionModeNone}), ok: true},
		{name: "assert bad mode", spec: withA(&AssertionsSpec{Mode: "sometimes"})},
		{name: "assert always with env", spec: withA(&AssertionsSpec{Mode: AssertionModeAlways, Env: &AssertionEnvSpec{On: map[string]string{"A": "1"}}})},
		{name: "assert none with flag", spec: withA(&AssertionsSpec{Mode: AssertionModeNone, Flag: &AssertionFlagSpec{On: []string{"-a"}}})},
		{name: "assert env ok", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}, Off: map[string]string{"K": "0"}}}), ok: true},
		{name: "assert env missing block", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv})},
		{name: "assert env empty on", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{Off: map[string]string{"K": "0"}}})},
		{name: "assert env plus tag", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}}, Tag: &AssertionTagSpec{On: "x"}})},
		{name: "assert env LABEXP key", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"LABEXP_STOP_FILE": "1"}}})},
		{name: "assert env LABEXP off key", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}, Off: map[string]string{"LABEXP_X": "0"}}})},
		{name: "assert env bad key", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"A=B": "1"}}})},
		{name: "assert env NUL value", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"A": "\x00"}}})},
		{name: "assert tag off only", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{Off: "noassert"}}), ok: true, cmd: goTestCmd},
		{name: "assert tag list", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "assert,go1.22,x_y"}}), ok: true, cmd: goTestCmd},
		{name: "assert tag both empty", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{}})},
		{name: "assert tag missing block", spec: withA(&AssertionsSpec{Mode: AssertionModeTag})},
		{name: "assert tag bad char", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "a b"}})},
		{name: "assert tag empty element", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "a,,b"}})},
		{name: "assert tag negation", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "!a"}})},
		{name: "assert flag ok", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-assert"}}}), ok: true},
		{name: "assert flag empty on", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{Off: []string{"-x"}}})},
		{name: "assert flag blank item", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{" "}}})},
		{name: "assert flag newline", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-a\n-b"}}})},
		{name: "assert flag plus env", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-a"}}, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}}})},
		// Knobs.
		{name: "knobs cap without list", spec: base(CapRun, CapConfigKnobs)},
		{name: "knobs list without cap", spec: InterfaceSpec{Version: 1, Capabilities: caps(CapRun), Knobs: []KnobSpec{{Name: "a", Values: []string{"1"}}}}},
		{name: "knobs ok", spec: withK(KnobSpec{Name: "regions", Values: []string{"3", "5"}}, KnobSpec{Name: "faultRate", Range: rng(0, 0.2, 0.05)}), ok: true},
		{name: "knob name uppercase start", spec: withK(KnobSpec{Name: "Regions", Values: []string{"3"}})},
		{name: "knob name dash", spec: withK(KnobSpec{Name: "fault-rate", Values: []string{"3"}})},
		{name: "knob name 32 chars", spec: withK(KnobSpec{Name: "a" + strings.Repeat("b", 31), Values: []string{"3"}}), ok: true},
		{name: "knob name 33 chars", spec: withK(KnobSpec{Name: "a" + strings.Repeat("b", 32), Values: []string{"3"}})},
		{name: "knob duplicate name", spec: withK(KnobSpec{Name: "a", Values: []string{"1"}}, KnobSpec{Name: "a", Values: []string{"2"}})},
		{name: "knob neither", spec: withK(KnobSpec{Name: "a"})},
		{name: "knob both", spec: withK(KnobSpec{Name: "a", Values: []string{"1"}, Range: rng(0, 1, 1)})},
		{name: "knob 64 values", spec: withK(KnobSpec{Name: "a", Values: nValues(64)}), ok: true},
		{name: "knob 65 values", spec: withK(KnobSpec{Name: "a", Values: nValues(65)})},
		{name: "knob empty value", spec: withK(KnobSpec{Name: "a", Values: []string{""}})},
		{name: "knob 128-byte value", spec: withK(KnobSpec{Name: "a", Values: []string{strings.Repeat("v", 128)}}), ok: true},
		{name: "knob 129-byte value", spec: withK(KnobSpec{Name: "a", Values: []string{strings.Repeat("v", 129)}})},
		{name: "knob duplicate value", spec: withK(KnobSpec{Name: "a", Values: []string{"1", "1"}})},
		{name: "range min==max", spec: withK(KnobSpec{Name: "a", Range: rng(1, 1, 1)})},
		{name: "range min>max", spec: withK(KnobSpec{Name: "a", Range: rng(2, 1, 1)})},
		{name: "range step 0", spec: withK(KnobSpec{Name: "a", Range: rng(0, 1, 0)})},
		{name: "range step negative", spec: withK(KnobSpec{Name: "a", Range: rng(0, 1, -1)})},
		{name: "range NaN", spec: withK(KnobSpec{Name: "a", Range: rng(math.NaN(), 1, 1)})},
		{name: "range Inf", spec: withK(KnobSpec{Name: "a", Range: rng(0, math.Inf(1), 1)})},
		{name: "range 10000 steps", spec: withK(KnobSpec{Name: "a", Range: rng(0, 10000, 1)}), ok: true},
		{name: "range 10001 steps", spec: withK(KnobSpec{Name: "a", Range: rng(0, 10001, 1)})},
		{name: "range overflow width", spec: withK(KnobSpec{Name: "a", Range: rng(-math.MaxFloat64, math.MaxFloat64, 1)})},
		{name: "too many knobs", spec: withK(nKnobs(MaxKnobs + 1)...)},
		{name: "max knobs", spec: withK(nKnobs(MaxKnobs)...), ok: true},
		// Review follow-ups (Fable, 2026-12-03): unreachable ranges, float resolution,
		// whitespace near-duplicates, strict env keys, switches that switch nothing.
		{name: "range step == width", spec: withK(KnobSpec{Name: "a", Range: rng(0, 1, 1)}), ok: true},
		{name: "range step > width", spec: withK(KnobSpec{Name: "a", Range: rng(0, 1, 5)})},
		{name: "range step == decimal width", spec: withK(KnobSpec{Name: "a", Range: rng(0.1, 0.3, 0.2)}), ok: true},
		{name: "range step below resolution", spec: withK(KnobSpec{Name: "a", Range: rng(1e17, 100000000000000016, 1)})},
		{name: "knob value surrounding space", spec: withK(KnobSpec{Name: "a", Values: []string{"1", " 1"}})},
		{name: "knob value whitespace only", spec: withK(KnobSpec{Name: "a", Values: []string{"   "}})},
		{name: "knob value newline", spec: withK(KnobSpec{Name: "a", Values: []string{"1\n2"}})},
		{name: "knob value NUL", spec: withK(KnobSpec{Name: "a", Values: []string{"1\x002"}})},
		{name: "assert flag surrounding space", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{" -a "}}})},
		{name: "assert flag bad off", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-a"}, Off: []string{" "}}})},
		{name: "assert flag on==off", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-a"}, Off: []string{"-a"}}})},
		{name: "assert flag too many", spec: withA(&AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: nValues(MaxArgvItems + 1)}})},
		{name: "assert env key spaces", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{" A B ": "1"}}})},
		{name: "assert env key leading digit", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"1A": "1"}}})},
		{name: "assert env on==off", spec: withA(&AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"A": "1"}, Off: map[string]string{"A": "1"}}})},
		{name: "assert tag on==off", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "x", Off: "x"}})},
		{name: "assert tag bad off", spec: withA(&AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "x", Off: "a b"}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend, seedMode, cmd := tc.backend, tc.seedMode, tc.cmd
			if backend == "" {
				backend = BackendLocal
			}
			if seedMode == "" {
				seedMode = SeedModeRange
			}
			if cmd.Parser == "" {
				cmd = exitCmd
			}
			err := tc.spec.Validate(backend, seedMode, cmd)
			if tc.ok && err != nil {
				t.Fatalf("want valid, got %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
		})
	}
}

func nValues(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strings.Repeat("x", i+1)
	}
	return out
}

func nKnobs(n int) []KnobSpec {
	out := make([]KnobSpec, n)
	for i := range out {
		out[i] = KnobSpec{Name: "k" + strings.Repeat("a", i), Values: []string{"1"}}
	}
	return out
}

func TestExperimentSpecInterfaceIntegration(t *testing.T) {
	spec := ExperimentSpec{
		Command:   CommandSpec{Argv: []string{"go", "test"}, Parser: ParserGoTestJSON, Env: map[string]string{"A": "1"}},
		Resources: ResourceSpec{EstCPUMillis: 100, EstMemoryMB: 64, MaxMemoryMB: 128, TimeoutSec: 60},
	}
	before, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "interface") {
		t.Fatalf("spec without interface leaked key: %s", before)
	}

	spec.Interface = &InterfaceSpec{
		Version:      1,
		Capabilities: caps(CapRun, CapSeededSweep, CapAssertions, CapConfigKnobs),
		Assertions:   &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}}},
		Knobs:        []KnobSpec{{Name: "r", Values: []string{"3"}}, {Name: "f", Range: &KnobRange{Max: 1, Step: 0.5}}},
	}
	if err := spec.Validate(KindDST, BackendLocal, SeedModeRange); err != nil {
		t.Fatalf("valid spec with interface: %v", err)
	}
	if err := spec.Validate(KindDST, BackendLocal, SeedModeDuration); !errors.Is(err, ErrInvalid) {
		t.Fatalf("seeded-sweep with duration seedMode: want ErrInvalid, got %v", err)
	}

	// Clone deep-copies the interface block.
	c := spec.Clone()
	c.Interface.Capabilities[0] = "mutated"
	c.Interface.Assertions.Env.On["K"] = "mutated"
	c.Interface.Knobs[0].Values[0] = "mutated"
	c.Interface.Knobs[1].Range.Max = 99
	if spec.Interface.Capabilities[0] != CapRun || spec.Interface.Assertions.Env.On["K"] != "1" ||
		spec.Interface.Knobs[0].Values[0] != "3" || spec.Interface.Knobs[1].Range.Max != 1 {
		t.Fatal("ExperimentSpec.Clone did not deep copy Interface")
	}

	// JSON round-trip preserves the block with snake_case/lowercase keys.
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var back ExperimentSpec
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Validate(KindDST, BackendLocal, SeedModeRange); err != nil || back.Interface == nil || len(back.Interface.Knobs) != 2 {
		t.Fatalf("JSON round-trip lost interface: %s (%v)", b, err)
	}
}

// TestPropertyInterfaceValidateNoPanic drives Validate with random mixes of
// valid and invalid fields; it must never panic and must only return nil or
// ErrInvalid.
func TestPropertyInterfaceValidateNoPanic(t *testing.T) {
	r := rand.New(rand.NewPCG(20261203, 7))
	all := Capabilities()
	modes := []AssertionMode{AssertionModeAlways, AssertionModeEnv, AssertionModeTag, AssertionModeFlag, AssertionModeNone, "bogus"}
	backends := AllBackends()
	seedModes := AllSeedModes()
	parsers := AllParserKinds()
	for i := range 3000 {
		s := InterfaceSpec{Version: r.IntN(3)}
		for range r.IntN(6) {
			s.Capabilities = append(s.Capabilities, all[r.IntN(len(all))].Name)
		}
		if r.IntN(2) == 0 {
			a := &AssertionsSpec{Mode: modes[r.IntN(len(modes))]}
			if r.IntN(2) == 0 {
				a.Env = &AssertionEnvSpec{On: map[string]string{"K": "1"}}
			}
			if r.IntN(3) == 0 {
				a.Tag = &AssertionTagSpec{On: "t"}
			}
			if r.IntN(3) == 0 {
				a.Flag = &AssertionFlagSpec{On: []string{"-a"}}
			}
			s.Assertions = a
		}
		for range r.IntN(3) {
			k := KnobSpec{Name: []string{"a", "b", "Bad"}[r.IntN(3)]}
			if r.IntN(2) == 0 {
				k.Values = []string{"1"}
			} else {
				k.Range = &KnobRange{Min: r.Float64(), Max: r.Float64() * 2, Step: r.Float64() - 0.1}
			}
			s.Knobs = append(s.Knobs, k)
		}
		cmd := CommandSpec{Parser: parsers[r.IntN(len(parsers))], WritableWorkspace: r.IntN(2) == 0}
		err := s.Validate(backends[r.IntN(len(backends))], seedModes[r.IntN(len(seedModes))], cmd)
		if err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatalf("iter %d: non-ErrInvalid error %v", i, err)
		}
		c := s.Clone()
		if (c == nil) || c.Version != s.Version || len(c.Capabilities) != len(s.Capabilities) {
			t.Fatalf("iter %d: clone mismatch", i)
		}
	}
}

func FuzzInterfaceValidate(f *testing.F) {
	f.Add(`{"version":1,"capabilities":["run","assertions"],"assertions":{"mode":"tag","tag":{"off":"noassert"}}}`, "local", "range", "exit-code")
	f.Add(`{"version":1,"capabilities":["run","config-knobs"],"knobs":[{"name":"r","range":{"min":0,"max":1,"step":0.1}}]}`, "k8s", "loop", "go-fuzz")
	f.Add(`{"version":1,"capabilities":["run","scenario","stop-file"]}`, "k8s-scenario", "duration", "custom-json")
	f.Fuzz(func(t *testing.T, raw, backend, seedMode, parser string) {
		var s InterfaceSpec
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return
		}
		err := s.Validate(Backend(backend), SeedMode(seedMode), CommandSpec{Parser: ParserKind(parser)})
		if err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatalf("non-ErrInvalid error: %v", err)
		}
		_ = s.Clone()
	})
}

// TestInterfaceSpecCloneIsDeep mutates every reference field of a clone and
// checks the original is untouched (review follow-up: Env.Off, Flag, Tag).
func TestInterfaceSpecCloneIsDeep(t *testing.T) {
	orig := &InterfaceSpec{
		Version:      1,
		Capabilities: caps(CapRun, CapAssertions, CapConfigKnobs),
		Assertions: &AssertionsSpec{
			Mode: AssertionModeEnv,
			Env:  &AssertionEnvSpec{On: map[string]string{"A": "1"}, Off: map[string]string{"A": "0"}},
			Tag:  &AssertionTagSpec{On: "x", Off: "noassert"},
			Flag: &AssertionFlagSpec{On: []string{"-a"}, Off: []string{"-b"}},
		},
		Knobs: []KnobSpec{{Name: "v", Values: []string{"1", "2"}}, {Name: "r", Range: &KnobRange{Min: 0, Max: 1, Step: 0.5}}},
	}
	before, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	c := orig.Clone()
	c.Capabilities[0] = "mutated"
	c.Assertions.Mode = AssertionModeNone
	c.Assertions.Env.On["A"] = "x"
	c.Assertions.Env.Off["A"] = "x"
	c.Assertions.Tag.On, c.Assertions.Tag.Off = "y", "y"
	c.Assertions.Flag.On[0], c.Assertions.Flag.Off[0] = "-z", "-z"
	c.Knobs[0].Values[0] = "9"
	c.Knobs[1].Range.Step = 0.25
	c.Knobs[0].Name = "w"
	after, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("Clone aliases the original:\nbefore %s\nafter  %s", before, after)
	}
}
