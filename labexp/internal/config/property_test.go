package config_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestPropertyManifestRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(0xC020001, 0x71AB0002))

	kinds := domain.AllExperimentKinds()
	backends := domain.AllBackends()
	seedModes := domain.AllSeedModes()
	parsers := domain.AllParserKinds()

	for iter := range 200 {
		m := genValidManifest(rng, iter, kinds, backends, seedModes, parsers)

		if err := m.Validate(); err != nil {
			t.Fatalf("iter %d: generated manifest failed Validate(): %v\n%+v", iter, err, m)
		}

		// YAML round-trip.
		yamlBytes, err := config.EncodeYAML(m)
		if err != nil {
			t.Fatalf("iter %d: EncodeYAML failed: %v", iter, err)
		}
		gotYAML, err := config.Parse(yamlBytes, config.FormatYAML)
		if err != nil {
			t.Fatalf("iter %d: Parse YAML failed: %v\n%s", iter, err, yamlBytes)
		}
		if !reflect.DeepEqual(m, gotYAML) {
			t.Fatalf("iter %d: YAML round-trip mismatch\ngot:  %#v\nwant: %#v", iter, gotYAML, m)
		}

		// JSON round-trip.
		jsonBytes, err := config.EncodeJSON(m)
		if err != nil {
			t.Fatalf("iter %d: EncodeJSON failed: %v", iter, err)
		}
		gotJSON, err := config.Parse(jsonBytes, config.FormatJSON)
		if err != nil {
			t.Fatalf("iter %d: Parse JSON failed: %v\n%s", iter, err, jsonBytes)
		}
		if !reflect.DeepEqual(m, gotJSON) {
			t.Fatalf("iter %d: JSON round-trip mismatch\ngot:  %#v\nwant: %#v", iter, gotJSON, m)
		}

		// Auto-detect format round-trip for both JSON and YAML.
		gotAutoJSON, err := config.Parse(jsonBytes, "")
		if err != nil {
			t.Fatalf("iter %d: auto-detect JSON failed: %v", iter, err)
		}
		if !reflect.DeepEqual(m, gotAutoJSON) {
			t.Fatalf("iter %d: auto-detect JSON mismatch", iter)
		}
		gotAutoYAML, err := config.Parse(yamlBytes, "")
		if err != nil {
			t.Fatalf("iter %d: auto-detect YAML failed: %v", iter, err)
		}
		if !reflect.DeepEqual(m, gotAutoYAML) {
			t.Fatalf("iter %d: auto-detect YAML mismatch", iter)
		}

		// Domain conversion invariants.
		repo, exps, err := gotYAML.ToDomainWithRepoID(int64(iter + 1))
		if err != nil {
			t.Fatalf("iter %d: ToDomainWithRepoID failed: %v", iter, err)
		}
		if err := repo.Validate(); err != nil {
			t.Fatalf("iter %d: repo.Validate failed: %v", iter, err)
		}
		if len(exps) != len(m.Experiments) {
			t.Fatalf("iter %d: len(exps)=%d != %d", iter, len(exps), len(m.Experiments))
		}
		for _, exp := range exps {
			if err := exp.Validate(); err != nil {
				t.Fatalf("iter %d: exp %q Validate failed: %v", iter, exp.Slug, err)
			}
		}
	}
}

func genValidManifest(
	rng *rand.Rand,
	iter int,
	kinds []domain.ExperimentKind,
	backends []domain.Backend,
	seedModes []domain.SeedMode,
	parsers []domain.ParserKind,
) config.Manifest {
	m := config.Manifest{
		APIVersion: config.APIVersionV1,
		Repo: config.RepoInput{
			Slug:       genSlug(rng, fmt.Sprintf("repo-%d", iter)),
			GitURL:     maybeString(rng, "https://github.com/nickstrad/demo"),
			DefaultRef: maybeString(rng, "main"),
		},
	}
	// V9: exactly one of an artifact or a checkout (generated local items need one).
	if rng.IntN(2) == 0 {
		m.Repo.LocalPath = "/home/nick/Software/demo"
	} else {
		m.Repo.Artifact = "demo-artifact"
		m.Repo.ArtifactStore = maybeString(rng, "/home/nick/.local/share/labext")
	}

	nExps := 1 + rng.IntN(4)
	m.Experiments = make([]config.ExperimentInput, 0, nExps)
	for i := range nExps {
		kind := kinds[rng.IntN(len(kinds))]
		backend := backends[rng.IntN(len(backends))]
		seedMode := seedModes[rng.IntN(len(seedModes))]

		minChunk := 0
		defChunk := 0
		maxChunk := 0
		if rng.IntN(2) == 0 {
			minChunk = 1 + rng.IntN(5)
			defChunk = minChunk + rng.IntN(20)
			maxChunk = defChunk + rng.IntN(100)
		}

		estMem := 64 + rng.IntN(1024)
		maxMem := estMem + rng.IntN(1024)

		exp := config.ExperimentInput{
			Slug:              genSlug(rng, fmt.Sprintf("exp-%d-%d", iter, i)),
			Kind:              string(kind),
			Backend:           string(backend),
			SeedMode:          string(seedMode),
			DefaultChunkSize:  defChunk,
			MinChunkSize:      minChunk,
			MaxChunkSize:      maxChunk,
			TargetDurationSec: rng.IntN(600),
			Resources: config.ResourceInput{
				EstCPUMillis: 100 + rng.IntN(4000),
				EstMemoryMB:  estMem,
				MaxMemoryMB:  maxMem,
				TimeoutSec:   10 + rng.IntN(3600),
				Exclusive:    rng.IntN(4) == 0,
			},
		}

		if rng.IntN(2) == 0 {
			b := rng.IntN(2) == 0
			exp.Enabled = &b
		}
		if rng.IntN(2) == 0 {
			p := rng.IntN(domain.MaxPriority + 1)
			exp.Priority = &p
		}
		if rng.IntN(2) == 0 {
			exp.Continuous = config.ContinuousInput{
				Enabled:     rng.IntN(2) == 0,
				Priority:    rng.IntN(domain.MaxPriority + 1),
				TargetSeeds: int64(rng.IntN(100000)),
			}
		}

		if backend == domain.BackendK8sScenario {
			exp.Scenario = genValidScenario(rng, seedMode)
		} else {
			exp.Command = genValidCommand(rng, backend, seedMode, parsers)
		}

		m.Experiments = append(m.Experiments, exp)
	}
	return m
}

