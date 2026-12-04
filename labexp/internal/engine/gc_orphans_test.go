package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestGCRemovesOnlyStaleOrphanRunDirs(t *testing.T) {
	eng, st, _, _, _, clk := newTestHarness(t, nil)
	ctx := context.Background()
	res, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	now := clk.Now()
	base := filepath.Join(eng.Config().ArtifactRoot, "object-store", "dst-sweep")
	mk := func(name string, age time.Duration, files ...string) string {
		t.Helper()
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		old := now.Add(-age)
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	staleOrphan := mk("9001", 48*time.Hour, "result.json", "manifest.json", "stdout.log")
	staleSuffix := mk("9002-abc123", 48*time.Hour, "result.json")
	freshOrphan := mk("9003", time.Hour, "result.json")
	oddName := mk("notes", 48*time.Hour, "result.json")
	owned := mk("1", 48*time.Hour, "result.json") // a row with id 1 exists below
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "9004")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRun(ctx, domain.Run{ExperimentID: res.Experiments[0].ID, Attempt: 1, Backend: domain.BackendLocal,
		Argv: []string{"echo"}, Status: domain.RunRunning, ArtifactDir: owned, StartedAt: now}); err != nil {
		t.Fatal(err)
	}

	dry, err := eng.GC(ctx, GCOpts{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.OrphanDirsRemoved != 2 {
		t.Fatalf("dry run should report 2 orphans, got %d (%+v)", dry.OrphanDirsRemoved, dry.Actions)
	}
	for _, d := range []string{staleOrphan, staleSuffix} {
		if _, err := os.Stat(d); err != nil {
			t.Fatalf("dry run removed %s", d)
		}
	}
	real, err := eng.GC(ctx, GCOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if real.OrphanDirsRemoved != 2 || real.OrphanBytesFreed != 4 {
		t.Fatalf("real run: removed %d dirs, %d bytes", real.OrphanDirsRemoved, real.OrphanBytesFreed)
	}
	for _, d := range []string{staleOrphan, staleSuffix} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("stale orphan %s should be gone (err=%v)", d, err)
		}
	}
	for _, d := range []string{freshOrphan, oddName, owned, filepath.Join(outside, "keep.txt")} {
		if _, err := os.Stat(d); err != nil {
			t.Fatalf("%s must be kept: %v", d, err)
		}
	}
}

// With B13's run-identity columns present and no runs, the keep list is
// empty and reported as authoritative (ok=true).
func TestKeptArtifactCommitsEmptyStore(t *testing.T) {
	eng, _, _, _, _, _ := newTestHarness(t, nil)
	refs, ok, err := eng.KeptArtifactCommits(context.Background())
	if err != nil || !ok || len(refs) != 0 {
		t.Fatalf("want empty, ok=true, nil; got %v %v %v", refs, ok, err)
	}
}
