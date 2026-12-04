package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	labstore "github.com/nickstrad/lab-tools/labexp/internal/labext/store"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// toyRepo is a throwaway source repo served by file:// from a bare origin.
type toyRepo struct {
	t    *testing.T
	work string
	bare string
}

func tgit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newToyRepo(t *testing.T) *toyRepo {
	t.Helper()
	for _, p := range []string{"git", "go"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skipf("%s not available", p)
		}
	}
	base := t.TempDir()
	y := &toyRepo{t: t, work: filepath.Join(base, "work"), bare: filepath.Join(base, "origin.git")}
	if err := os.MkdirAll(y.work, 0o755); err != nil {
		t.Fatal(err)
	}
	tgit(t, base, "init", "--bare", "--initial-branch=main", y.bare)
	tgit(t, y.work, "init", "--initial-branch=main")
	tgit(t, y.work, "remote", "add", "origin", y.bare)
	y.write("go.mod", "module toy\n\ngo 1.22\n")
	y.write("main.go", "package main\n\nfunc main() {}\n")
	y.write("sub/note.txt", "v1\n")
	return y
}

func (y *toyRepo) write(rel, content string) {
	y.t.Helper()
	p := filepath.Join(y.work, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		y.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		y.t.Fatal(err)
	}
}

func (y *toyRepo) push(msg string) string {
	y.t.Helper()
	tgit(y.t, y.work, "add", "-A")
	tgit(y.t, y.work, "commit", "-q", "-m", msg)
	tgit(y.t, y.work, "push", "-q", "-f", "origin", "main")
	return tgit(y.t, y.work, "rev-parse", "HEAD")
}

func (y *toyRepo) def() labext.Definition {
	d, err := labext.ParseDefinition([]byte(fmt.Sprintf(`apiVersion: labext/v1
kind: ArtifactDefinition
contract: 1
name: toy
form: source
source: {repo: "file://%s", ref: main}
entrypoints:
  - name: unit
    argv: ["go", "test", "./...", "-count=1"]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed: {mode: none}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: null, summary: null}
    stop: {mode: self}
    practices: []
`, y.bare)))
	if err != nil {
		y.t.Fatal(err)
	}
	return d
}

// artifactEnv is an engine whose repo "toy" is bound to a scratch labext store.
type artifactEnv struct {
	t      *testing.T
	ctx    context.Context
	eng    *Engine
	st     *store.Store
	fr     *fakeRunner
	lst    *labstore.Store
	toy    *toyRepo
	def    labext.Definition
	repoID int64
}