func genValidCommand(rng *rand.Rand, backend domain.Backend, seedMode domain.SeedMode, parsers []domain.ParserKind) *config.CommandInput {
	argv := []string{"harness", "--out={{.ArtifactDir}}"}
	switch seedMode {
	case domain.SeedModeLoop:
		argv = append(argv, "--seed={{.Seed}}")
	case domain.SeedModeRange:
		argv = append(argv, "--base={{.SeedBase}}", "--count={{.SeedCount}}")
	case domain.SeedModeDuration:
		argv = append(argv, "--duration={{.Duration}}")
	}
	if rng.IntN(2) == 0 {
		argv = append(argv, "--wd={{.WorkDir}}")
	}

	var env map[string]string
	if rng.IntN(2) == 0 {
		env = map[string]string{
			"GOMAXPROCS": "1",
			"ARTIFACTS":  "{{.ArtifactDir}}/sub",
		}
	}

	var exportPaths []string
	if rng.IntN(2) == 0 {
		exportPaths = []string{"testdata/fuzz", "artifacts/out"}
	}

	img := ""
	if backend == domain.BackendK8s {
		img = "ghcr.io/nickstrad/runner@sha256:0123456789abcdef"
	}

	return &config.CommandInput{
		Argv:              argv,
		Env:               env,
		WorkDir:           maybeString(rng, "{{.WorkDir}}"),
		Parser:            string(parsers[rng.IntN(len(parsers))]),
		WritableWorkspace: rng.IntN(2) == 0,
		ExportPaths:       exportPaths,
		Image:             img,
	}
}

func genValidScenario(rng *rand.Rand, seedMode domain.SeedMode) *config.ScenarioInput {
	driverArg := "--seed={{.Seed}}"
	if seedMode == domain.SeedModeDuration && rng.IntN(2) == 0 {
		driverArg = "--duration={{.Duration}}"
	}

	sc := &config.ScenarioInput{
		Namespace: fmt.Sprintf("exp-ns-%d", rng.IntN(1000)),
		Setup: config.ScenarioSetupInput{
			KustomizeRef:        "/home/nick/Software/lab-tools/apps/demo/soak",
			WaitReadyTimeoutSec: 30 + rng.IntN(300),
		},
		Drivers: []config.ScenarioDriverInput{
			{
				Name:  "loadgen",
				Image: "ghcr.io/nickstrad/loadgen@sha256:abcdef",
				Argv:  []string{"loadgen", driverArg, "--out={{.ArtifactDir}}"},
			},
			{
				Name:  "canary",
				Image: "ghcr.io/nickstrad/canary@sha256:123456",
				Argv:  []string{"canary", "--interval=5s"},
			},
		},
		Teardown: []string{"", domain.TeardownAlways, domain.TeardownOnSuccess, domain.TeardownNever}[rng.IntN(4)],
	}

	if rng.IntN(2) == 0 {
		rep := rng.IntN(4)
		sc.Faults = []config.ScenarioFaultInput{
			{At: "5m", Action: domain.FaultK8sPodDelete, Selector: "app=sut"},
			{At: "10m", Action: domain.FaultK8sNetpolIsolate, Selector: "app=sut", Duration: "2m"},
			{At: "15m", Action: domain.FaultK8sScale, Selector: "app=sut", Replicas: &rep},
		}
	}
	if rng.IntN(2) == 0 {
		sc.Assertions = []config.ScenarioAssertionInput{
			{Name: "canary-ok", Type: domain.AssertionDriverExitZero, Driver: "canary"},
			{Name: "mem-bound", Type: domain.AssertionPromQL, Query: `up{namespace="exp"} == 1`},
		}
	}
	return sc
}

