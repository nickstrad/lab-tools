package domain

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func boolp(b bool) *bool { return &b }

func TestApplyAssertionsTable(t *testing.T) {
	envA := &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"MY_ASSERT": "1"}, Off: map[string]string{"MY_ASSERT": "0"}}}
	tagA := &AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "assert", Off: "noassert"}}
	tagOffOnly := &AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{Off: "noassert"}}
	flagA := &AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-assert"}, Off: []string{"-noassert"}}}
	goTest := []string{"go", "test", "./..."}

	cases := []struct {
		name     string
		spec     *AssertionsSpec
		argv     []string
		env      map[string]string
		wantArgv []string
		wantEnv  map[string]string
		wantMode AssertionMode
		wantOn   *bool
		wantErr  string
	}{
		{name: "no declaration", argv: goTest, env: map[string]string{"A": "1"}, wantArgv: goTest, wantEnv: map[string]string{"A": "1"}},
		{name: "always", spec: &AssertionsSpec{Mode: AssertionModeAlways}, argv: goTest, wantArgv: goTest, wantMode: AssertionModeAlways, wantOn: boolp(true)},
		{name: "none is off and untouched", spec: &AssertionsSpec{Mode: AssertionModeNone}, argv: goTest, wantArgv: goTest, wantMode: AssertionModeNone, wantOn: boolp(false)},
		{name: "env into empty", spec: envA, argv: goTest, wantArgv: goTest, wantEnv: map[string]string{"MY_ASSERT": "1"}, wantMode: AssertionModeEnv, wantOn: boolp(true)},
		{name: "env overrides command.env", spec: envA, argv: goTest, env: map[string]string{"MY_ASSERT": "0", "K": "v"}, wantArgv: goTest, wantEnv: map[string]string{"MY_ASSERT": "1", "K": "v"}, wantMode: AssertionModeEnv, wantOn: boolp(true)},
		{name: "tag added", spec: tagA, argv: goTest, wantArgv: []string{"go", "test", "-tags=assert", "./..."}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag merged with =", spec: tagA, argv: []string{"go", "test", "-tags=race_x,foo", "./..."}, wantArgv: []string{"go", "test", "-tags=race_x,foo,assert", "./..."}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag merged with space form", spec: tagA, argv: []string{"go", "build", "-tags", "foo", "./..."}, wantArgv: []string{"go", "build", "-tags=foo,assert", "./..."}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag already present", spec: tagA, argv: []string{"go", "vet", "-tags=assert", "./..."}, wantArgv: []string{"go", "vet", "-tags=assert", "./..."}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag duplicates collapse", spec: tagA, argv: []string{"go", "test", "-tags=a", "-tags", "b", "./..."}, wantArgv: []string{"go", "test", "-tags=a,b,assert", "./..."}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag after -args is a program flag", spec: tagA, argv: []string{"go", "test", "./...", "-args", "-tags=x"}, wantArgv: []string{"go", "test", "-tags=assert", "./...", "-args", "-tags=x"}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag with empty on is on without change", spec: tagOffOnly, argv: goTest, wantArgv: goTest, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "tag off in argv refused", spec: tagA, argv: []string{"go", "test", "-tags=foo,noassert", "./..."}, wantErr: "noassert"},
		{name: "tag off in argv refused even when on is empty", spec: tagOffOnly, argv: []string{"go", "test", "--tags", "noassert"}, wantErr: "noassert"},
		{name: "tag non-go refused", spec: tagA, argv: []string{"./bin/run"}, wantErr: "go test"},
		{name: "tag go run refused", spec: tagA, argv: []string{"go", "run", "."}, wantErr: "go test"},
		{name: "tag dangling -tags", spec: tagA, argv: []string{"go", "test", "-tags"}, wantErr: "without a value"},
		{name: "tag absolute go path", spec: tagA, argv: []string{"/usr/local/go/bin/go", "test"}, wantArgv: []string{"/usr/local/go/bin/go", "test", "-tags=assert"}, wantMode: AssertionModeTag, wantOn: boolp(true)},
		{name: "flag appended", spec: flagA, argv: []string{"./bin/run", "--n=3"}, wantArgv: []string{"./bin/run", "--n=3", "-assert"}, wantMode: AssertionModeFlag, wantOn: boolp(true)},
		{name: "flag before -args", spec: flagA, argv: []string{"go", "test", "./...", "-args", "-seed=1"}, wantArgv: []string{"go", "test", "./...", "-assert", "-args", "-seed=1"}, wantMode: AssertionModeFlag, wantOn: boolp(true)},
		{name: "flag before --", spec: flagA, argv: []string{"x", "a", "--", "rest"}, wantArgv: []string{"x", "a", "-assert", "--", "rest"}, wantMode: AssertionModeFlag, wantOn: boolp(true)},
		{name: "flag already present", spec: flagA, argv: []string{"x", "-assert"}, wantArgv: []string{"x", "-assert"}, wantMode: AssertionModeFlag, wantOn: boolp(true)},
		{name: "flag off in argv refused", spec: flagA, argv: []string{"x", "-noassert"}, wantErr: "-noassert"},
		{name: "flag two on flags", spec: &AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-a", "-b=1"}}}, argv: []string{"x"}, wantArgv: []string{"x", "-a", "-b=1"}, wantMode: AssertionModeFlag, wantOn: boolp(true)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			argvIn, envIn := slices.Clone(tc.argv), maps.Clone(tc.env)
			gotArgv, gotEnv, st, err := ApplyAssertions(tc.spec, tc.argv, tc.env)
			if !slices.Equal(argvIn, tc.argv) || !maps.Equal(envIn, tc.env) {
				t.Fatalf("inputs were modified: argv %v env %v", tc.argv, tc.env)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(gotArgv, tc.wantArgv) {
				t.Errorf("argv = %v, want %v", gotArgv, tc.wantArgv)
			}
			if len(gotEnv) != len(tc.wantEnv) || (len(tc.wantEnv) > 0 && !maps.Equal(gotEnv, tc.wantEnv)) {
				t.Errorf("env = %v, want %v", gotEnv, tc.wantEnv)
			}
			if st.Mode != tc.wantMode {
				t.Errorf("mode = %q, want %q", st.Mode, tc.wantMode)
			}
			if (st.On == nil) != (tc.wantOn == nil) || (st.On != nil && *st.On != *tc.wantOn) {
				t.Errorf("on = %v, want %v", st.On, tc.wantOn)
			}
		})
	}
}

