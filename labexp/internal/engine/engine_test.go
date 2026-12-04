package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

// ---- Test Fakes ----

type fakeRunner struct {
	backend domain.Backend
	mu      sync.Mutex
	calls   []runner.Request
	fn      func(ctx context.Context, req runner.Request) (runner.Result, error)
}

func newFakeRunner(backend domain.Backend, fn func(ctx context.Context, req runner.Request) (runner.Result, error)) *fakeRunner {
	return &fakeRunner{backend: backend, fn: fn}
}

func (f *fakeRunner) Backend() domain.Backend { return f.backend }

func (f *fakeRunner) Execute(ctx context.Context, req runner.Request) (runner.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	exitCode := 0
	var seedsPassed int64 = 1
	if req.SeedCount != nil {
		seedsPassed = *req.SeedCount
	}
	now := time.Now().UTC()
	return runner.Result{
		Status:   domain.RunPassed,
		ExitCode: &exitCode,
		Parsed: domain.ParseResult{
			SeedsPassed: seedsPassed,
		},
		Resource: domain.RunResource{
			RunID:        req.RunID,
			WallMS:       250,
			CPUUserMS:    150,
			CPUSysMS:     50,
			PeakRSSBytes: 64 * 1024 * 1024,
			RecordedAt:   now,
		},
		StartedAt:  now,
		FinishedAt: now.Add(250 * time.Millisecond),
	}, nil
}

func (f *fakeRunner) Calls() []runner.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]runner.Request, len(f.calls))
	copy(out, f.calls)
	return out
}

type fakeHostReader struct {
	mu      sync.Mutex
	reading hostguard.Reading
	err     error
}

func newFakeHostReader(r hostguard.Reading) *fakeHostReader {
	return &fakeHostReader{reading: r}
}

func (f *fakeHostReader) Set(r hostguard.Reading, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reading = r
	f.err = err
}

func (f *fakeHostReader) Read(ctx context.Context) (hostguard.Reading, error) {
	if err := ctx.Err(); err != nil {
		return hostguard.Reading{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reading, f.err
}

type fakeEmitter struct {
	mu          sync.Mutex
	runs        []telemetry.RunRecord
	schedulers  []telemetry.SchedulerSnapshot
	heartbeats  []string
	flushCount  int
	failNextErr error
}

func (e *fakeEmitter) RecordRun(_ context.Context, rec telemetry.RunRecord) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failNextErr != nil {
		return e.failNextErr
	}
	if err := rec.Validate(); err != nil {
		return err
	}
	e.runs = append(e.runs, rec)
	return nil
}

func (e *fakeEmitter) RecordScheduler(_ context.Context, snap telemetry.SchedulerSnapshot) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failNextErr != nil {
		return e.failNextErr
	}
	if err := snap.Validate(); err != nil {
		return err
	}
	e.schedulers = append(e.schedulers, snap)
	return nil
}

func (e *fakeEmitter) RecordHeartbeat(_ context.Context, instance string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failNextErr != nil {
		return e.failNextErr
	}
	e.heartbeats = append(e.heartbeats, instance)
	return nil
}

func (e *fakeEmitter) Flush(_ context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failNextErr != nil {
		return e.failNextErr
	}
	e.flushCount++
	return nil
}

func (e *fakeEmitter) Close(_ context.Context) error { return nil }

func (e *fakeEmitter) Stats() (runs []telemetry.RunRecord, scheds []telemetry.SchedulerSnapshot, hbs []string, flushes int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	runs = append([]telemetry.RunRecord{}, e.runs...)
	scheds = append([]telemetry.SchedulerSnapshot{}, e.schedulers...)
	hbs = append([]string{}, e.heartbeats...)
	return runs, scheds, hbs, e.flushCount
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock(t time.Time) *testClock { return &testClock{t: t.UTC()} }
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t.UTC()
}

