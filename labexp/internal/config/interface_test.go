package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

const interfaceManifestYAML = `
apiVersion: labexp/v1
repo:
  slug: demo
  localPath: /home/nick/Software/demo
experiments:
  - slug: sweep
    kind: dst
    backend: local
    seedMode: range
    command:
      argv: ["sim", "-seed-base", "{{.SeedBase}}", "-n", "{{.SeedCount}}"]
      parser: exit-code
    resources: {estCpuMillis: 500, estMemoryMb: 128, maxMemoryMb: 256, timeoutSec: 60}
    interface:
      version: 1
      capabilities: [run, seeded-sweep, replay-line, pinned-seeds, artifacts-dir, assertions, config-knobs]
      assertions:
        mode: env
        env: {on: {SIM_ASSERT: "1"}, off: {SIM_ASSERT: "0"}}
      knobs:
        - {name: regions, values: ["3", "5"]}
        - {name: faultRate, range: {min: 0.0, max: 0.2, step: 0.05}}
  - slug: tagged
    kind: dst
    backend: local
    seedMode: loop
    command:
      argv: ["go", "test", "./...", "-args", "-seed", "{{.Seed}}"]
      parser: exit-code
    resources: {estCpuMillis: 500, estMemoryMb: 128, maxMemoryMb: 256, timeoutSec: 60}
    interface:
      version: 1
      capabilities: [run, assertions]
      assertions:
        mode: tag
        tag: {on: "", off: "noassert"}
  - slug: flagged
    kind: dst
    backend: local
    seedMode: loop
    command:
      argv: ["sim", "-seed", "{{.Seed}}"]
      parser: exit-code
    resources: {estCpuMillis: 500, estMemoryMb: 128, maxMemoryMb: 256, timeoutSec: 60}
    interface:
      version: 1
      capabilities: [run, assertions]
      assertions:
        mode: flag
        flag: {on: ["-assert"], off: []}
`

func TestParseInterfaceBlockRoundTrip(t *testing.T) {
	m, err := config.Parse([]byte(interfaceManifestYAML), "")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_, exps, err := m.ToDomainWithRepoID(3)
	if err != nil {
		t.Fatalf("ToDomain: %v", err)
	}
	want := &domain.InterfaceSpec{
		Version: 1,
		Capabilities: []domain.Capability{domain.CapRun, domain.CapSeededSweep, domain.CapReplayLine, domain.CapPinnedSeeds,
			domain.CapArtifactsDir, domain.CapAssertions, domain.CapConfigKnobs},
		Assertions: &domain.AssertionsSpec{
			Mode: domain.AssertionModeEnv,
			Env:  &domain.AssertionEnvSpec{On: map[string]string{"SIM_ASSERT": "1"}, Off: map[string]string{"SIM_ASSERT": "0"}},
		},
		Knobs: []domain.KnobSpec{
			{Name: "regions", Values: []string{"3", "5"}},
			{Name: "faultRate", Range: &domain.KnobRange{Min: 0, Max: 0.2, Step: 0.05}},
		},
	}
	if !reflect.DeepEqual(exps[0].Spec.Interface, want) {
		t.Fatalf("interface mismatch:\ngot:  %+v\nwant: %+v", exps[0].Spec.Interface, want)
	}
	if tag := exps[1].Spec.Interface.Assertions.Tag; tag == nil || tag.On != "" || tag.Off != "noassert" {
		t.Fatalf("tag assertions = %+v", tag)
	}
	if fl := exps[2].Spec.Interface.Assertions.Flag; fl == nil || !reflect.DeepEqual(fl.On, []string{"-assert"}) || fl.Off != nil {
		t.Fatalf("flag assertions = %+v", fl)
	}

	// spec_json carries the block.
	b, err := json.Marshal(exps[0].Spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{`"interface":{"version":1`, `"seeded-sweep"`, `"mode":"env"`, `"faultRate"`} {
		if !strings.Contains(string(b), frag) {
			t.Fatalf("spec JSON missing %s: %s", frag, b)
		}
	}
	var back domain.ExperimentSpec
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Interface, want) {
		t.Fatalf("spec JSON round-trip mismatch (%v): %+v", err, back.Interface)
	}

	// Manifest YAML/JSON re-encode round-trips.
	for _, enc := range []func(config.Manifest) ([]byte, error){config.EncodeYAML, config.EncodeJSON} {
		out, err := enc(m)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		again, err := config.Parse(out, "")
		if err != nil {
			t.Fatalf("re-parse: %v\n%s", err, out)
		}
		if !reflect.DeepEqual(m, again) {
			t.Fatalf("manifest round-trip mismatch:\n%s", out)
		}
	}
}

func TestParseInterfaceBlockRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field":      "      bogus: 1\n",
		"bad version":        "      version: 2\n",
		"unknown capability": "      capabilities: [run, teleport]\n",
		"fuzz needs parser":  "      capabilities: [run, fuzz]\n",
		"labexp env key":     "      capabilities: [run, assertions]\n      assertions: {mode: env, env: {on: {LABEXP_X: \"1\"}}}\n",
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			lines := "    interface:\n"
			if !strings.Contains(extra, "version") {
				lines += "      version: 1\n"
			}
			if !strings.Contains(extra, "capabilities") {
				lines += "      capabilities: [run]\n"
			}
			doc := minimalManifest + lines + extra
			if _, err := config.Parse([]byte(doc), ""); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v\n%s", err, doc)
			}
		})
	}
}

const minimalManifest = `apiVersion: labexp/v1
repo:
  slug: demo
  localPath: /home/nick/Software/demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: loop
    command:
      argv: ["sim", "-seed", "{{.Seed}}"]
      parser: exit-code
    resources: {estCpuMillis: 500, estMemoryMb: 128, maxMemoryMb: 256, timeoutSec: 60}
`

// TestSpecJSONWithoutInterfaceUnchanged pins the spec_json of a manifest
// without an interface block to its pre-interface byte form.
func TestSpecJSONWithoutInterfaceUnchanged(t *testing.T) {
	m, err := config.Parse([]byte(minimalManifest), "")
	if err != nil {
		t.Fatal(err)
	}
	_, exps, err := m.ToDomain()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(exps[0].Spec)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"command":{"argv":["sim","-seed","{{.Seed}}"],"parser":"exit-code"},"resources":{"est_cpu_millis":500,"est_memory_mb":128,"max_memory_mb":256,"timeout_sec":60},"continuous":{}}`
	if string(b) != want {
		t.Fatalf("spec JSON changed:\ngot:  %s\nwant: %s", b, want)
	}
}

// TestRepoManifestsStillParse keeps the checked-in manifests loadable.
func TestRepoManifestsStillParse(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "manifests", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Skip("no manifests directory")
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
		m, err := config.LoadFile(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		_, exps, err := m.ToDomain()
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, e := range exps {
			if b, _ := json.Marshal(e.Spec); e.Spec.Interface == nil && strings.Contains(string(b), `"interface"`) {
				t.Fatalf("%s/%s: interface key leaked", p, e.Slug)
			}
		}
	}
}
