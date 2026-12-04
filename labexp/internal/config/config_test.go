package config_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

const planSection5YAML = `
apiVersion: labexp/v1
repo:
  slug: object-store
  gitUrl: https://github.com/nickstrad/object-store
  localPath: /home/nick/Software/object-store
  defaultRef: main

experiments:
  - slug: dst-e1-put-get
    kind: dst
    backend: local
    seedMode: range
    defaultChunkSize: 10
    minChunkSize: 1
    maxChunkSize: 200
    targetDurationSec: 240
    command:
      argv:
        - go
        - test
        - ./test/e2e
        - -run
        - ^TestE1MultiRegionPutGetS$
        - -count=1
        - -p
        - "1"
        - -parallel
        - "1"
        - -timeout
        - 15m
        - -json
      env:
        E2E_FULL_SEEDS: "1"
        DST_SEED_BASE: "{{.SeedBase}}"
        DST_SEEDS: "{{.SeedCount}}"
        DST_ARTIFACTS: "{{.ArtifactDir}}/eventlogs"
        GOMAXPROCS: "1"
      parser: go-test-json
    resources:
      estCpuMillis: 1000
      estMemoryMb: 512
      maxMemoryMb: 1536
      timeoutSec: 900
      exclusive: false
    continuous:
      enabled: true
      priority: 50
      targetSeeds: 50000

  - slug: objsim-toy-chaos
    kind: dst
    backend: local
    seedMode: loop
    defaultChunkSize: 25
    command:
      argv: ["objsim", "-scenario", "toy-chaos-100", "-seed", "{{.Seed}}"]
      parser: exit-code
    resources:
      estCpuMillis: 500
      estMemoryMb: 128
      maxMemoryMb: 512
      timeoutSec: 300

  - slug: prop-erasure-roundtrip
    kind: property
    backend: local
    seedMode: loop
    defaultChunkSize: 5
    command:
      argv:
        - go
        - test
        - ./internal/erasure
        - -run
        - ^TestPropRoundTrip$
        - -rapid.checks=1000
        - -rapid.seed={{.Seed}}
        - -count=1
        - -p
        - "1"
        - -json
      env:
        GOMAXPROCS: "1"
      parser: go-test-json
    resources:
      estCpuMillis: 1000
      estMemoryMb: 384
      maxMemoryMb: 1024
      timeoutSec: 600

  - slug: fuzz-erasure-gf256
    kind: fuzz
    backend: local
    seedMode: duration
    command:
      argv:
        - go
        - test
        - ./internal/erasure
        - -run
        - ^$
        - -fuzz
        - ^FuzzGF256$
        - -fuzztime={{.Duration}}
        - -fuzzminimizetime=5s
        - -parallel=1
        - -p
        - "1"
      env:
        GOMAXPROCS: "1"
      writableWorkspace: true
      exportPaths: ["internal/erasure/testdata/fuzz"]
      parser: go-fuzz
    resources:
      estCpuMillis: 1000
      estMemoryMb: 768
      maxMemoryMb: 1536
      timeoutSec: 600

  - slug: release-it-soak-pod-kill
    kind: release-it
    backend: k8s-scenario
    seedMode: duration
    resources:
      estCpuMillis: 2000
      estMemoryMb: 3072
      maxMemoryMb: 3072
      timeoutSec: 28800
      exclusive: true
    scenario:
      namespace: exp-object-store-soak
      setup:
        kustomizeRef: /home/nick/Software/lab-tools/apps/object-store/soak
        waitReadyTimeoutSec: 180
      drivers:
        - name: loadgen
          image: ghcr.io/nickstrad/object-store-load@sha256:abcdef0123456789
          argv: ["objload", "--duration=6h", "--rate=20", "--seed={{.Seed}}"]
        - name: canary
          image: ghcr.io/nickstrad/object-store-canary@sha256:0123456789abcdef
          argv: ["objcanary", "--interval=10s", "--ledger=/results/canary.db"]
      faults:
        - at: "30m"
          action: k8s-pod-delete
          selector: "app=objnode,region=b"
        - at: "2h"
          action: k8s-netpol-isolate
          selector: "app=objnode,region=c"
          duration: "5m"
        - at: "4h"
          action: k8s-pod-delete
          selector: "app=objnode,region=a"
      assertions:
        - name: canary-zero-corruption
          type: driver-exit-zero
          driver: canary
        - name: no-unbounded-memory-growth
          type: promql
          query: 'deriv(container_memory_working_set_bytes{namespace="exp-object-store-soak"}[2h]) < 1048576'
        - name: recovery-latency-slo
          type: promql
          query: 'max_over_time(labexp_canary_errors_total{experiment="release-it-soak-pod-kill"}[6h]) == 0'
      teardown: on-success
`