func newTestHarness(t *testing.T, fn func(ctx context.Context, req runner.Request) (runner.Result, error)) (*Engine, *store.Store, *fakeRunner, *fakeEmitter, *fakeHostReader, *testClock) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "labexp.db")
	artRoot := filepath.Join(dir, "artifacts")

	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	clk := newTestClock(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))
	st.SetClock(clk.Now)

	fr := newFakeRunner(domain.BackendLocal, fn)
	em := &fakeEmitter{}
	hr := newFakeHostReader(hostguard.Reading{
		Load1m:     1.0,
		MemAvailMB: 8192,
		DiskFreeGB: 60,
		SampledAt:  clk.Now(),
	})
	guard, err := hostguard.New(hostguard.DefaultLimits(), hr)
	if err != nil {
		t.Fatalf("hostguard.New: %v", err)
	}

	eng, err := New(Config{
		ArtifactRoot:            artRoot,
		Budget:                  domain.Budget{CPUMillis: 2000, MemoryMB: 2048},
		MaxConcurrentRuns:       4,
		LeaseTTL:                2 * time.Minute,
		PollInterval:            50 * time.Millisecond,
		HeartbeatInterval:       100 * time.Millisecond,
		ConsecutiveFailureLimit: 3,
		ProfileWindow:           30,
		InstanceID:              "test-node",
		AgingWeightPerMin:       1.0,
	}, st, map[domain.Backend]runner.Runner{
		domain.BackendLocal: fr,
	}, em, guard, nil)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	eng.SetClock(clk.Now)
	return eng, st, fr, em, hr, clk
}

func sampleManifest(repoSlug, localPath string) config.Manifest {
	return config.Manifest{
		APIVersion: config.APIVersionV1,
		Repo: config.RepoInput{
			Slug:       repoSlug,
			GitURL:     "https://example.invalid/" + repoSlug,
			LocalPath:  localPath,
			DefaultRef: "main",
		},
		Experiments: []config.ExperimentInput{
			{
				Slug:              "dst-sweep",
				Kind:              string(domain.KindDST),
				Backend:           string(domain.BackendLocal),
				SeedMode:          string(domain.SeedModeRange),
				DefaultChunkSize:  10,
				MinChunkSize:      2,
				MaxChunkSize:      100,
				TargetDurationSec: 60,
				Command: &config.CommandInput{
					Argv:   []string{"echo", "{{.SeedBase}}", "{{.SeedCount}}"},
					Parser: string(domain.ParserExitCode),
				},
				Resources: config.ResourceInput{
					EstCPUMillis: 500,
					EstMemoryMB:  256,
					MaxMemoryMB:  512,
					TimeoutSec:   120,
				},
				Continuous: config.ContinuousInput{
					Enabled:     true,
					Priority:    50,
					TargetSeeds: 100,
				},
			},
		},
	}
}

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

// ---- Unit & Specification Tests ----