func TestApplyAssertionsOutputsDoNotAlias(t *testing.T) {
	spec := &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}}}
	argv := []string{"x"}
	env := map[string]string{"A": "1"}
	gotArgv, gotEnv, _, err := ApplyAssertions(spec, argv, env)
	if err != nil {
		t.Fatal(err)
	}
	gotArgv[0] = "changed"
	gotEnv["Z"] = "z"
	if argv[0] != "x" || len(env) != 1 {
		t.Fatalf("outputs alias inputs: %v %v", argv, env)
	}
}

func TestAssertionsStateFor(t *testing.T) {
	mk := func(a *AssertionsSpec) ExperimentSpec {
		if a == nil {
			return ExperimentSpec{}
		}
		return ExperimentSpec{Interface: &InterfaceSpec{Version: 1, Assertions: a}}
	}
	env := &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1"}}}
	cases := []struct {
		name    string
		spec    ExperimentSpec
		backend Backend
		mode    AssertionMode
		on      *bool
	}{
		{"undeclared", mk(nil), BackendLocal, "", nil},
		{"always", mk(&AssertionsSpec{Mode: AssertionModeAlways}), BackendLocal, AssertionModeAlways, boolp(true)},
		{"none", mk(&AssertionsSpec{Mode: AssertionModeNone}), BackendK8s, AssertionModeNone, boolp(false)},
		{"env local", mk(env), BackendLocal, AssertionModeEnv, boolp(true)},
		{"env k8s", mk(env), BackendK8s, AssertionModeEnv, boolp(true)},
		{"env scenario unknown", mk(env), BackendK8sScenario, AssertionModeEnv, nil},
		{"always scenario", mk(&AssertionsSpec{Mode: AssertionModeAlways}), BackendK8sScenario, AssertionModeAlways, boolp(true)},
	}
	for _, tc := range cases {
		st := AssertionsStateFor(tc.spec, tc.backend)
		if st.Mode != tc.mode || (st.On == nil) != (tc.on == nil) || (st.On != nil && *st.On != *tc.on) {
			t.Errorf("%s: got %+v", tc.name, st)
		}
	}
}

