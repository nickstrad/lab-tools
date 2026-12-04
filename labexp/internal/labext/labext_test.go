package labext

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readWrapper(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "labext", rel))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseRealDefinitions(t *testing.T) {
	for _, rel := range []string{"object-store/artifact.yaml", "mini-gateway/artifact.yaml", "template/artifact.yaml"} {
		d, err := ParseDefinition(readWrapper(t, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if d.Form != FormSource || len(d.Entrypoints) == 0 {
			t.Fatalf("%s: unexpected %+v", rel, d)
		}
		if d.Build == nil {
			t.Fatalf("%s: build stub block should be accepted", rel)
		}
	}
}

const minimalDef = `apiVersion: labext/v1
kind: ArtifactDefinition
contract: 1
name: toy
form: source
source: {repo: https://example.invalid/toy.git, ref: main}
entrypoints:
  - name: a
    argv: ["go", "test", "./..."]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed: {mode: none}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: null, summary: null}
    stop: {mode: self}
    practices: []
`

func TestDefinitionRejections(t *testing.T) {
	if _, err := ParseDefinition([]byte(minimalDef)); err != nil {
		t.Fatalf("minimal must parse: %v", err)
	}
	cases := []struct {
		name, from, to, want string
		notImpl              bool
	}{
		{"unknown field", "contract: 1", "contract: 1\nbogus: 1", "bogus", false},
		{"contract 2", "contract: 1", "contract: 2", "contract must be 1", false},
		{"binary", "form: source", "form: binary", "Stage 3", true},
		{"image", "form: source", "form: image", "Stage 3", true},
		{"bad form", "form: source", "form: zip", "form", false},
		{"bad kind", "kind: ArtifactDefinition", "kind: Other", "kind", false},
		{"bad mode", "seed: {mode: none}", "seed: {mode: weird}", "seed.mode", false},
		{"range needs bindings", "seed: {mode: none}", "seed: {mode: range, base: {env: A}}", "base and count", false},
		{"two bindings", "seed: {mode: none}", "seed: {mode: single, single: {env: A, flag: -a}}", "exactly one", false},
		{"no binding", "seed: {mode: none}", "seed: {mode: single, single: {}}", "exactly one", false},
		{"bad env", "seed: {mode: none}", "seed: {mode: single, single: {env: '1X'}}", "variable name", false},
		{"bad workdir", `workdir: "."`, `workdir: "../x"`, "workdir", false},
		{"abs workdir", `workdir: "."`, `workdir: "/x"`, "workdir", false},
		{"empty argv", `argv: ["go", "test", "./..."]`, `argv: []`, "argv", false},
		{"bad results", "go-test-json", "tap", "results", false},
		{"bad stop", "stop: {mode: self}", "stop: {mode: file}", "path binding", false},
		{"bad assert env", "assertions: {mode: always}", "assertions: {mode: env}", "map of variable", false},
		{"bad ref", "ref: main", "ref: '-x'", "source.ref", false},
		{"no entrypoints", "entrypoints:\n  - name: a", "entrypoints: []\nx:\n  - name: a", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(minimalDef, c.from) {
				t.Fatalf("test bug: %q not in definition", c.from)
			}
			_, err := ParseDefinition([]byte(strings.Replace(minimalDef, c.from, c.to, 1)))
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error should wrap ErrInvalid: %v", err)
			}
			if errors.Is(err, ErrNotImplemented) != c.notImpl {
				t.Fatalf("ErrNotImplemented = %v, want %v: %v", !c.notImpl, c.notImpl, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestDuplicateEntrypointNames(t *testing.T) {
	i := strings.Index(minimalDef, "  - name: a")
	dup := minimalDef + minimalDef[i:]
	_, err := ParseDefinition([]byte(dup))
	if err == nil || !strings.Contains(err.Error(), "duplicate entrypoint") {
		t.Fatalf("want duplicate error, got %v", err)
	}
}

func TestAssertionsOnOffYAML(t *testing.T) {
	src := strings.Replace(minimalDef, "assertions: {mode: always}", `assertions: {mode: env, on: {CHECKS: "1"}, off: {CHECKS: "0"}}`, 1)
	d, err := ParseDefinition([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	desc := NewDescriptor(d, strings.Repeat("a", 40), Built{At: time.Now().UTC(), By: "t", Toolchain: "go1"}, DigestPrefix+strings.Repeat("0", 64))
	data, err := desc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeDescriptor(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := back.AgreesWith(d); err != nil {
		t.Fatalf("round trip must agree: %v", err)
	}
}

func TestDescriptorRoundTripAndV12(t *testing.T) {
	d, err := ParseDefinition(readWrapper(t, "object-store/artifact.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	desc := NewDescriptor(d, strings.Repeat("b", 40), Built{At: time.Now().UTC(), By: "labext/1", Toolchain: "go1.26.8"}, DigestPrefix+strings.Repeat("1", 64))
	data, err := desc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeDescriptor(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := back.AgreesWith(d); err != nil {
		t.Fatal(err)
	}
	// disagreements
	other := d
	other.Entrypoints = append([]Entrypoint(nil), d.Entrypoints...)
	other.Entrypoints[0].Argv = []string{"go", "version"}
	if err := back.AgreesWith(other); err == nil || !strings.Contains(err.Error(), "entrypoints differ") {
		t.Fatalf("want entrypoint disagreement, got %v", err)
	}
	other = d
	other.Name = "zzz"
	if err := back.AgreesWith(other); err == nil {
		t.Fatal("want name disagreement")
	}
	// strict descriptor
	if _, err := DecodeDescriptor([]byte(strings.Replace(string(data), `"contract": 1,`, `"contract": 1, "extra": 1,`, 1))); err == nil {
		t.Fatal("unknown descriptor field must be rejected")
	}
	if _, err := DecodeDescriptor([]byte(strings.Replace(string(data), "sha256:", "md5:", 1))); err == nil {
		t.Fatal("bad digest must be rejected")
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTreeDigestProperties(t *testing.T) {
	files := map[string]string{"a.b": "1", "a/b": "2", "z": "3", "d/e/f": "4"}
	d1 := writeTree(t, files)
	d2 := writeTree(t, files)
	g1, err := TreeDigest(d1)
	if err != nil {
		t.Fatal(err)
	}
	g2, _ := TreeDigest(d2)
	if g1 != g2 || !digestRE.MatchString(g1) {
		t.Fatalf("same tree must digest the same: %s %s", g1, g2)
	}
	// artifact.json excluded
	if err := os.WriteFile(filepath.Join(d1, DescriptorFile), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g, _ := TreeDigest(d1); g != g1 {
		t.Fatal("artifact.json must not change the digest")
	}
	// write bits do not matter
	if err := os.Chmod(filepath.Join(d1, "z"), 0o444); err != nil {
		t.Fatal(err)
	}
	if g, _ := TreeDigest(d1); g != g1 {
		t.Fatal("write bits must not change the digest")
	}
	// exec bit matters
	if err := os.Chmod(filepath.Join(d1, "z"), 0o755); err != nil {
		t.Fatal(err)
	}
	if g, _ := TreeDigest(d1); g == g1 {
		t.Fatal("exec bit must change the digest")
	}
	_ = os.Chmod(filepath.Join(d1, "z"), 0o644)
	// content matters
	if err := os.WriteFile(filepath.Join(d1, "d/e/f"), []byte("5"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g, _ := TreeDigest(d1); g == g1 {
		t.Fatal("content must change the digest")
	}
	// symlink target matters and is not followed
	d3 := writeTree(t, files)
	d4 := writeTree(t, files)
	if err := os.Symlink("/nonexistent/one", filepath.Join(d3, "ln")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/two", filepath.Join(d4, "ln")); err != nil {
		t.Fatal(err)
	}
	g3, err := TreeDigest(d3)
	if err != nil {
		t.Fatalf("dangling symlink must not fail: %v", err)
	}
	if g4, _ := TreeDigest(d4); g3 == g4 || g3 == g1 {
		t.Fatal("symlink target must change the digest")
	}
	// rename matters
	d5 := writeTree(t, map[string]string{"x": "1"})
	d6 := writeTree(t, map[string]string{"y": "1"})
	g5, _ := TreeDigest(d5)
	if g6, _ := TreeDigest(d6); g5 == g6 {
		t.Fatal("path must change the digest")
	}
}

func TestVerifyDigest(t *testing.T) {
	dir := writeTree(t, map[string]string{"main.go": "package main"})
	dg, err := TreeDigest(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := ParseDefinition([]byte(minimalDef))
	desc := NewDescriptor(d, strings.Repeat("c", 40), Built{At: time.Now().UTC(), By: "t", Toolchain: "go1"}, dg)
	data, _ := desc.Encode()
	if err := os.WriteFile(filepath.Join(dir, DescriptorFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDigest(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDigest(dir); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("want ErrDigestMismatch, got %v", err)
	}
}

func TestParseSeeds(t *testing.T) {
	good := "# comment\n\n12 TestA: because\n-5\n9223372036854775807 TestB\n\t7\tTestC\n"
	if err := ParseSeeds("x/testdata/seeds.txt", strings.NewReader(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"abc note\n", "1.5 x\n", "9223372036854775808 x\n", "ok 1\n"} {
		err := ParseSeeds("p/testdata/seeds.txt", strings.NewReader("# c\n"+bad))
		if err == nil || !strings.Contains(err.Error(), "p/testdata/seeds.txt:2:") {
			t.Fatalf("%q: want file:line error, got %v", bad, err)
		}
	}
}

func TestCheckSeedsTree(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"a/testdata/seeds.txt": "1 x\n",
		"seeds.txt":            "not a seed file in testdata\n",
		"b/testdata/seeds.txt": "2 y\n# ok\n",
	})
	got, err := CheckSeeds(dir)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b/testdata/seeds.txt"), []byte("2 y\nzzz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = CheckSeeds(dir)
	if err == nil || !strings.Contains(err.Error(), "b/testdata/seeds.txt:2") {
		t.Fatalf("want b/testdata/seeds.txt:2, got %v", err)
	}
}

func FuzzParseDefinition(f *testing.F) {
	f.Add([]byte(minimalDef))
	f.Add([]byte("{}"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := ParseDefinition(data)
		if err != nil {
			return
		}
		// Anything accepted must validate again and survive a descriptor round trip.
		if err := d.Validate(); err != nil {
			t.Fatalf("accepted definition fails Validate: %v", err)
		}
		desc := NewDescriptor(d, strings.Repeat("d", 40), Built{At: time.Unix(1, 0).UTC(), By: "f", Toolchain: "go1"}, DigestPrefix+strings.Repeat("2", 64))
		enc, err := desc.Encode()
		if err != nil {
			t.Fatal(err)
		}
		back, err := DecodeDescriptor(enc)
		if err != nil {
			t.Fatalf("descriptor of accepted definition does not decode: %v", err)
		}
		if err := back.AgreesWith(d); err != nil {
			t.Fatalf("round trip disagrees: %v", err)
		}
	})
}

func FuzzParseSeeds(f *testing.F) {
	f.Add("1 a\n# x\n")
	f.Fuzz(func(t *testing.T, s string) { _ = ParseSeeds("f", strings.NewReader(s)) })
}