func TestNewValidationAndDefaults(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := New(Config{ArtifactRoot: dir}, nil, nil, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for nil store, got %v", err)
	}
	if _, err := New(Config{}, st, nil, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty ArtifactRoot, got %v", err)
	}
	if _, err := New(Config{ArtifactRoot: dir, MaxConcurrentRuns: -1}, st, nil, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for negative MaxConcurrentRuns, got %v", err)
	}
	if _, err := New(Config{ArtifactRoot: dir, AgingWeightPerMin: -0.5}, st, nil, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for negative AgingWeightPerMin, got %v", err)
	}
	// Runner backend mismatch rejected.
	if _, err := New(Config{ArtifactRoot: dir}, st, map[domain.Backend]runner.Runner{
		domain.BackendK8s: newFakeRunner(domain.BackendLocal, nil),
	}, nil, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for runner backend mismatch, got %v", err)
	}

	eng, err := New(Config{ArtifactRoot: dir}, st, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("New with defaults failed: %v", err)
	}
	cfg := eng.Config()
	if cfg.Budget.CPUMillis != DefaultBudgetCPUMillis || cfg.Budget.MemoryMB != DefaultBudgetMemoryMB {
		t.Fatalf("unexpected default budget: %+v", cfg.Budget)
	}
	if cfg.MaxConcurrentRuns != DefaultMaxConcurrentRuns || cfg.LeaseTTL != DefaultLeaseTTL ||
		cfg.PollInterval != DefaultPollInterval || cfg.HeartbeatInterval != DefaultHeartbeatInterval ||
		cfg.ConsecutiveFailureLimit != DefaultConsecutiveFailureLimit || cfg.ProfileWindow != DefaultProfileWindow {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestRegistryManifestAndGitSync(t *testing.T) {
	eng, st, _, _, _, _ := newTestHarness(t, nil)
	ctx := context.Background()

	// Create a real local bare git repo + clone (100% offline).
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "origin.git")
	cloneDir := filepath.Join(tmp, "work")
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "--bare", bareDir)
	runGit("clone", bareDir, cloneDir)
	if err := os.WriteFile(filepath.Join(cloneDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("-C", cloneDir, "add", "README.md")
	runGit("-C", cloneDir, "commit", "-m", "init")
	runGit("-C", cloneDir, "push", "origin", "HEAD")

	// Apply manifest from YAML file.
	m := sampleManifest("object-store", cloneDir)
	yamlBytes, err := config.EncodeYAML(m)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(tmp, "manifest.yaml")
	if err := os.WriteFile(manifestPath, yamlBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	applied, err := eng.ApplyManifestFile(ctx, manifestPath)
	if err != nil {
		t.Fatalf("ApplyManifestFile: %v", err)
	}
	if applied.Repo.Slug != domain.MustSlug("object-store") || len(applied.Experiments) != 1 {
		t.Fatalf("unexpected ApplyResult: %+v", applied)
	}

	// Advance seed cursor and re-apply manifest -> cursor must be monotonically preserved.
	if _, err := st.AdvanceSeedCursor(ctx, applied.Experiments[0].ID, 25); err != nil {
		t.Fatal(err)
	}
	reapplied, err := eng.ApplyManifest(ctx, m)
	if err != nil {
		t.Fatalf("re-apply manifest: %v", err)
	}
	if reapplied.Experiments[0].SeedCursor != 26 {
		t.Fatalf("expected seed_cursor preserved at 26, got %d", reapplied.Experiments[0].SeedCursor)
	}

	// SyncRepo runs git fetch --prune and records metadata.
	synced, err := eng.SyncRepo(ctx, domain.MustSlug("object-store"))
	if err != nil {
		t.Fatalf("SyncRepo: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(synced.MetadataJSON, &meta); err != nil {
		t.Fatalf("unmarshal metadata: %v", err)
	}
	if meta["git_repo"] != true || meta["head_commit"] == "" || meta["last_synced_at"] == "" {
		t.Fatalf("expected git metadata after sync, got %+v", meta)
	}

	// Registry queries and enable/disable.
	repos, err := eng.ListRepos(ctx)
	if err != nil || len(repos) != 1 {
		t.Fatalf("ListRepos: len=%d err=%v", len(repos), err)
	}
	gotRepo, err := eng.GetRepo(ctx, domain.MustSlug("object-store"))
	if err != nil || gotRepo.ID != applied.Repo.ID {
		t.Fatalf("GetRepo: %+v err=%v", gotRepo, err)
	}
	if err := eng.SetExperimentEnabled(ctx, domain.MustSlug("object-store"), domain.MustSlug("dst-sweep"), false); err != nil {
		t.Fatalf("SetExperimentEnabled: %v", err)
	}
	exp, err := eng.GetExperiment(ctx, domain.MustSlug("object-store"), domain.MustSlug("dst-sweep"))
	if err != nil || exp.Enabled {
		t.Fatalf("expected disabled experiment, got enabled=%v err=%v", exp.Enabled, err)
	}
	// paused_failures counts quarantined items, not operator-disabled ones.
	if snap := eng.Snapshot(); snap.PausedExperiments != 0 {
		t.Fatalf("operator-disabled item must not count as paused: got %d", snap.PausedExperiments)
	}
	if _, err := eng.QuarantineExperiment(ctx, domain.MustSlug("object-store"), domain.MustSlug("dst-sweep"), "test"); err != nil {
		t.Fatalf("QuarantineExperiment: %v", err)
	}
	if snap := eng.Snapshot(); snap.PausedExperiments != 1 || len(snap.QuarantineGauges) != 1 || !snap.QuarantineGauges[0].Quarantined {
		t.Fatalf("expected one quarantined item in snapshot, got %+v", snap)
	}

	// Read-only SQL Query.
	qres, err := eng.Query(ctx, "SELECT slug FROM repos", 10, 2*time.Second)
	if err != nil || len(qres.Rows) != 1 || qres.Rows[0][0] != "object-store" {
		t.Fatalf("Query unexpected result: %+v err=%v", qres, err)
	}
}

func TestRunNowProfileTelemetryAndReplay(t *testing.T) {
	var callNum atomic.Int32
	var clk *testClock
	var eng *Engine
	var st *store.Store
	var fr *fakeRunner
	var em *fakeEmitter
	eng, st, fr, em, _, clk = newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		n := callNum.Add(1)
		if req.LogStream != nil {
			_, _ = req.LogStream.Write([]byte("streaming log line\n"))
		}
		exit := 0
		status := domain.RunPassed
		fp := ""
		passed := int64(0)
		failed := int64(0)
		if req.SeedCount != nil {
			passed = *req.SeedCount
		}
		if n == 2 {
			exit = 1
			status = domain.RunFailed
			fp = "panic:invariant-e7"
			passed = 0
			failed = 1
		}
		started := clk.Now()
		finished := started.Add(4 * time.Second)
		return runner.Result{
			Status:   status,
			ExitCode: &exit,
			Parsed: domain.ParseResult{
				SeedsPassed:        passed,
				SeedsFailed:        failed,
				FailureFingerprint: fp,
				ReplayCmd:          fmt.Sprintf("echo %d 1", *req.SeedBase),
			},
			Resource: domain.RunResource{
				RunID:        req.RunID,
				WallMS:       4000,
				CPUUserMS:    3000,
				CPUSysMS:     500,
				PeakRSSBytes: 200 * 1024 * 1024,
				RecordedAt:   finished,
			},
			StartedAt:  started,
			FinishedAt: finished,
		}, nil
	})
	ctx := context.Background()

	res, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	exp := res.Experiments[0]

	var stream bytes.Buffer
	run1, rr1, err := eng.RunNow(ctx, RunNowOpts{
		RepoSlug:  domain.MustSlug("object-store"),
		ExpSlug:   domain.MustSlug("dst-sweep"),
		SeedBase:  int64Ptr(100),
		SeedCount: int64Ptr(10),
		LogStream: &stream,
	})
	if err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	if run1.Status != domain.RunPassed || run1.SeedsPassed != 10 {
		t.Fatalf("unexpected run1: %+v", run1)
	}
	if rr1.PeakRSSBytes != 200*1024*1024 {
		t.Fatalf("unexpected rr1: %+v", rr1)
	}
	if stream.String() != "streaming log line\n" {
		t.Fatalf("expected log stream output, got %q", stream.String())
	}
	wantArtDir := filepath.Join(eng.Config().ArtifactRoot, "object-store", "dst-sweep", fmt.Sprintf("%d", run1.ID))
	if run1.ArtifactDir != wantArtDir {
		t.Fatalf("artifact dir mismatch: got %q want %q", run1.ArtifactDir, wantArtDir)
	}

	// Verify GetRun returns run + resource.
	gotRun, gotRR, err := eng.GetRun(ctx, run1.ID)
	if err != nil || gotRR == nil || gotRun.ID != run1.ID || gotRR.WallMS != 4000 {
		t.Fatalf("GetRun: %+v %+v err=%v", gotRun, gotRR, err)
	}

	// Verify rolling resource profile was computed and saved.
	prof, err := eng.GetProfile(ctx, exp.ID)
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if prof.SampleCount != 1 || prof.P95PeakRSSBytes != 250*1024*1024 {
		t.Fatalf("unexpected profile: %+v", prof)
	}
	profiles, err := eng.ListProfiles(ctx)
	if err != nil || len(profiles) != 1 {
		t.Fatalf("ListProfiles: len=%d err=%v", len(profiles), err)
	}

	// Verify telemetry RunRecord + Flush emitted.
	emRuns, _, _, flushes := em.Stats()
	if len(emRuns) != 1 || flushes != 1 || emRuns[0].Repo != "object-store" || emRuns[0].SeedsPassed != 10 {
		t.Fatalf("unexpected telemetry: runs=%+v flushes=%d", emRuns, flushes)
	}

	// Second run fails; then Replay with seed override.
	clk.Advance(10 * time.Second)
	run2, _, err := eng.RunNow(ctx, RunNowOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		Seed:     int64Ptr(42),
	})
	if err != nil {
		t.Fatalf("RunNow #2: %v", err)
	}
	if run2.Status != domain.RunFailed || run2.FailureFingerprint != "panic:invariant-e7" {
		t.Fatalf("unexpected run2: %+v", run2)
	}

	clk.Advance(10 * time.Second)
	changed := sampleManifest("object-store", res.Repo.LocalPath)
	changed.Experiments[0].Command.Argv = []string{"another-command"}
	if _, err := eng.ApplyManifest(ctx, changed); err != nil {
		t.Fatal(err)
	}
	replayed, _, err := eng.Replay(ctx, run2.ID, int64Ptr(77), nil)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	calls := fr.Calls()
	if got := calls[len(calls)-1].Experiment.Spec.Command.Argv[0]; got != "echo" {
		t.Fatalf("replay used %q after the manifest changed", got)
	}
	if replayed.Attempt != run2.Attempt+1 {
		t.Fatalf("expected attempt %d, got %d", run2.Attempt+1, replayed.Attempt)
	}
	if replayed.SeedBase == nil || *replayed.SeedBase != 77 || *replayed.SeedCount != 1 {
		t.Fatalf("expected replay seed 77 count 1, got %v %v", replayed.SeedBase, replayed.SeedCount)
	}

	// Verify traceability event run.replayed.
	events, err := st.ListEvents(ctx, store.EventFilter{
		EntityType: "run",
		EntityID:   replayed.ID,
		EventType:  "run.replayed",
	})
	if err != nil || len(events) != 1 {
		t.Fatalf("expected 1 run.replayed event, got %d err=%v", len(events), err)
	}

	// Verify Snapshot counters.
	snap := eng.Snapshot()
	if snap.Accepted != 3 || snap.Processed != 3 || snap.Failed != 1 || len(snap.ActiveRuns) != 0 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if len(fr.Calls()) != 3 {
		t.Fatalf("expected 3 runner calls, got %d", len(fr.Calls()))
	}

	// Telemetry failure must never invert core SLA of RunNow.
	em.mu.Lock()
	em.failNextErr = errors.New("collector unreachable")
	em.mu.Unlock()
	if _, _, err := eng.RunNow(ctx, RunNowOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		Seed:     int64Ptr(99),
	}); err != nil {
		t.Fatalf("telemetry error must not fail RunNow: %v", err)
	}
}