func genSlug(rng *rand.Rand, prefix string) string {
	const tailChars = "abcdefghijklmnopqrstuvwxyz0123456789._-"
	var b strings.Builder
	b.WriteString(prefix)
	n := rng.IntN(8)
	for range n {
		b.WriteByte(tailChars[rng.IntN(len(tailChars))])
	}
	s := b.String()
	if len(s) > domain.MaxSlugLen {
		s = s[:domain.MaxSlugLen]
	}
	return s
}

func maybeString(rng *rand.Rand, val string) string {
	if rng.IntN(2) == 0 {
		return val
	}
	return ""
}

func TestPropertyTemplateSafety(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x7E11B001, 0x99887766))
	vars := config.TemplateVars{
		Seed:        1,
		SeedBase:    1,
		SeedCount:   10,
		Duration:    "1m",
		ArtifactDir: "/tmp/a",
		WorkDir:     "/tmp/w",
	}

	badPayloads := []string{
		"{{.Unknown}}",
		"{{.Env}}",
		"{{ .Seed }}",
		"{{.Seed }}",
		"{{ .Seed}}",
		"{{.Seed | printf \"%v\"}}",
		"{{if .Seed}}yes{{end}}",
		"{{range .Seed}}x{{end}}",
		"{{call .Seed}}",
		"{{printf \"hi\"}}",
		"{{define \"x\"}}{{end}}",
		"{{template \"x\"}}",
		"{{- .Seed -}}",
		"{{.Seed",
		"prefix{{.Seed",
		".Seed}}",
		"suffix}}",
		"{{{{.Seed}}}}",
		"{{.Seed}}}}",
		"{{.Seed{{.WorkDir}}}}",
		"{{}}",
		"{{.}}",
		"{{.seed}}",
		"{{.SEED}}",
		"{{.SeedBase.Sub}}",
		"{{/* comment */}}",
		"{{\x00}}",
	}

	for iter := range 500 {
		var bad string
		switch iter % 5 {
		case 0:
			bad = badPayloads[rng.IntN(len(badPayloads))]
		case 1:
			// Random prefix + known bad + random suffix (without double braces).
			bad = randSafeChunk(rng) + badPayloads[rng.IntN(len(badPayloads))] + randSafeChunk(rng)
		case 2:
			// Valid placeholder followed by unclosed or unmatched delimiter.
			bad = "{{.Seed}}" + randSafeChunk(rng) + []string{"{{", "}}", "{{.Nope}}"}[rng.IntN(3)] + randSafeChunk(rng)
		case 3:
			// Random unknown identifier inside {{.<ident>}}.
			bad = fmt.Sprintf("{{.%s%d}}", randLetters(rng, 3+rng.IntN(8)), rng.IntN(100))
		case 4:
			// Pipeline or function call injection.
			bad = fmt.Sprintf("{{.Seed | %s}}", randLetters(rng, 2+rng.IntN(6)))
		}

		if _, err := config.ExtractPlaceholders(bad); !errors.Is(err, config.ErrInvalidTemplate) || !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("iter %d: ExtractPlaceholders(%q) err = %v, want ErrInvalidTemplate & ErrInvalid", iter, bad, err)
		}
		if _, err := config.RenderString(bad, vars); !errors.Is(err, config.ErrInvalidTemplate) {
			t.Fatalf("iter %d: RenderString(%q) err = %v, want ErrInvalidTemplate", iter, bad, err)
		}
		if _, err := config.RenderArgv([]string{"cmd", bad}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
			t.Fatalf("iter %d: RenderArgv(%q) err = %v, want ErrInvalidTemplate", iter, bad, err)
		}
		if _, err := config.RenderEnv(map[string]string{"K": bad}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
			t.Fatalf("iter %d: RenderEnv(%q) err = %v, want ErrInvalidTemplate", iter, bad, err)
		}

		spec := domain.ExperimentSpec{
			Command: domain.CommandSpec{
				Argv:   []string{"cmd", bad},
				Parser: domain.ParserExitCode,
			},
			Resources: domain.ResourceSpec{
				EstCPUMillis: 100,
				EstMemoryMB:  64,
				MaxMemoryMB:  128,
				TimeoutSec:   60,
			},
		}
		if err := config.ValidateTemplates(spec, domain.SeedModeLoop); !errors.Is(err, config.ErrInvalidTemplate) {
			t.Fatalf("iter %d: ValidateTemplates(%q) err = %v, want ErrInvalidTemplate", iter, bad, err)
		}
	}
}

func randSafeChunk(rng *rand.Rand) string {
	const alpha = "abcdefghijklmnopqrstuvwxyz0123456789-_=/.,: "
	n := rng.IntN(12)
	b := make([]byte, n)
	for i := range n {
		b[i] = alpha[rng.IntN(len(alpha))]
	}
	return string(b)
}

func randLetters(rng *rand.Rand, n int) string {
	const alpha = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	b := make([]byte, n)
	for i := range n {
		b[i] = alpha[rng.IntN(len(alpha))]
	}
	return string(b)
}