func TestParsePlanSection5ManifestAndToDomain(t *testing.T) {
	m, err := config.Parse([]byte(planSection5YAML), "")
	if err != nil {
		t.Fatalf("Parse plan Section 5 YAML failed: %v", err)
	}
	if m.APIVersion != config.APIVersionV1 {
		t.Fatalf("APIVersion = %q, want %q", m.APIVersion, config.APIVersionV1)
	}
	if len(m.Experiments) != 5 {
		t.Fatalf("len(Experiments) = %d, want 5", len(m.Experiments))
	}

	repo, exps, err := m.ToDomain()
	if err != nil {
		t.Fatalf("ToDomain failed: %v", err)
	}
	if repo.ID != 0 || repo.Slug.String() != "object-store" || repo.DefaultRef != "main" {
		t.Fatalf("unexpected repo: %+v", repo)
	}
	if len(exps) != 5 {
		t.Fatalf("len(exps) = %d, want 5", len(exps))
	}

	// Verify DST range experiment mapping.
	dst := exps[0]
	if dst.Slug.String() != "dst-e1-put-get" || dst.Kind != domain.KindDST || dst.Backend != domain.BackendLocal || dst.SeedMode != domain.SeedModeRange {
		t.Fatalf("unexpected dst exp: %+v", dst)
	}
	if dst.SeedTarget != 50000 || dst.SeedCursor != 1 || dst.Priority != 50 || !dst.Enabled || dst.Exclusive {
		t.Fatalf("unexpected dst scheduling fields: %+v", dst)
	}
	if dst.Spec.DefaultChunkSize != 10 || dst.Spec.MinChunkSize != 1 || dst.Spec.MaxChunkSize != 200 || dst.Spec.TargetDurationSec != 240 {
		t.Fatalf("unexpected dst chunk settings: %+v", dst.Spec)
	}

	// Verify fuzz writableWorkspace + exportPaths.
	fuzz := exps[3]
	if !fuzz.Spec.Command.WritableWorkspace || len(fuzz.Spec.Command.ExportPaths) != 1 || fuzz.Spec.Command.ExportPaths[0] != "internal/erasure/testdata/fuzz" {
		t.Fatalf("unexpected fuzz command: %+v", fuzz.Spec.Command)
	}

	// Verify Release-It! scenario mapping.
	soak := exps[4]
	if !soak.Exclusive || soak.Backend != domain.BackendK8sScenario || soak.Spec.Scenario == nil {
		t.Fatalf("unexpected soak exp: %+v", soak)
	}
	if soak.Spec.Scenario.Namespace != "exp-object-store-soak" || len(soak.Spec.Scenario.Drivers) != 2 || len(soak.Spec.Scenario.Faults) != 3 || len(soak.Spec.Scenario.Assertions) != 3 {
		t.Fatalf("unexpected soak scenario: %+v", soak.Spec.Scenario)
	}

	// Verify ToDomainWithRepoID produces fully validated domain.Experiment values.
	repo2, exps2, err := m.ToDomainWithRepoID(7)
	if err != nil {
		t.Fatalf("ToDomainWithRepoID failed: %v", err)
	}
	if repo2.ID != 7 {
		t.Fatalf("repo2.ID = %d, want 7", repo2.ID)
	}
	for _, exp := range exps2 {
		if exp.RepoID != 7 {
			t.Fatalf("exp %q RepoID = %d, want 7", exp.Slug, exp.RepoID)
		}
		if err := exp.Validate(); err != nil {
			t.Fatalf("exp %q Validate() failed: %v", exp.Slug, err)
		}
	}

	// Verify YAML and JSON encode/decode round-trip.
	jsonBytes, err := config.EncodeJSON(m)
	if err != nil {
		t.Fatalf("EncodeJSON failed: %v", err)
	}
	fromJSON, err := config.Parse(jsonBytes, "")
	if err != nil {
		t.Fatalf("Parse auto-detected JSON failed: %v", err)
	}
	if !reflect.DeepEqual(m, fromJSON) {
		t.Fatalf("JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", fromJSON, m)
	}

	yamlBytes, err := config.EncodeYAML(m)
	if err != nil {
		t.Fatalf("EncodeYAML failed: %v", err)
	}
	fromYAML, err := config.Parse(yamlBytes, config.FormatYAML)
	if err != nil {
		t.Fatalf("Parse YAML failed: %v", err)
	}
	if !reflect.DeepEqual(m, fromYAML) {
		t.Fatalf("YAML round-trip mismatch:\ngot:  %+v\nwant: %+v", fromYAML, m)
	}
}