func TestRunNowRunnerErrorFinalizesRunRow(t *testing.T) {
	eng, _, _, _, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		return runner.Result{}, errors.New("disk full writing manifest")
	})
	ctx := context.Background()
	if _, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir())); err != nil {
		t.Fatal(err)
	}

	run, _, err := eng.RunNow(ctx, RunNowOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		Seed:     int64Ptr(1),
	})
	if err == nil {
		t.Fatal("expected error from failing runner")
	}
	if run.Status != domain.RunInfraError {
		t.Fatalf("expected finalized run status infra_error, got %s", run.Status)
	}
	stored, rr, err := eng.GetRun(ctx, run.ID)
	if err != nil || stored.Status != domain.RunInfraError || rr == nil {
		t.Fatalf("expected finalized infra_error run + resource in store, got %+v %+v err=%v", stored, rr, err)
	}

	// Missing backend returns ErrNoRunner.
	if _, _, err := eng.RunNow(ctx, RunNowOpts{
		RepoSlug:        domain.MustSlug("object-store"),
		ExpSlug:         domain.MustSlug("dst-sweep"),
		Seed:            int64Ptr(1),
		BackendOverride: domain.BackendK8s,
	}); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("expected ErrNoRunner, got %v", err)
	}
}

func TestEstimateQueueMemoryRoundsAndClamps(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		want  int
	}{
		{bytesPerMiB, 1},
		{bytesPerMiB + 1, 2},
		{1<<63 - 1, 1<<31 - 1},
	} {
		_, got, _ := estimateQueueResources(domain.Experiment{}, domain.ResourceProfile{
			SampleCount: 1, P95PeakRSSBytes: tc.bytes,
		}, true, nil)
		if got != tc.want {
			t.Errorf("estimate for %d bytes = %d MiB, want %d MiB", tc.bytes, got, tc.want)
		}
	}
}

