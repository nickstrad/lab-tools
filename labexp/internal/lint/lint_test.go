package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const artifactYAML = `apiVersion: labext/v1
kind: ArtifactDefinition
contract: 1
name: toy
form: source
source: {repo: "https://example.invalid/toy.git", ref: main}
entrypoints:
  - name: sweep
    argv: ["go", "test", "./sim", "-run=^TestSim$", "-count=1", "-timeout=10m", "-json"]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed:
      mode: range
      base: {env: SIM_BASE}
      count: {env: SIM_COUNT}
      single: {flag: -seed}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: {env: SIM_OUT}, summary: null}
    stop: {mode: self}
    practices: [replay-line]
  - name: prop
    argv: ["go", "test", "./p", "-count=1", "-timeout=4m", "-json"]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed: {mode: single, single: {flag: -rapid.seed}}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: null, summary: null}
    stop: {mode: self}
    practices: []
`

const manifestYAML = `apiVersion: labexp/v1
repo: {slug: toy, localPath: /tmp/toy}
experiments:
  - slug: sweep
    kind: dst
    backend: local
    seedMode: range
    command:
      argv: ["go", "test", "./sim", "-run=^TestSim$", "-count=1", "-timeout=10m", "-json"]
      env: {SIM_BASE: "{{.SeedBase}}", SIM_COUNT: "{{.SeedCount}}", SIM_OUT: "{{.ArtifactDir}}/x"}
      parser: go-test-json
    resources: {estCpuMillis: 1000, estMemoryMb: 256, maxMemoryMb: 512, timeoutSec: 900}
    interface:
      version: 1
      capabilities: [run, seeded-sweep, replay-line, pinned-seeds, determinism-check, artifacts-dir, assertions]
      assertions: {mode: always}
  - slug: prop
    kind: property
    backend: local
    seedMode: loop
    command:
      argv: ["go", "test", "./p", "-rapid.seed={{.Seed}}", "-count=1", "-timeout=4m", "-json"]
      parser: go-test-json
    resources: {estCpuMillis: 1000, estMemoryMb: 256, maxMemoryMb: 512, timeoutSec: 300}
    interface:
      version: 1
      capabilities: [run, property, replay-line, artifacts-dir, assertions]
      assertions: {mode: always}
`

const queueYAML = `apiVersion: labext/v1
kind: Queue
queue:
  - wrapper: toy
    artifact: toy/artifact.yaml
    manifest: toy/labexp.yaml
    items:
      - {name: sweep}
      - {name: prop}
`

func write(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, mutate func(art, man, q string) (string, string, string)) string {
	t.Helper()
	dir := t.TempDir()
	art, man, q := artifactYAML, manifestYAML, queueYAML
	if mutate != nil {
		art, man, q = mutate(art, man, q)
	}
	write(t, dir, "toy/artifact.yaml", art)
	write(t, dir, "toy/labexp.yaml", man)
	write(t, dir, "queue.yaml", q)
	return dir
}

func codes(r Report, sev Severity) []string {
	var out []string
	for _, f := range r.Findings {
		if f.Severity == sev {
			out = append(out, f.Code)
		}
	}
	return out
}

func has(r Report, sev Severity, code, substr string) bool {
	for _, f := range r.Findings {
		if f.Severity == sev && f.Code == code && strings.Contains(f.Message+f.Where, substr) {
			return true
		}
	}
	return false
}

func TestCleanFixtureAndLevels(t *testing.T) {
	r := Dir(fixture(t, nil))
	if r.Errors != 0 || r.Warnings != 0 {
		t.Fatalf("fixture not clean: %+v", r.Findings)
	}
	levels := map[string]string{}
	for _, it := range r.Items {
		levels[it.Item] = it.Level
	}
	if levels["toy/sweep"] != "L2" || levels["toy/prop"] != "L1" {
		t.Fatalf("levels: %v", levels)
	}
	if r.Failed(true) {
		t.Fatal("clean report failed")
	}
}

