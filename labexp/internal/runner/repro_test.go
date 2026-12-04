package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestRenderReproCarriesEverythingAndAssertions(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"result.json", "stdout.log", "eventlogs/seed-10.log", "artifacts/crash-01"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code := 1
	base, count := int64(8), int64(13)
	on := true
	fin := time.Date(2026, 12, 4, 1, 2, 3, 0, time.UTC)
	run := domain.Run{
		ID: 42, Status: domain.RunFailed, FailureClass: domain.ClassPanic, FailureFingerprint: "abc",
		GitCommit: "deadbeef", Toolchain: "go1.26", ExitCode: &code, SeedBase: &base, SeedCount: &count,
		ArtifactDir: dir, StartedAt: fin.Add(-time.Second), FinishedAt: &fin,
		AssertionsMode: domain.AssertionModeEnv, AssertionsOn: &on,
	}
	spec := domain.ExperimentSpec{Interface: &domain.InterfaceSpec{
		Version:    1,
		Assertions: &domain.AssertionsSpec{Mode: domain.AssertionModeEnv, Env: &domain.AssertionEnvSpec{On: map[string]string{"X_ASSERT": "1"}}},
	}}
	c := NewReproContext(run, "toy/seeded", spec, []domain.FailedSeed{{Seed: 10, Test: "T/seed=10", ReplayCmd: "go test -seed=10", Pin: "echo '10 T'"}}, []string{"line one", "line two"})
	if err := WriteRepro(dir, c); err != nil {
		t.Fatal(err)
	}
	md, err := os.ReadFile(filepath.Join(dir, ReproFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Reproduce run 42", "`toy/seeded`", "`failed` / `panic`", "`abc`", "`deadbeef`", "`go1.26`", "8..20 (13 seeds)",
		"labexp replay --seed 10 42", "REPLAY: go test -seed=10", "PIN: echo '10 T'",
		"Assertions: on (mode env: X_ASSERT=1)", "`eventlogs/seed-10.log`", "`artifacts/crash-01`", "line one", "First 2 failure lines",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("REPRO.md missing %q:\n%s", want, md)
		}
	}
	var ctx ReproContext
	raw, err := os.ReadFile(filepath.Join(dir, ContextFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.AssertionsOn == nil || !*ctx.AssertionsOn || ctx.AssertionsMode != domain.AssertionModeEnv {
		t.Errorf("context.json assertions = %v %q", ctx.AssertionsOn, ctx.AssertionsMode)
	}
	// Both files were written atomically: no temp files are left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

// The run's artifact identity, rotation cycle and labexp version reach
// context.json and REPRO.md (Stage 1 final pass).
func TestReproContextCarriesRunIdentity(t *testing.T) {
	run := domain.Run{ID: 7, Status: domain.RunFailed, FailureClass: domain.ClassTest, FailureFingerprint: "fp",
		ArtifactName: "toy", ArtifactCommit: "c0ffee", ArtifactDigest: "sha256:ab", Cycle: 4, LabexpVersion: "v1"}
	c := NewReproContext(run, "r/x", domain.ExperimentSpec{}, nil, nil)
	if c.Artifact == nil || c.Artifact.Commit != "c0ffee" || c.Cycle == nil || *c.Cycle != 4 || c.LabexpVersion != "v1" {
		t.Fatalf("context = %+v", c)
	}
}