func TestCampaignExpansionLifecycleAndPlanQueue(t *testing.T) {
	eng, st, _, _, _, _ := newTestHarness(t, nil)
	ctx := context.Background()

	res, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	exp := res.Experiments[0]

	// Seed a learned resource profile with RecommendedChunkSize=4 and 400m CPU / 512 MiB RAM.
	if _, err := st.UpsertResourceProfile(ctx, domain.ResourceProfile{
		ExperimentID:         exp.ID,
		SampleCount:          5,
		P50DurationMS:        5000,
		P90DurationMS:        8000,
		MSPerSeedP90:         2000,
		P95PeakRSSBytes:      512 * 1024 * 1024,
		P95CPUMillis:         400,
		RecommendedChunkSize: 4,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. seed_range expands using learned RecommendedChunkSize=4: [1..10] -> chunks 4, 4, 2.
	camp1, items1, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		RepoSlug:  domain.MustSlug("object-store"),
		ExpSlug:   domain.MustSlug("dst-sweep"),
		GoalType:  domain.GoalSeedRange,
		SeedStart: int64Ptr(1),
		SeedEnd:   int64Ptr(10),
	})
	if err != nil {
		t.Fatalf("CreateCampaign seed_range: %v", err)
	}
	if len(items1) != 3 {
		t.Fatalf("expected 3 chunks (4,4,2), got %d", len(items1))
	}
	if *items1[0].SeedBase != 1 || *items1[0].SeedCount != 4 ||
		*items1[1].SeedBase != 5 || *items1[1].SeedCount != 4 ||
		*items1[2].SeedBase != 9 || *items1[2].SeedCount != 2 {
		t.Fatalf("unexpected chunk boundaries: %+v", items1)
	}
	if items1[0].EstCPUMillis != 400 || items1[0].EstMemMB != 512 {
		t.Fatalf("expected profile estimates (400m, 512MiB), got (%dm, %dMiB)", items1[0].EstCPUMillis, items1[0].EstMemMB)
	}

	// PlanQueue dry-run with tight budget override (800m CPU, 1024 MiB RAM) selects 2 of 3 items without mutating queue.
	tight := domain.Budget{CPUMillis: 800, MemoryMB: 1024}
	plan, err := eng.PlanQueue(ctx, &tight)
	if err != nil {
		t.Fatalf("PlanQueue: %v", err)
	}
	if len(plan.Selected) != 2 || len(plan.Deferred) != 1 || len(plan.Unfittable) != 0 {
		t.Fatalf("unexpected plan: selected=%d deferred=%d unfittable=%d", len(plan.Selected), len(plan.Deferred), len(plan.Unfittable))
	}
	// Verify dry-run did not lease anything.
	queuedAfterPlan, err := eng.ListQueue(ctx, store.QueueFilter{Status: domain.QueueQueued})
	if err != nil || len(queuedAfterPlan) != 3 {
		t.Fatalf("PlanQueue must not mutate queue: got %d queued, err=%v", len(queuedAfterPlan), err)
	}

	// PauseCampaign excludes its items from PlanQueue.
	if _, err := eng.PauseCampaign(ctx, camp1.Slug); err != nil {
		t.Fatalf("PauseCampaign: %v", err)
	}
	pausedPlan, err := eng.PlanQueue(ctx, nil)
	if err != nil || len(pausedPlan.Selected) != 0 {
		t.Fatalf("paused campaign items must not be scheduled: selected=%d err=%v", len(pausedPlan.Selected), err)
	}
	if _, err := eng.ResumeCampaign(ctx, camp1.Slug); err != nil {
		t.Fatalf("ResumeCampaign: %v", err)
	}

	// CancelCampaign cancels queued items.
	canceledCamp, canceledCount, err := eng.CancelCampaign(ctx, camp1.Slug)
	if err != nil || canceledCamp.Status != domain.CampaignCanceled || canceledCount != 3 {
		t.Fatalf("CancelCampaign: status=%s canceled=%d err=%v", canceledCamp.Status, canceledCount, err)
	}

	// 2. seed_count advances experiment cursor and splits cleanly.
	camp2, items2, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		Slug:      domain.MustSlug("count-camp"),
		RepoSlug:  domain.MustSlug("object-store"),
		ExpSlug:   domain.MustSlug("dst-sweep"),
		GoalType:  domain.GoalSeedCount,
		SeedCount: int64Ptr(9),
		ChunkSize: 5,
		Priority:  intPtr(80),
	})
	if err != nil {
		t.Fatalf("CreateCampaign seed_count: %v", err)
	}
	if len(items2) != 2 || *items2[0].SeedBase != 1 || *items2[0].SeedCount != 5 || *items2[1].SeedBase != 6 || *items2[1].SeedCount != 4 {
		t.Fatalf("unexpected seed_count chunks: %+v", items2)
	}
	// A retry with the same slug rolls back the tentative seed reservation.
	_, _, err = eng.CreateCampaign(ctx, CreateCampaignOpts{
		Slug: camp2.Slug, RepoSlug: exp.RepoSlug, ExpSlug: exp.Slug,
		GoalType: domain.GoalSeedCount, SeedCount: int64Ptr(9),
	})
	if !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("duplicate campaign: %v", err)
	}
	updatedExp, err := eng.GetExperiment(ctx, domain.MustSlug("object-store"), domain.MustSlug("dst-sweep"))
	if err != nil || updatedExp.SeedCursor != 10 {
		t.Fatalf("expected seed_cursor=10 after seed_count=9, got %d err=%v", updatedExp.SeedCursor, err)
	}
	gotCamp2, err := eng.GetCampaign(ctx, camp2.Slug)
	if err != nil || gotCamp2.ID != camp2.ID {
		t.Fatalf("GetCampaign: %+v err=%v", gotCamp2, err)
	}

	// CancelQueueItem cancels one item.
	if err := eng.CancelQueueItem(ctx, items2[1].ID); err != nil {
		t.Fatalf("CancelQueueItem: %v", err)
	}

	// 3. once & duration & continuous campaigns.
	_, onceItems, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		GoalType: domain.GoalOnce,
	})
	if err != nil || len(onceItems) != 1 {
		t.Fatalf("GoalOnce: len=%d err=%v", len(onceItems), err)
	}
	_, durItems, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		GoalType: domain.GoalDuration,
		Duration: 90 * time.Second,
	})
	if err != nil || len(durItems) != 1 || *durItems[0].DurationSec != 90 {
		t.Fatalf("GoalDuration: items=%+v err=%v", durItems, err)
	}
	_, contItems, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		RepoSlug:    domain.MustSlug("object-store"),
		ExpSlug:     domain.MustSlug("dst-sweep"),
		GoalType:    domain.GoalContinuous,
		TargetSeeds: 500,
	})
	if err != nil || len(contItems) != 0 {
		t.Fatalf("GoalContinuous should not eagerly expand: len=%d err=%v", len(contItems), err)
	}

	allCamps, err := eng.ListCampaigns(ctx, store.CampaignFilter{})
	if err != nil || len(allCamps) != 5 {
		t.Fatalf("ListCampaigns: len=%d err=%v", len(allCamps), err)
	}
}