func TestLintFindings(t *testing.T) {
	swap := func(old, new string) func(a, m, q string) (string, string, string) {
		return func(a, m, q string) (string, string, string) {
			if !strings.Contains(m, old) {
				t.Fatalf("fixture lacks %q", old)
			}
			return a, strings.Replace(m, old, new, 1), q
		}
	}
	swapArt := func(old, new string) func(a, m, q string) (string, string, string) {
		return func(a, m, q string) (string, string, string) {
			if !strings.Contains(a, old) {
				t.Fatalf("fixture lacks %q", old)
			}
			return strings.Replace(a, old, new, 1), m, q
		}
	}
	swapBoth := func(old, new string) func(a, m, q string) (string, string, string) {
		return func(a, m, q string) (string, string, string) {
			return strings.Replace(a, old, new, 1), strings.Replace(m, old, new, 1), q
		}
	}
	swapQ := func(old, new string) func(a, m, q string) (string, string, string) {
		return func(a, m, q string) (string, string, string) { return a, m, strings.Replace(q, old, new, 1) }
	}
	cases := []struct {
		name   string
		mut    func(a, m, q string) (string, string, string)
		sev    Severity
		code   string
		substr string
	}{
		{"V2 range without capability", swap("capabilities: [run, seeded-sweep, replay-line, pinned-seeds, determinism-check, artifacts-dir, assertions]", "capabilities: [run, assertions]"), Warning, "V2", "neither seeded-sweep"},
		{"V2 seeded without replay-line", swap("capabilities: [run, property, replay-line, artifacts-dir, assertions]", "capabilities: [run, property, artifacts-dir, assertions]"), Warning, "V2", "replay-line"},
		{"V4 no timeout", swapBoth(`"-count=1", "-timeout=4m", "-json"]`, `"-count=1", "-json"]`), Warning, "V4", "without -timeout"},
		{"V4 timeout too big", swapBoth(`"-timeout=4m"`, `"-timeout=10m"`), Warning, "V4", "not below"},
		{"V7 LABEXP env", swap("SIM_COUNT:", "LABEXP_X: \"1\", SIM_COUNT:"), Error, "V7", "LABEXP_X"},
		{"V8 anchor", swap("repo: {slug: toy", "repo: &r {slug: toy"), Error, "V8", "anchor"},
		{"V10 argv differs", swap(`"./p", "-rapid.seed={{.Seed}}"`, `"./other", "-rapid.seed={{.Seed}}"`), Error, "V10", "argv differs"},
		{"V10 seed mode", swapArt("seed: {mode: single, single: {flag: -rapid.seed}}", "seed: {mode: none}"), Error, "V10", "seedMode loop"},
		{"V10 parser", swap("      parser: go-test-json\n    resources: {estCpuMillis: 1000, estMemoryMb: 256, maxMemoryMb: 512, timeoutSec: 300}", "      parser: exit-code\n    resources: {estCpuMillis: 1000, estMemoryMb: 256, maxMemoryMb: 512, timeoutSec: 300}"), Error, "V10", "parser exit-code"},
		{"V10 assertions mode", swap("assertions: {mode: always}\n  - slug: prop", "assertions: {mode: none}\n  - slug: prop"), Error, "V10", "assertions mode none"},
		{"V10 seed env name", swap("SIM_BASE:", "SIM_FIRST:"), Error, "V10", "SeedBase"},
		{"V10 diagnostics env name", swap("SIM_OUT:", "OTHER_OUT:"), Error, "V10", "ArtifactDir"},
		{"V10 seed flag name", swap("-rapid.seed={{.Seed}}", "-rapid.sed={{.Seed}}"), Error, "V10", "Seed"},
		{"V10 no entrypoint", swap("slug: prop", "slug: nope"), Error, "V10", "no entrypoint"},
		{"V11 item missing from manifest", swapQ("{name: prop}", "{name: ghost}"), Error, "V11", "ghost"},
		{"V11 item missing from artifact", swapArt("name: prop", "name: other"), Error, "V11", "prop"},
		{"V11 unlisted manifest item", swapQ("      - {name: prop}\n", ""), Warning, "V11", "not listed"},
		{"V11 queue strictness", swapQ("kind: Queue", "kind: Queue\nextra: 1"), Error, "V11", "extra"},
		{"B4 no assertions declaration", swap("capabilities: [run, property, replay-line, artifacts-dir, assertions]\n      assertions: {mode: always}", "capabilities: [run, property, replay-line, artifacts-dir]"), Warning, "B4", "no assertions declaration"},
		{"V8 anchor in queue", swapQ("items:\n      - {name: sweep}", "items: &i\n      - {name: sweep}"), Error, "V8", "anchor"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Dir(fixture(t, tc.mut))
			if !has(r, tc.sev, tc.code, tc.substr) {
				t.Fatalf("want %s %s containing %q, got %+v", tc.sev, tc.code, tc.substr, r.Findings)
			}
			if tc.sev == Error && !r.Failed(false) {
				t.Fatal("errors must fail")
			}
			if tc.sev == Warning && (r.Failed(false) || !r.Failed(true)) {
				t.Fatal("warnings fail only with strict")
			}
		})
	}
}

func TestManifestsModeUsesSiblingDefinition(t *testing.T) {
	dir := fixture(t, nil)
	if r := Manifests([]string{filepath.Join(dir, "toy", "labexp.yaml")}); r.Errors+r.Warnings != 0 || len(r.Items) != 2 {
		t.Fatalf("%+v", r)
	}
	bad := fixture(t, func(a, m, q string) (string, string, string) {
		return a, strings.Replace(m, "SIM_BASE:", "SIM_FIRST:", 1), q
	})
	if r := Manifests([]string{filepath.Join(bad, "toy", "labexp.yaml")}); !has(r, Error, "V10", "SeedBase") {
		t.Fatalf("%+v", r.Findings)
	}
	if r := Manifests([]string{filepath.Join(bad, "missing.yaml")}); r.Errors != 1 {
		t.Fatalf("%+v", r.Findings)
	}
}

func TestUnparseableInputsNeverPanic(t *testing.T) {
	for _, body := range []string{"", "{", "a: [", "---\n---\n", "apiVersion: labext/v1\nkind: Queue\nqueue: 3\n"} {
		dir := t.TempDir()
		write(t, dir, "queue.yaml", body)
		if r := Dir(dir); r.Errors == 0 {
			t.Fatalf("%q must be an error", body)
		}
	}
	_ = codes
}
