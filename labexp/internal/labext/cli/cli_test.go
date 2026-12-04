package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/labext/store"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func sh(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"build"}, {"build", "--all", "x"}, {"show"}, {"gc", "--keep", "0"}, {"gc", "--keep-commit", "bad"}, {"rebuild", "x"}} {
		if code, _, _ := run(t, args...); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestBuildListShowGCEndToEnd(t *testing.T) {
	for _, p := range []string{"git", "go"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(p, "missing")
		}
	}
	base := t.TempDir()
	bare := filepath.Join(base, "o.git")
	work := filepath.Join(base, "w")
	sh(t, base, "git", "init", "-q", "--bare", "--initial-branch=main", bare)
	sh(t, base, "git", "init", "-q", "--initial-branch=main", work)
	sh(t, work, "git", "remote", "add", "origin", bare)
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte("module toy\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "a.go"), []byte("package toy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, work, "git", "add", "-A")
	sh(t, work, "git", "commit", "-q", "-m", "one")
	sh(t, work, "git", "push", "-q", "origin", "main")
	commit := sh(t, work, "git", "rev-parse", "HEAD")

	ldir := filepath.Join(base, "labext")
	if err := os.MkdirAll(filepath.Join(ldir, "toy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ldir, "template"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ldir, "template", "artifact.yaml"), []byte("garbage: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	def := fmt.Sprintf(`apiVersion: labext/v1
kind: ArtifactDefinition
contract: 1
name: toy
form: source
source: {repo: "file://%s", ref: main}
build: {status: stub, steps: ["documentation only"]}
entrypoints:
  - name: unit
    argv: ["go", "test", "./..."]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed: {mode: none}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: null, summary: null}
    stop: {mode: self}
    practices: []
`, bare)
	if err := os.WriteFile(filepath.Join(ldir, "toy", "artifact.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "store")
	t.Cleanup(func() { _ = store.RestoreWrite(root) })

	code, out, errb := run(t, "build", "--all", "--labext-dir", ldir, "--store", root, "--json")
	if code != 0 {
		t.Fatalf("build: %d %s %s", code, out, errb)
	}
	var res []store.SyncResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res) != 1 || res[0].Outcome != "built" || res[0].Commit != commit {
		t.Fatalf("build json: %s %v", out, err)
	}
	code, out, _ = run(t, "build", "--labext-dir", ldir, "--store", root, "--json", "toy")
	if code != 0 || !strings.Contains(out, `"unchanged"`) {
		t.Fatalf("second build: %d %s", code, out)
	}
	// unknown artifact name is a runtime error, exit 1
	if code, _, _ := run(t, "build", "--labext-dir", ldir, "--store", root, "nothere"); code != 1 {
		t.Fatalf("unknown artifact exit %d", code)
	}

	code, out, _ = run(t, "list", "--store", root, "--json")
	var rows []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0]["name"] != "toy" {
		t.Fatalf("list: %d %s", code, out)
	}
	code, out, _ = run(t, "show", "--store", root, "--json", "toy@"+commit[:9])
	var doc map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || doc["current"] != true || doc["commit"] != commit {
		t.Fatalf("show: %d %s", code, out)
	}
	if code, out, _ = run(t, "show", "--store", root, "toy"); code != 0 || !strings.Contains(out, commit) {
		t.Fatalf("show text: %d %s", code, out)
	}
	if code, _, _ := run(t, "show", "--store", root, "toy@"+strings.Repeat("0", 12)); code != 1 {
		t.Fatalf("show missing: %d", code)
	}
	if code, out, _ := run(t, "verify", "--store", root, "toy"); code != 0 || !strings.HasPrefix(out, "ok ") {
		t.Fatalf("verify: %d %s", code, out)
	}
	if code, _, _ := run(t, "verify", "--dir", t.TempDir()); code != 3 {
		t.Fatalf("verify of a non-bundle: %d", code)
	}
	code, out, _ = run(t, "gc", "--store", root, "--dry-run", "--json")
	var gc store.GCResult
	if code != 0 || json.Unmarshal([]byte(out), &gc) != nil || !gc.DryRun || len(gc.Artifacts) != 1 {
		t.Fatalf("gc: %d %s", code, out)
	}
	// empty store lists as []
	code, out, _ = run(t, "list", "--store", filepath.Join(base, "empty"), "--json")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty list: %d %q", code, out)
	}

	// a broken head exits 3 and is not retried
	if err := os.WriteFile(filepath.Join(work, "a.go"), []byte("package toy\nfunc f() { nope() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, work, "git", "commit", "-q", "-am", "broken")
	sh(t, work, "git", "push", "-q", "origin", "main")
	if code, out, _ := run(t, "build", "--all", "--labext-dir", ldir, "--store", root); code != 3 || !strings.Contains(out, "failed") {
		t.Fatalf("broken build: %d %s", code, out)
	}
	if code, out, _ := run(t, "build", "--all", "--labext-dir", ldir, "--store", root); code != 0 || !strings.Contains(out, "skipped-failed") {
		t.Fatalf("rebuild of failed commit: %d %s", code, out)
	}
}