func TestGCRetentionUniqueFailurePreservationAndBackupHook(t *testing.T) {
	eng, st, _, _, _, clk := newTestHarness(t, nil)
	ctx := context.Background()

	res, err := eng.ApplyManifest(ctx, sampleManifest("object-store", t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	exp := res.Experiments[0]

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	clk.Set(now)

	makeRunOnDisk := func(ageDays int, status domain.RunStatus, fp string, logBytes int) domain.Run {
		t.Helper()
		ts := now.Add(-time.Duration(ageDays) * 24 * time.Hour)
		artDir := filepath.Join(eng.Config().ArtifactRoot, "object-store", "dst-sweep", fmt.Sprintf("r-%d-%s-%d", ageDays, status, time.Now().UnixNano()))
		if err := os.MkdirAll(filepath.Join(artDir, "artifacts"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "manifest.json"), []byte(`{"schema_version":"labexp/v1"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "result.json"), []byte(`{"status":"`+string(status)+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "stdout.log"), bytes.Repeat([]byte("a"), logBytes), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "stderr.log"), bytes.Repeat([]byte("b"), logBytes/2), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "artifacts", "dump.bin"), bytes.Repeat([]byte("c"), logBytes), 0o644); err != nil {
			t.Fatal(err)
		}

		r, err := st.CreateRun(ctx, domain.Run{
			ExperimentID: exp.ID,
			Attempt:      1,
			Backend:      domain.BackendLocal,
			Argv:         []string{"echo"},
			Status:       domain.RunRunning,
			ArtifactDir:  artDir,
			StartedAt:    ts,
		})
		if err != nil {
			t.Fatal(err)
		}
		fin, err := st.FinishRun(ctx, store.RunFinishUpdate{
			RunID:              r.ID,
			Status:             status,
			FailureFingerprint: fp,
			FinishedAt:         ts.Add(time.Second),
			DurationMS:         1000,
		}, domain.RunResource{
			RunID:      r.ID,
			WallMS:     1000,
			RecordedAt: ts.Add(time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		return fin
	}

	oldPass := makeRunOnDisk(20, domain.RunPassed, "", 1000)                 // older than 14d -> prune
	recentPass := makeRunOnDisk(2, domain.RunPassed, "", 1000)               // newer than 14d -> keep
	oldFailDup1 := makeRunOnDisk(120, domain.RunFailed, "fp-dup", 1000)      // older than 90d, 1 of 2 -> backup + prune
	oldFailDup2 := makeRunOnDisk(100, domain.RunFailed, "fp-dup", 1000)      // older than 90d, 2 of 2 (newest) -> PRESERVE!
	oldFailUnique := makeRunOnDisk(150, domain.RunFailed, "fp-unique", 1000) // older than 90d, ONLY 1 -> PRESERVE!
	recentFail := makeRunOnDisk(10, domain.RunFailed, "fp-recent", 1000)     // newer than 90d -> keep

	// DryRun must not delete files or invoke BackupHook.
	var backupCalls []string
	dryRep, err := eng.GC(ctx, GCOpts{
		DryRun: true,
		BackupHook: func(_ context.Context, dir string) error {
			backupCalls = append(backupCalls, dir)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("GC dry run: %v", err)
	}
	if dryRep.PrunedSuccessRuns != 1 || dryRep.PrunedFailureRuns != 1 || dryRep.PreservedUniqueFailures != 2 {
		t.Fatalf("unexpected dry run report: %+v", dryRep)
	}
	if len(backupCalls) != 0 {
		t.Fatalf("DryRun must not invoke BackupHook, got %v", backupCalls)
	}
	if _, err := os.Stat(filepath.Join(oldPass.ArtifactDir, "stdout.log")); err != nil {
		t.Fatalf("DryRun deleted stdout.log: %v", err)
	}

	// BackupHook failure must abort pruning without deleting files.
	_, err = eng.GC(ctx, GCOpts{
		BackupHook: func(_ context.Context, dir string) error {
			return errors.New("r2 upload failed")
		},
	})
	if err == nil {
		t.Fatal("expected GC error when BackupHook fails")
	}
	if _, err := os.Stat(filepath.Join(oldFailDup1.ArtifactDir, "stdout.log")); err != nil {
		t.Fatalf("failure run must not be pruned when BackupHook fails: %v", err)
	}

	// Real GC with working BackupHook.
	rep, err := eng.GC(ctx, GCOpts{
		BackupHook: func(_ context.Context, dir string) error {
			backupCalls = append(backupCalls, dir)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("GC real run: %v", err)
	}
	// Note: oldPass was already pruned during the failed-backup pass (success runs came earlier in order or same age pass).
	// Verify final disk state invariants strictly!
	// 1. oldPass bulky files removed, manifest.json & result.json & SQLite row preserved.
	for _, removed := range []string{"stdout.log", "stderr.log", "artifacts"} {
		if _, err := os.Stat(filepath.Join(oldPass.ArtifactDir, removed)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s pruned on oldPass, err=%v", removed, err)
		}
	}
	for _, kept := range []string{"manifest.json", "result.json"} {
		if _, err := os.Stat(filepath.Join(oldPass.ArtifactDir, kept)); err != nil {
			t.Fatalf("expected %s preserved on oldPass: %v", kept, err)
		}
	}
	if _, _, err := eng.GetRun(ctx, oldPass.ID); err != nil {
		t.Fatalf("SQLite row for oldPass must be preserved: %v", err)
	}

	// 2. oldFailDup1 backed up and pruned; oldFailDup2 + oldFailUnique + recentFail + recentPass preserved!
	if len(backupCalls) != 1 || backupCalls[0] != oldFailDup1.ArtifactDir {
		t.Fatalf("expected BackupHook called once for oldFailDup1, got %v", backupCalls)
	}
	if _, err := os.Stat(filepath.Join(oldFailDup1.ArtifactDir, "stdout.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected oldFailDup1 stdout.log pruned, err=%v", err)
	}
	for _, preserved := range []domain.Run{oldFailDup2, oldFailUnique, recentFail, recentPass} {
		if _, err := os.Stat(filepath.Join(preserved.ArtifactDir, "stdout.log")); err != nil {
			t.Fatalf("expected run %d (%s) stdout.log preserved: %v", preserved.ID, preserved.FailureFingerprint, err)
		}
	}
	if rep.PreservedUniqueFailures != 2 {
		t.Fatalf("expected 2 preserved unique failures (oldFailDup2 & oldFailUnique), got %d", rep.PreservedUniqueFailures)
	}

	// 3. MaxBytes cap pass prunes recentPass while still NEVER deleting unique failures!
	capRep, err := eng.GC(ctx, GCOpts{MaxBytes: 1})
	if err != nil {
		t.Fatalf("GC MaxBytes cap: %v", err)
	}
	if capRep.PrunedSuccessRuns != 1 {
		t.Fatalf("expected recentPass pruned under MaxBytes=1, got %+v", capRep)
	}
	if _, err := os.Stat(filepath.Join(recentPass.ArtifactDir, "stdout.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected recentPass stdout.log pruned under MaxBytes=1")
	}
	for _, uniqueFail := range []domain.Run{oldFailDup2, oldFailUnique, recentFail} {
		if _, err := os.Stat(filepath.Join(uniqueFail.ArtifactDir, "stdout.log")); err != nil {
			t.Fatalf("unique failure run %d (%s) MUST survive MaxBytes=1: %v", uniqueFail.ID, uniqueFail.FailureFingerprint, err)
		}
	}
}