func TestLoadFileYAMLAndJSONAndOversized(t *testing.T) {
	dir := t.TempDir()

	yamlPath := filepath.Join(dir, "manifest.yaml")
	if err := os.WriteFile(yamlPath, []byte(planSection5YAML), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadFile(yamlPath)
	if err != nil {
		t.Fatalf("LoadFile YAML failed: %v", err)
	}

	jsonBytes, err := config.EncodeJSON(m)
	if err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(jsonPath, jsonBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	m2, err := config.LoadFile(jsonPath)
	if err != nil {
		t.Fatalf("LoadFile JSON failed: %v", err)
	}
	if !reflect.DeepEqual(m, m2) {
		t.Fatalf("YAML vs JSON LoadFile mismatch")
	}

	// Oversized file > 1 MiB.
	bigPath := filepath.Join(dir, "big.yaml")
	big := bytes.Repeat([]byte("a"), config.MaxManifestBytes+1)
	if err := os.WriteFile(bigPath, big, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = config.LoadFile(bigPath)
	if !errors.Is(err, config.ErrManifestTooLarge) {
		t.Fatalf("oversized LoadFile err = %v, want ErrManifestTooLarge", err)
	}

	// Missing file.
	if _, err := config.LoadFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestParseRejectsUnknownFieldsAndBadInputs(t *testing.T) {
	cases := []struct {
		name    string
		format  string
		input   string
		wantErr error
	}{
		{
			name:    "empty",
			input:   "   \n\t ",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "yaml unknown field",
			format:  "yaml",
			input:   "apiVersion: labexp/v1\nunknownTop: 1\nrepo:\n  slug: r\nexperiments: []\n",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "json unknown field",
			format:  "json",
			input:   `{"apiVersion":"labexp/v1","extra":true,"repo":{"slug":"r"},"experiments":[]}`,
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "json trailing garbage",
			format:  "json",
			input:   `{"apiVersion":"labexp/v1","repo":{"slug":"r"},"experiments":[{"slug":"e","kind":"dst","backend":"local","seedMode":"none","command":{"argv":["true"],"parser":"exit-code"},"resources":{"estCpuMillis":100,"estMemoryMb":64,"maxMemoryMb":128,"timeoutSec":60}}]} {"extra":1}`,
			wantErr: domain.ErrInvalid,
		},
		{
			name:   "yaml multi document",
			format: "yaml",
			input: `apiVersion: labexp/v1
repo:
  slug: r
experiments:
  - slug: e
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["true"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 60
---
apiVersion: labexp/v1
`,
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "wrong apiVersion",
			format:  "yaml",
			input:   "apiVersion: labexp/v2\nrepo:\n  slug: r\nexperiments:\n  - slug: e\n    kind: dst\n    backend: local\n    seedMode: none\n    command:\n      argv: [\"true\"]\n      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 60\n",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "duplicate experiment slug",
			format:  "yaml",
			input:   "apiVersion: labexp/v1\nrepo:\n  slug: r\nexperiments:\n  - slug: dup\n    kind: dst\n    backend: local\n    seedMode: none\n    command:\n      argv: [\"true\"]\n      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 60\n  - slug: dup\n    kind: dst\n    backend: local\n    seedMode: none\n    command:\n      argv: [\"true\"]\n      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 60\n",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "unsupported format",
			format:  "toml",
			input:   "apiVersion = 'labexp/v1'",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "invalid utf8",
			format:  "yaml",
			input:   "apiVersion: labexp/v1\xff",
			wantErr: domain.ErrInvalid,
		},
		{
			name:    "oversized byte slice",
			format:  "yaml",
			input:   strings.Repeat("x", config.MaxManifestBytes+1),
			wantErr: config.ErrManifestTooLarge,
		},
		{
			name:    "disallowed template in manifest",
			format:  "yaml",
			input:   "apiVersion: labexp/v1\nrepo:\n  slug: r\nexperiments:\n  - slug: bad-tpl\n    kind: dst\n    backend: local\n    seedMode: range\n    command:\n      argv: [\"run\", \"--seed={{.Seed}}\"]\n      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 60\n",
			wantErr: config.ErrInvalidTemplate,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Parse([]byte(tc.input), tc.format)
			if err == nil {
				t.Fatalf("expected error wrapping %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
		})
	}
}

func TestToDomainDeepCopyIsolationAndDefaults(t *testing.T) {
	disabled := false
	prio := 80
	m := config.Manifest{
		APIVersion: config.APIVersionV1,
		Repo: config.RepoInput{
			Slug:      "demo",
			LocalPath: "/home/nick/Software/demo",
		},
		Experiments: []config.ExperimentInput{
			{
				Slug:     "e1",
				Kind:     "script",
				Backend:  "local",
				SeedMode: "none",
				Enabled:  &disabled,
				Priority: &prio,
				Command: &config.CommandInput{
					Argv:        []string{"echo", "{{.WorkDir}}"},
					Env:         map[string]string{"OUT": "{{.ArtifactDir}}"},
					ExportPaths: []string{"out/data"},
					Parser:      "exit-code",
				},
				Resources: config.ResourceInput{
					EstCPUMillis: 100,
					EstMemoryMB:  64,
					MaxMemoryMB:  128,
					TimeoutSec:   60,
				},
			},
		},
	}

	repo, exps, err := m.ToDomain()
	if err != nil {
		t.Fatalf("ToDomain failed: %v", err)
	}
	if repo.DefaultRef != config.DefaultGitRef {
		t.Fatalf("DefaultRef = %q, want %q", repo.DefaultRef, config.DefaultGitRef)
	}
	if exps[0].Enabled != false || exps[0].Priority != 80 {
		t.Fatalf("unexpected enabled/priority: %+v", exps[0])
	}

	// Mutate manifest slices/maps and verify domain experiment is unaffected.
	m.Experiments[0].Command.Argv[0] = "mutated"
	m.Experiments[0].Command.Env["OUT"] = "mutated"
	m.Experiments[0].Command.ExportPaths[0] = "mutated"

	if exps[0].Spec.Command.Argv[0] != "echo" || exps[0].Spec.Command.Env["OUT"] != "{{.ArtifactDir}}" || exps[0].Spec.Command.ExportPaths[0] != "out/data" {
		t.Fatalf("domain experiment was mutated through manifest aliasing: %+v", exps[0].Spec.Command)
	}

	if _, _, err := m.ToDomainWithRepoID(0); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("ToDomainWithRepoID(0) err = %v, want ErrInvalid", err)
	}
}

func TestTemplateValidationMatrix(t *testing.T) {
	baseSpec := func(arg string) domain.ExperimentSpec {
		return domain.ExperimentSpec{
			Command: domain.CommandSpec{
				Argv:   []string{"tool", arg},
				Parser: domain.ParserExitCode,
			},
			Resources: domain.ResourceSpec{
				EstCPUMillis: 100,
				EstMemoryMB:  64,
				MaxMemoryMB:  128,
				TimeoutSec:   60,
			},
		}
	}

	validCases := []struct {
		mode domain.SeedMode
		arg  string
	}{
		{domain.SeedModeNone, "--out={{.ArtifactDir}}"},
		{domain.SeedModeNone, "--wd={{.WorkDir}}"},
		{domain.SeedModeNone, `^[a-z]{1,3}$`},
		{domain.SeedModeLoop, "--seed={{.Seed}}"},
		{domain.SeedModeLoop, "--base={{.SeedBase}} --n={{.SeedCount}}"},
		{domain.SeedModeLoop, `{"seed":{{.Seed}}}`},
		{domain.SeedModeRange, "--base={{.SeedBase}} --count={{.SeedCount}}"},
		{domain.SeedModeDuration, "-fuzztime={{.Duration}}"},
	}
	for _, tc := range validCases {
		if err := config.ValidateTemplates(baseSpec(tc.arg), tc.mode); err != nil {
			t.Errorf("ValidateTemplates(%q, %s) unexpected error: %v", tc.arg, tc.mode, err)
		}
	}

	invalidCases := []struct {
		mode domain.SeedMode
		arg  string
	}{
		{domain.SeedModeNone, "{{.Seed}}"},
		{domain.SeedModeNone, "{{.Duration}}"},
		{domain.SeedModeRange, "{{.Seed}}"},
		{domain.SeedModeRange, "{{.Duration}}"},
		{domain.SeedModeLoop, "{{.Duration}}"},
		{domain.SeedModeDuration, "{{.Seed}}"},
		{domain.SeedModeDuration, "{{.SeedBase}}"},
		{domain.SeedModeLoop, "{{.Unknown}}"},
		{domain.SeedModeLoop, "{{ .Seed }}"},
		{domain.SeedModeLoop, "{{.Seed | printf}}"},
		{domain.SeedModeLoop, "{{if .Seed}}1{{end}}"},
		{domain.SeedModeLoop, "{{printf \"%d\" .Seed}}"},
		{domain.SeedModeLoop, "{{.Seed"},
		{domain.SeedModeLoop, ".Seed}}"},
		{domain.SeedModeLoop, "{{{{.Seed}}}}"},
		{domain.SeedModeLoop, "{{.Seed}}}}"},
		{domain.SeedModeLoop, "{{}}"},
		{domain.SeedModeLoop, "{{.}}"},
		{domain.SeedModeLoop, "{{- .Seed -}}"},
	}
	for _, tc := range invalidCases {
		err := config.ValidateTemplates(baseSpec(tc.arg), tc.mode)
		if !errors.Is(err, config.ErrInvalidTemplate) {
			t.Errorf("ValidateTemplates(%q, %s) err = %v, want ErrInvalidTemplate", tc.arg, tc.mode, err)
		}
	}
}

func TestRenderArgvAndEnv(t *testing.T) {
	vars := config.TemplateVars{
		Seed:        42,
		SeedBase:    100,
		SeedCount:   25,
		Duration:    "5m",
		ArtifactDir: "/tmp/artifacts/{{.Seed}}", // must NOT be re-expanded!
		WorkDir:     "/tmp/work",
	}

	argvIn := []string{"cmd", "--seed={{.Seed}}", "--base={{.SeedBase}}", "--n={{.SeedCount}}", "--dur={{.Duration}}", "--art={{.ArtifactDir}}", "--wd={{.WorkDir}}"}
	argvOut, err := config.RenderArgv(argvIn, vars)
	if err != nil {
		t.Fatalf("RenderArgv failed: %v", err)
	}
	wantArgv := []string{"cmd", "--seed=42", "--base=100", "--n=25", "--dur=5m", "--art=/tmp/artifacts/{{.Seed}}", "--wd=/tmp/work"}
	if !reflect.DeepEqual(argvOut, wantArgv) {
		t.Fatalf("RenderArgv = %#v, want %#v", argvOut, wantArgv)
	}
	// Ensure input slice was not mutated.
	if argvIn[1] != "--seed={{.Seed}}" {
		t.Fatal("RenderArgv mutated input slice")
	}

	envIn := map[string]string{
		"SEED":     "{{.Seed}}",
		"OUT_DIR":  "{{.ArtifactDir}}/sub",
		"WORK_DIR": "{{.WorkDir}}",
	}
	envOut, err := config.RenderEnv(envIn, vars)
	if err != nil {
		t.Fatalf("RenderEnv failed: %v", err)
	}
	if envOut["SEED"] != "42" || envOut["OUT_DIR"] != "/tmp/artifacts/{{.Seed}}/sub" || envOut["WORK_DIR"] != "/tmp/work" {
		t.Fatalf("unexpected RenderEnv output: %#v", envOut)
	}

	// Missing required variables must error.
	if _, err := config.RenderString("{{.Seed}}", config.TemplateVars{}); !errors.Is(err, config.ErrInvalidTemplate) {
		t.Fatalf("expected ErrInvalidTemplate when Seed=0, got %v", err)
	}
	if _, err := config.RenderString("{{.Duration}}", config.TemplateVars{}); !errors.Is(err, config.ErrInvalidTemplate) {
		t.Fatalf("expected ErrInvalidTemplate when Duration empty, got %v", err)
	}
	if _, err := config.RenderEnv(map[string]string{"BAD_{{.Seed}}": "1"}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
		t.Fatalf("expected ErrInvalidTemplate for template in env key, got %v", err)
	}
}

const rotationManifestYAML = `
apiVersion: labexp/v1
repo: {slug: toy, localPath: /tmp/toy}
experiments:
  - slug: seedless
    kind: script
    backend: local
    seedMode: none
    command: {argv: ["true"], parser: exit-code}
    resources: {estCpuMillis: 100, estMemoryMb: 64, maxMemoryMb: 128, timeoutSec: 60}
    rotation: {enabled: true, weight: 2, perCommit: true, minIntervalSec: 30}
`

func TestRotationManifestParsesAndRejectsInvalid(t *testing.T) {
	m, err := config.Parse([]byte(rotationManifestYAML), "yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, exps, err := m.ToDomain()
	if err != nil {
		t.Fatal(err)
	}
	r := exps[0].Spec.Rotation
	if r == nil || !r.Enabled || r.Weight != 2 || !r.PerCommit || r.MinIntervalSec != 30 {
		t.Fatalf("rotation = %+v", r)
	}
	for name, mutate := range map[string]func(string) string{
		"perCommit on seeded": func(s string) string { return strings.Replace(s, "seedMode: none", "seedMode: range", 1) },
		"both enabled":        func(s string) string { return s + "    continuous: {enabled: true}\n" },
		"weight 11":           func(s string) string { return strings.Replace(s, "weight: 2", "weight: 11", 1) },
		"unknown field":       func(s string) string { return strings.Replace(s, "weight: 2", "weigth: 2", 1) },
	} {
		bad, err := config.Parse([]byte(mutate(rotationManifestYAML)), "yaml")
		if err == nil {
			_, _, err = bad.ToDomain()
		}
		if err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	// A manifest without rotation leaves the spec unchanged (nil block).
	plain := strings.Replace(rotationManifestYAML, "    rotation: {enabled: true, weight: 2, perCommit: true, minIntervalSec: 30}\n", "", 1)
	pm, err := config.Parse([]byte(plain), "yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, pe, err := pm.ToDomain()
	if err != nil || pe[0].Spec.Rotation != nil {
		t.Fatalf("plain spec rotation = %v err=%v", pe[0].Spec.Rotation, err)
	}
}