func TestDescribeAssertions(t *testing.T) {
	env := &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"K": "1", "A": "x"}}}
	cases := []struct {
		st   AssertionsState
		a    *AssertionsSpec
		want string
	}{
		{AssertionsState{}, nil, "unknown (no assertions declaration)"},
		{AssertionsState{Mode: AssertionModeEnv, On: boolp(true)}, env, "on (mode env: A=x K=1)"},
		{AssertionsState{Mode: AssertionModeAlways, On: boolp(true)}, &AssertionsSpec{Mode: AssertionModeAlways}, "on (mode always)"},
		{AssertionsState{Mode: AssertionModeNone, On: boolp(false)}, &AssertionsSpec{Mode: AssertionModeNone}, "off (mode none)"},
		{AssertionsState{Mode: AssertionModeEnv}, env, "unknown (mode env)"},
		{AssertionsState{Mode: AssertionModeTag, On: boolp(true)}, &AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "assert"}}, "on (mode tag: -tags=assert)"},
		{AssertionsState{Mode: AssertionModeFlag, On: boolp(true)}, &AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-assert"}}}, "on (mode flag: -assert)"},
	}
	for _, tc := range cases {
		if got := DescribeAssertions(tc.st, tc.a); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestAssertionLintWarnings(t *testing.T) {
	if w := AssertionLintWarnings(ExperimentSpec{}); len(w) != 1 || !strings.Contains(w[0], "no assertions declaration") {
		t.Fatalf("undeclared: %v", w)
	}
	declared := ExperimentSpec{Interface: &InterfaceSpec{Version: 1, Assertions: &AssertionsSpec{Mode: AssertionModeAlways}}}
	if w := AssertionLintWarnings(declared); len(w) != 0 {
		t.Fatalf("declared: %v", w)
	}
	noAssertions := ExperimentSpec{Interface: &InterfaceSpec{Version: 1}}
	if w := AssertionLintWarnings(noAssertions); len(w) != 1 {
		t.Fatalf("interface without assertions: %v", w)
	}
}

func TestAssertionsValidateAgainstArgv(t *testing.T) {
	cmd := func(argv ...string) CommandSpec { return CommandSpec{Argv: argv, Parser: ParserExitCode} }
	mk := func(a *AssertionsSpec) InterfaceSpec {
		return InterfaceSpec{Version: 1, Capabilities: []Capability{CapRun, CapAssertions}, Assertions: a}
	}
	tag := &AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: "assert", Off: "noassert"}}
	flag := &AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: []string{"-assert"}, Off: []string{"-noassert"}}}
	cases := []struct {
		name string
		spec InterfaceSpec
		cmd  CommandSpec
		ok   bool
	}{
		{"tag go test", mk(tag), cmd("go", "test", "./..."), true},
		{"tag non-go", mk(tag), cmd("./run.sh"), false},
		{"tag off tag", mk(tag), cmd("go", "test", "-tags=noassert", "./..."), false},
		{"flag off flag", mk(flag), cmd("./run", "-noassert"), false},
		{"flag fine", mk(flag), cmd("./run"), true},
	}
	for _, tc := range cases {
		err := tc.spec.Validate(BackendLocal, SeedModeNone, tc.cmd)
		if (err == nil) != tc.ok {
			t.Errorf("%s: ok=%v err=%v", tc.name, tc.ok, err)
		}
	}
}

// Properties that hold for every spec and argv: no mutation, idempotence, the
// on switch is visible in the output, and an off switch never survives.
func FuzzApplyAssertions(f *testing.F) {
	f.Add(uint8(1), "assert", "noassert", "go test ./... -args -x", "K=1")
	f.Add(uint8(2), "-assert", "-noassert", "bin --n=2 -- rest", "")
	f.Add(uint8(0), "", "", "go build", "A=0")
	f.Add(uint8(3), "a,b", "c", "go vet -tags a,c ./...", "K=1")
	f.Fuzz(func(t *testing.T, modeSel uint8, on, off, argvLine, envLine string) {
		argv := strings.Fields(argvLine)
		env := map[string]string{}
		for _, kv := range strings.Fields(envLine) {
			if k, v, ok := strings.Cut(kv, "="); ok {
				env[k] = v
			}
		}
		var spec *AssertionsSpec
		switch modeSel % 6 {
		case 0:
		case 1:
			spec = &AssertionsSpec{Mode: AssertionModeAlways}
		case 2:
			spec = &AssertionsSpec{Mode: AssertionModeNone}
		case 3:
			spec = &AssertionsSpec{Mode: AssertionModeEnv, Env: &AssertionEnvSpec{On: map[string]string{"MY_ASSERT": on}, Off: map[string]string{"MY_ASSERT": off}}}
		case 4:
			spec = &AssertionsSpec{Mode: AssertionModeTag, Tag: &AssertionTagSpec{On: on, Off: off}}
		case 5:
			spec = &AssertionsSpec{Mode: AssertionModeFlag, Flag: &AssertionFlagSpec{On: strings.Fields(on), Off: strings.Fields(off)}}
		}
		if spec != nil && spec.Validate() != nil {
			return // only declarations that pass validation are applied at run time
		}
		argvIn, envIn := slices.Clone(argv), maps.Clone(env)
		a1, e1, st, err := ApplyAssertions(spec, argv, env)
		if !slices.Equal(argvIn, argv) || !maps.Equal(envIn, env) {
			t.Fatal("inputs modified")
		}
		if err != nil {
			return
		}
		if (spec == nil) != (st.Mode == "") {
			t.Fatalf("mode %q for spec %v", st.Mode, spec)
		}
		if spec != nil && spec.Mode != AssertionModeNone && (st.On == nil || !*st.On) {
			t.Fatalf("mode %s must record on, got %v", spec.Mode, st.On)
		}
		// Idempotent: applying the switch twice equals applying it once.
		a2, e2, _, err := ApplyAssertions(spec, a1, e1)
		if err != nil {
			t.Fatalf("second apply failed: %v", err)
		}
		if !slices.Equal(a1, a2) || !maps.Equal(e1, e2) {
			t.Fatalf("not idempotent: %v -> %v", a1, a2)
		}
		if spec != nil && spec.Mode == AssertionModeEnv {
			if e1["MY_ASSERT"] != on {
				t.Fatalf("on env not applied: %v", e1)
			}
		}
		if spec != nil && spec.Mode == AssertionModeFlag && len(spec.Flag.On) > 0 && !containsRun(a1, spec.Flag.On) {
			t.Fatalf("on flags missing: %v", a1)
		}
	})
}
