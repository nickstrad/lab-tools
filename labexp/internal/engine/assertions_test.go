package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// B4: every run row records the assertions mode and state, a replay records
// the same, and a failed run's REPRO.md and context.json carry them.
func TestRunAndReplayRecordAssertions(t *testing.T) {
	ctx := context.Background()
	eng, st, _, _, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		code := 1
		return runner.Result{
			Status: domain.RunFailed, ExitCode: &code, FinishedAt: time.Now().UTC(),
			Parsed: domain.ParseResult{SeedsFailed: 1, FailureClass: domain.ClassTest, FailureFingerprint: "fp"},
		}, nil
	})
	m := sampleManifest("object-store", t.TempDir())
	m.Experiments[0].Interface = &config.InterfaceInput{
		Version: 1, Capabilities: []string{"run", "assertions"},
		Assertions: &config.AssertionsInput{Mode: "env", Env: &config.AssertionEnvInput{
			On: map[string]string{"MY_ASSERT": "1"}, Off: map[string]string{"MY_ASSERT": "0"}}},
	}
	if _, err := eng.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}
	run, _, err := eng.RunNow(ctx, RunNowOpts{RepoSlug: domain.MustSlug("object-store"), ExpSlug: domain.MustSlug("dst-sweep"), SeedBase: int64Ptr(1), SeedCount: int64Ptr(2)})
	if err != nil {
		t.Fatal(err)
	}
	check := func(r domain.Run) {
		t.Helper()
		got, err := st.GetRun(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.AssertionsMode != domain.AssertionModeEnv || got.AssertionsOn == nil || !*got.AssertionsOn {
			t.Fatalf("run %d: assertions = %q %v", r.ID, got.AssertionsMode, got.AssertionsOn)
		}
		q, err := st.Query(ctx, fmt.Sprintf("SELECT assertions_on, assertions_mode FROM runs WHERE id = %d", r.ID), 10, time.Second)
		if err != nil || len(q.Rows) != 1 || fmt.Sprint(q.Rows[0][0]) != "1" || fmt.Sprint(q.Rows[0][1]) != "env" {
			t.Fatalf("run %d: column = %+v err=%v", r.ID, q, err)
		}
		md, err := os.ReadFile(filepath.Join(got.ArtifactDir, "REPRO.md"))
		if err != nil || !strings.Contains(string(md), "Assertions: on (mode env: MY_ASSERT=1)") {
			t.Fatalf("REPRO.md = %s err=%v", md, err)
		}
		raw, _ := os.ReadFile(filepath.Join(got.ArtifactDir, "context.json"))
		var c runner.ReproContext
		if err := json.Unmarshal(raw, &c); err != nil || c.AssertionsOn == nil || !*c.AssertionsOn || c.AssertionsMode != domain.AssertionModeEnv {
			t.Fatalf("context.json = %s err=%v", raw, err)
		}
	}
	check(run)
	replayed, _, err := eng.Replay(ctx, run.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(replayed)
}

func TestUndeclaredRunRecordsUnknownAssertions(t *testing.T) {
	ctx := context.Background()
	eng, st, _, _, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		code := 0
		return runner.Result{Status: domain.RunPassed, ExitCode: &code, FinishedAt: time.Now().UTC()}, nil
	})
	if _, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir())); err != nil {
		t.Fatal(err)
	}
	run, _, err := eng.RunNow(ctx, RunNowOpts{RepoSlug: domain.MustSlug("object-store"), ExpSlug: domain.MustSlug("dst-sweep"), SeedBase: int64Ptr(1), SeedCount: int64Ptr(2)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetRun(ctx, run.ID)
	if got.AssertionsOn != nil || got.AssertionsMode != "" {
		t.Fatalf("undeclared run recorded %q %v", got.AssertionsMode, got.AssertionsOn)
	}
}