func newArtifactEnv(t *testing.T) *artifactEnv {
	t.Helper()
	toy := newToyRepo(t)
	toy.push("one")
	root := filepath.Join(t.TempDir(), "labext")
	t.Cleanup(func() { _ = labstore.RestoreWrite(root) })
	// Builds are a minute apart so "newest" is unambiguous to GC.
	built := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	lst, err := labstore.OpenWith(root, labstore.Options{Now: func() time.Time {
		built = built.Add(time.Minute)
		return built
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := &artifactEnv{t: t, ctx: context.Background(), lst: lst, toy: toy, def: toy.def()}
	a.sync()

	a.eng, a.st, a.fr, _, _, _ = newTestHarness(t, nil)
	m := sampleManifest("toy", "")
	m.Repo.Artifact = "toy"
	m.Repo.ArtifactStore = root
	m.Experiments[0].Command.WorkDir = "sub"
	applied, err := a.eng.ApplyManifest(a.ctx, m)
	if err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
	a.repoID = applied.Repo.ID
	return a
}

func (a *artifactEnv) sync() labstore.SyncResult {
	a.t.Helper()
	r, err := a.lst.Sync(a.ctx, a.def, labstore.SyncOptions{})
	if err != nil {
		a.t.Fatalf("sync: %v", err)
	}
	if r.Outcome == labstore.OutcomeFailed {
		a.t.Fatalf("build failed: %s", r.Error)
	}
	return r
}

func (a *artifactEnv) runNow() (domain.Run, error) {
	a.t.Helper()
	run, _, err := a.eng.RunNow(a.ctx, RunNowOpts{RepoSlug: mustSlug(a.t, "toy"), ExpSlug: mustSlug(a.t, "dst-sweep")})
	return run, err
}

func mustSlug(t *testing.T, s string) domain.Slug {
	t.Helper()
	sl, err := domain.ParseSlug(s)
	if err != nil {
		t.Fatal(err)
	}
	return sl
}

func (a *artifactEnv) lastCall() runner.Request {
	a.t.Helper()
	calls := a.fr.Calls()
	if len(calls) == 0 {
		a.t.Fatal("runner was not called")
	}
	return calls[len(calls)-1]
}

func TestArtifactRunNewCommitReplayAndGC(t *testing.T) {
	a := newArtifactEnv(t)
	c1 := tgit(t, a.toy.work, "rev-parse", "HEAD")

	// A run executes inside the bundle and records the artifact identity.
	run1, err := a.runNow()
	if err != nil {
		t.Fatal(err)
	}
	b1, err := a.lst.Lookup("toy", c1)
	if err != nil {
		t.Fatal(err)
	}
	req := a.lastCall()
	if req.Repo.LocalPath != b1.Dir {
		t.Fatalf("runner repo root %q, want bundle %q", req.Repo.LocalPath, b1.Dir)
	}
	if req.Identity.ArtifactCommit != c1 || req.Identity.ArtifactDigest != b1.Descriptor.Digest || req.Identity.LabexpVersion == "" {
		t.Fatalf("identity = %+v", req.Identity)
	}
	if run1.ArtifactName != "toy" || run1.ArtifactCommit != c1 || run1.ArtifactDigest != b1.Descriptor.Digest ||
		run1.GitCommit != c1 || run1.LabexpVersion == "" || run1.GitDirty {
		t.Fatalf("run1 = %+v", run1)
	}
	if got := itemCommit(run1); got != c1 {
		t.Fatalf("itemCommit = %q", got)
	}

	// A new pushed commit is built; the next run uses it.
	a.toy.write("sub/note.txt", "v2\n")
	c2 := a.toy.push("two")
	a.sync()
	exp, err := a.st.GetExperiment(a.ctx, mustSlug(t, "toy"), mustSlug(t, "dst-sweep"))
	if err != nil {
		t.Fatal(err)
	}
	if got := a.eng.currentItemCommit(a.ctx, exp); got != c2 {
		t.Fatalf("currentItemCommit = %q, want %q", got, c2)
	}
	run2, err := a.runNow()
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := a.lst.Lookup("toy", c2)
	if run2.ArtifactCommit != c2 || a.lastCall().Repo.LocalPath != b2.Dir {
		t.Fatalf("run2 = %+v", run2)
	}

	// Replay defaults to the recorded commit's bundle.
	replay1, _, err := a.eng.Replay(a.ctx, run1.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if replay1.ArtifactCommit != c1 || a.lastCall().Repo.LocalPath != b1.Dir {
		t.Fatalf("replay ran %q in %q, want %q in %q", replay1.ArtifactCommit, a.lastCall().Repo.LocalPath, c1, b1.Dir)
	}
	// --current runs the newest bundle.
	cur, _, err := a.eng.ReplayWith(a.ctx, run1.ID, nil, nil, ReplayOptions{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	if cur.ArtifactCommit != c2 {
		t.Fatalf("--current ran %q, want %q", cur.ArtifactCommit, c2)
	}

	// After GC collects the old bundle, replay rebuilds it with the same digest.
	gc, err := a.lst.GC(labstore.GCOptions{Keep: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.lst.Lookup("toy", c1); !errors.Is(err, labstore.ErrNotFound) {
		t.Fatalf("old bundle should be collected: %v (gc %+v)", err, gc)
	}
	replay2, _, err := a.eng.Replay(a.ctx, run1.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if replay2.ArtifactCommit != c1 || replay2.ArtifactDigest != run1.ArtifactDigest {
		t.Fatalf("rebuilt replay = %+v, want commit %s digest %s", replay2, c1, run1.ArtifactDigest)
	}

	// A digest that differs from the recorded one is refused.
	pin := &artifactPin{commit: c1, digest: "sha256:" + strings.Repeat("0", 64)}
	if _, err := a.eng.resolveTurn(a.ctx, mustRepo(t, a), false, pin); !errors.Is(err, ErrArtifactReplay) {
		t.Fatalf("digest mismatch on replay: %v", err)
	}
}

func mustRepo(t *testing.T, a *artifactEnv) domain.Repo {
	t.Helper()
	r, err := a.st.GetRepoByID(a.ctx, a.repoID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestArtifactTamperedBundleIsInfraError(t *testing.T) {
	a := newArtifactEnv(t)
	c1 := tgit(t, a.toy.work, "rev-parse", "HEAD")
	b1, _ := a.lst.Lookup("toy", c1)
	if err := labstore.RestoreWrite(b1.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b1.Dir, "sub", "note.txt"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	run, err := a.runNow()
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != domain.RunInfraError || run.FailureFingerprint != FingerprintArtifactMismatch {
		t.Fatalf("run = status %s fp %q", run.Status, run.FailureFingerprint)
	}
	if len(a.fr.Calls()) != 0 {
		t.Fatal("a tampered bundle must not be executed")
	}
	if run.ArtifactCommit != c1 {
		t.Fatalf("refused run lost its identity: %+v", run)
	}
	data, err := os.ReadFile(filepath.Join(run.ArtifactDir, "result.json"))
	if err != nil || !strings.Contains(string(data), FingerprintArtifactMismatch) || !strings.Contains(string(data), c1) {
		t.Fatalf("result.json: %v\n%s", err, data)
	}
	if m, err := os.ReadFile(filepath.Join(run.ArtifactDir, "manifest.json")); err != nil || !strings.Contains(string(m), "artifact_digest") {
		t.Fatalf("manifest.json: %v\n%s", err, m)
	}
}

func TestArtifactUnavailableSkipsTurnWithRateLimitedEvent(t *testing.T) {
	eng, st, _, _, _, clk := newTestHarness(t, nil)
	ctx := context.Background()
	m := sampleManifest("toy", "")
	m.Repo.Artifact = "toy"
	m.Repo.ArtifactStore = filepath.Join(t.TempDir(), "empty-store")
	if _, err := eng.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		rep, err := eng.RefillContinuous(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Enqueued) != 0 {
			t.Fatalf("enqueued %d items with no artifact", len(rep.Enqueued))
		}
	}
	count := func() int {
		evs, err := st.ListEvents(ctx, store.EventFilter{EventType: "artifact.unavailable"})
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	if n := count(); n != 1 {
		t.Fatalf("want 1 rate-limited event, got %d", n)
	}
	clk.Advance(artifactUnavailableEvery + 1)
	if _, err := eng.RefillContinuous(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("event should repeat after the window, got %d", n)
	}
	// A foreground run is refused without creating a row.
	_, _, err := eng.RunNow(ctx, RunNowOpts{RepoSlug: mustSlug(t, "toy"), ExpSlug: mustSlug(t, "dst-sweep")})
	if !errors.Is(err, ErrArtifactUnavailable) {
		t.Fatalf("RunNow err = %v", err)
	}
	runs, _ := st.ListRuns(ctx, store.RunFilter{})
	if len(runs) != 0 {
		t.Fatalf("no run should exist, got %d", len(runs))
	}
}

func TestDirtyCheckoutIdentity(t *testing.T) {
	toy := newToyRepo(t)
	toy.push("one")
	eng, st, fr, _, _, _ := newTestHarness(t, nil)
	ctx := context.Background()
	if _, err := eng.ApplyManifest(ctx, sampleManifest("toy", toy.work)); err != nil {
		t.Fatal(err)
	}
	repo, err := st.GetRepoBySlug(ctx, mustSlug(t, "toy"))
	if err != nil {
		t.Fatal(err)
	}

	// Clean checkout: no refusal, not dirty.
	tn, err := eng.resolveTurn(ctx, repo, true, nil)
	if err != nil || tn.refusal != nil || tn.identity.GitDirty || tn.identity.LabexpVersion == "" {
		t.Fatalf("clean: %+v %v", tn, err)
	}

	toy.write("sub/note.txt", "edited\n")
	// The daemon refuses a dirty checkout.
	tn, err = eng.resolveTurn(ctx, repo, true, nil)
	if err != nil || tn.refusal == nil || tn.refusal.fingerprint != FingerprintDirtyCheckout || !tn.identity.GitDirty || !strings.HasPrefix(tn.identity.GitStatusDigest, "sha256:") {
		t.Fatalf("daemon dirty: %+v %v", tn, err)
	}
	// Foreground only warns, and records the dirt.
	run, _, err := eng.RunNow(ctx, RunNowOpts{RepoSlug: mustSlug(t, "toy"), ExpSlug: mustSlug(t, "dst-sweep")})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != domain.RunPassed || !run.GitDirty || run.GitStatusDigest == "" || len(fr.Calls()) != 1 {
		t.Fatalf("foreground dirty run = %+v", run)
	}
	// A queue-dispatched run of a dirty checkout is infra_error / dirty_checkout.
	before := len(fr.Calls())
	var wg sync.WaitGroup
	workerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.pollOnce(ctx, workerCtx, &wg)
	wg.Wait()
	runs, err := st.ListRuns(ctx, store.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var refused *domain.Run
	for i := range runs {
		if runs[i].QueueItemID != nil {
			refused = &runs[i]
		}
	}
	if refused == nil {
		t.Fatalf("daemon produced no run: %+v", runs)
	}
	if refused.Status != domain.RunInfraError || refused.FailureFingerprint != FingerprintDirtyCheckout || !refused.GitDirty {
		t.Fatalf("daemon run = %+v", *refused)
	}
	if len(fr.Calls()) != before {
		t.Fatal("daemon executed a dirty checkout")
	}
}

func TestRepoArtifactAndLocalPathAreExclusive(t *testing.T) {
	m := sampleManifest("toy", "/tmp/x")
	m.Repo.Artifact = "toy"
	if _, _, err := m.ToDomain(); err == nil {
		t.Fatal("both artifact and localPath must be rejected")
	}
	m = sampleManifest("toy", "")
	if _, _, err := m.ToDomain(); err == nil {
		t.Fatal("a local item with neither must be rejected (V9)")
	}
	m.Repo.Artifact = "Bad Name"
	if _, _, err := m.ToDomain(); err == nil {
		t.Fatal("invalid artifact name must be rejected")
	}
	m.Repo.Artifact = "toy"
	if _, _, err := m.ToDomain(); err != nil {
		t.Fatalf("artifact only: %v", err)
	}
}
