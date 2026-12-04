package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// A failed run records its class and every failing seed, and its artifact dir
// gets REPRO.md and context.json; a passing run gets neither.
func TestFailedRunRecordsClassSeedsAndWritesRepro(t *testing.T) {
	ctx := context.Background()
	eng, st, _, _, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		if req.SeedBase != nil && *req.SeedBase == 100 {
			code := 0
			return runner.Result{
				Status: domain.RunPassed, ExitCode: &code, FinishedAt: time.Now().UTC(),
				Parsed: domain.ParseResult{SeedsPassed: 1},
			}, nil
		}
		if err := os.WriteFile(filepath.Join(req.ArtifactDir, "stdout.log"),
			[]byte(`{"Action":"output","Package":"p","Test":"TestX/seed=3","Output":"x_test.go:9: seed=3: boom\n"}`+"\n"), 0o644); err != nil {
			return runner.Result{}, err
		}
		code := 1
		return runner.Result{
			Status: domain.RunFailed, ExitCode: &code, GitCommit: "abc123", FinishedAt: time.Now().UTC(),
			Parsed: domain.ParseResult{
				SeedsFailed:        2,
				FailureClass:       domain.ClassTest,
				FailureFingerprint: "fp-1",
				ReplayCmd:          "go test -seed=3",
				FailedSeeds: []domain.FailedSeed{
					{Seed: 3, Test: "TestX/seed=3", ReplayCmd: "go test -seed=3", Pin: "echo '3 TestX' >> testdata/seeds.txt"},
					{Seed: 9, Test: "TestX/seed=9", ReplayCmd: "go test -seed=9"},
				},
			},
		}, nil
	})
	if _, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir())); err != nil {
		t.Fatal(err)
	}
	opts := RunNowOpts{RepoSlug: domain.MustSlug("object-store"), ExpSlug: domain.MustSlug("dst-sweep"), SeedBase: int64Ptr(1), SeedCount: int64Ptr(10)}
	run, _, err := eng.RunNow(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != domain.RunFailed || run.FailureClass != domain.ClassTest {
		t.Fatalf("status/class = %s/%q", run.Status, run.FailureClass)
	}
	seeds, err := st.ListRunFailedSeeds(ctx, run.ID)
	if err != nil || len(seeds) != 2 || seeds[0].Seed != 3 || seeds[1].Seed != 9 || seeds[0].Pin == "" {
		t.Fatalf("failed seeds = %+v err=%v", seeds, err)
	}

	repro, err := os.ReadFile(filepath.Join(run.ArtifactDir, "REPRO.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"labexp replay --seed 3 ", "labexp replay --seed 9 ", "REPLAY: go test -seed=3", "PIN: echo '3 TestX'",
		"Chunk seeds: 1..10", "`fp-1`", "`abc123`", "Assertions: unknown (no assertions declaration)", "x_test.go:9: seed=3: boom",
	} {
		if !strings.Contains(string(repro), want) {
			t.Errorf("REPRO.md missing %q:\n%s", want, repro)
		}
	}
	var c runner.ReproContext
	raw, err := os.ReadFile(filepath.Join(run.ArtifactDir, "context.json"))
	if err != nil || json.Unmarshal(raw, &c) != nil {
		t.Fatalf("context.json: %v", err)
	}
	if c.RunID != run.ID || len(c.FailedSeeds) != 2 || c.Cycle != nil || c.Artifact != nil || c.LabexpVersion == "" || c.LabexpVersion != run.LabexpVersion {
		t.Fatalf("context = %+v", c)
	}
	if strings.Contains(string(raw), `"cycle"`) || strings.Contains(string(raw), `"artifact"`) || strings.Contains(string(raw), `"assertions_on"`) {
		t.Errorf("optional fields must be absent when unknown:\n%s", raw)
	}

	opts.SeedBase = int64Ptr(100)
	opts.SeedCount = int64Ptr(1)
	pass, _, err := eng.RunNow(ctx, opts)
	if err != nil || pass.Status != domain.RunPassed {
		t.Fatalf("pass run: %+v %v", pass, err)
	}
	for _, name := range []string{"REPRO.md", "context.json"} {
		if _, err := os.Stat(filepath.Join(pass.ArtifactDir, name)); err == nil {
			t.Errorf("passing run must not get %s", name)
		}
	}
}

func TestRunnerErrorRunIsInfraRunnerWithRepro(t *testing.T) {
	ctx := context.Background()
	eng, _, _, _, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		return runner.Result{}, os.ErrPermission
	})
	if _, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir())); err != nil {
		t.Fatal(err)
	}
	run, _, err := eng.RunNow(ctx, RunNowOpts{RepoSlug: domain.MustSlug("object-store"), ExpSlug: domain.MustSlug("dst-sweep"), Seed: int64Ptr(1)})
	if err == nil {
		t.Fatal("expected runner error")
	}
	if run.FailureClass != domain.InfraClass("runner") {
		t.Fatalf("class = %q, want infra/runner", run.FailureClass)
	}
	if _, err := os.Stat(filepath.Join(run.ArtifactDir, "REPRO.md")); err != nil {
		t.Fatalf("infra run needs REPRO.md: %v", err)
	}
}

// Build failures are infra_error since B2. Under B5's quarantine rule three
// in a row trip with reason infra; mixing them with test failures is not one
// streak.
func TestQuarantineTripsOnBuildInfraRuns(t *testing.T) {
	mk := func(id int64, st domain.RunStatus, class domain.FailureClass, fp string) domain.Run {
		return domain.Run{ID: id, Status: st, FailureClass: class, FailureFingerprint: fp}
	}
	build := domain.InfraClass("build")
	runs := []domain.Run{mk(3, domain.RunInfraError, build, "f"), mk(2, domain.RunInfraError, build, "f"), mk(1, domain.RunInfraError, build, "f")}
	if v, ok := domain.EvaluateQuarantineTrip(runs, 3); !ok || v.Reason != domain.QuarantineReasonInfra {
		t.Fatalf("three build-infra runs should quarantine with reason infra: %v %+v", ok, v)
	}
	runs[1] = mk(2, domain.RunFailed, domain.ClassTest, "f")
	if _, ok := domain.EvaluateQuarantineTrip(runs, 3); ok {
		t.Fatal("a test failure between infra runs must break the streak")
	}
}
