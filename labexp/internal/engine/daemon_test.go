package engine

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
}

func TestDaemonContinuousRefillExecutionAndTelemetry(t *testing.T) {
	var runCount atomic.Int32
	eng, st, _, em, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		runCount.Add(1)
		exit := 0
		var passed int64 = 1
		if req.SeedCount != nil {
			passed = *req.SeedCount
		}
		now := time.Now().UTC()
		return runner.Result{
			Status:   domain.RunPassed,
			ExitCode: &exit,
			Parsed:   domain.ParseResult{SeedsPassed: passed},
			Resource: domain.RunResource{
				RunID:        req.RunID,
				WallMS:       50,
				CPUUserMS:    30,
				CPUSysMS:     10,
				PeakRSSBytes: 32 * 1024 * 1024,
				RecordedAt:   now,
			},
			StartedAt:  now,
			FinishedAt: now.Add(50 * time.Millisecond),
		}, nil
	})
	// Use real clock for daemon timing.
	eng.SetClock(nil)
	st.SetClock(nil)

	ctx := context.Background()
	m := sampleManifest("object-store", t.TempDir())
	m.Experiments[0].DefaultChunkSize = 5
	m.Experiments[0].MinChunkSize = 5
	m.Experiments[0].MaxChunkSize = 5
	m.Experiments[0].Continuous.TargetSeeds = 15 // 3 chunks: 1..5, 6..10, 11..15
	if _, err := eng.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}

	dctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- eng.RunDaemon(dctx)
	}()

	// Concurrent RunDaemon must return ErrAlreadyRunning.
	waitUntil(t, 2*time.Second, "daemon running", func() bool {
		return eng.daemonRunning.Load()
	})
	if err := eng.RunDaemon(dctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}

	// Wait until all 15 seeds (3 chunks) complete and cursor reaches 16.
	waitUntil(t, 5*time.Second, "continuous target reached", func() bool {
		exp, err := eng.GetExperiment(ctx, domain.MustSlug("object-store"), domain.MustSlug("dst-sweep"))
		if err != nil {
			return false
		}
		runs, err := eng.ListRuns(ctx, store.RunFilter{Status: domain.RunPassed})
		return err == nil && exp.SeedCursor == 16 && len(runs) == 3
	})

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunDaemon returned error: %v", err)
	}

	if got := runCount.Load(); got != 3 {
		t.Fatalf("expected exactly 3 runs for 15 seeds in chunks of 5, got %d", got)
	}

	// Verify heartbeat and scheduler snapshots were emitted.
	emRuns, scheds, hbs, flushes := em.Stats()
	if len(emRuns) != 3 {
		t.Fatalf("expected 3 telemetry run records, got %d", len(emRuns))
	}
	if len(scheds) == 0 || len(hbs) == 0 || flushes == 0 {
		t.Fatalf("expected daemon telemetry: scheds=%d hbs=%d flushes=%d", len(scheds), len(hbs), flushes)
	}
}

func TestDaemonLeaseRenewalAndGracefulShutdownNoLeaks(t *testing.T) {
	started := make(chan int64, 4)
	release := make(chan struct{})

	eng, st, _, em, _, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		started <- req.RunID
		select {
		case <-ctx.Done():
			now := time.Now().UTC()
			return runner.Result{
				Status: domain.RunCanceled,
				Signal: "SIGTERM",
				Resource: domain.RunResource{
					RunID:      req.RunID,
					WallMS:     100,
					RecordedAt: now,
				},
				StartedAt:  now,
				FinishedAt: now,
			}, nil
		case <-release:
			exit := 0
			now := time.Now().UTC()
			return runner.Result{
				Status:   domain.RunPassed,
				ExitCode: &exit,
				Parsed:   domain.ParseResult{SeedsPassed: 1},
				Resource: domain.RunResource{
					RunID:      req.RunID,
					WallMS:     100,
					RecordedAt: now,
				},
				StartedAt:  now,
				FinishedAt: now,
			}, nil
		}
	})
	eng.SetClock(nil)
	st.SetClock(nil)
	// Short lease TTL so renewal triggers rapidly during the in-flight run.
	eng.cfg.LeaseTTL = 180 * time.Millisecond
	eng.cfg.PollInterval = 25 * time.Millisecond
	eng.cfg.HeartbeatInterval = 50 * time.Millisecond

	ctx := context.Background()
	m := sampleManifest("object-store", t.TempDir())
	m.Experiments[0].Continuous.Enabled = false
	if _, err := eng.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}

	// Enqueue 1 item via GoalOnce campaign.
	_, items, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		GoalType: domain.GoalOnce,
	})
	if err != nil || len(items) != 1 {
		t.Fatalf("CreateCampaign: len=%d err=%v", len(items), err)
	}

	runtime.GC()
	baseGoroutines := runtime.NumGoroutine()

	dctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- eng.RunDaemon(dctx)
	}()

	// Wait for worker to start executing.
	var activeRunID int64
	select {
	case activeRunID = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}

	// Snapshot must show active run consuming CPU/RAM while running.
	waitUntil(t, 2*time.Second, "snapshot shows active run", func() bool {
		snap := eng.Snapshot()
		return len(snap.ActiveRuns) == 1 && snap.ActiveRuns[0].RunID == activeRunID && snap.ActiveCPU > 0
	})

	// Wait for at least one lease renewal event to be persisted in SQLite.
	waitUntil(t, 3*time.Second, "lease renewal persisted", func() bool {
		evs, err := st.ListEvents(ctx, store.EventFilter{
			EntityType: "queue_item",
			EntityID:   items[0].ID,
			EventType:  "queue.lease_renewed",
		})
		return err == nil && len(evs) >= 1
	})

	// Trigger graceful shutdown while run is in-flight!
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunDaemon shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunDaemon did not shut down cleanly")
	}

	// Verify the in-flight run was finalized as canceled (NOT left stuck in 'running').
	run, rr, err := eng.GetRun(ctx, activeRunID)
	if err != nil || run.Status != domain.RunCanceled || rr == nil {
		t.Fatalf("expected finalized canceled run with resource, got status=%s rr=%v err=%v", run.Status, rr, err)
	}
	qi, err := st.GetQueueItem(ctx, items[0].ID)
	if err != nil || qi.Status != domain.QueueDone {
		t.Fatalf("expected queue item done after drain, got status=%s err=%v", qi.Status, err)
	}

	// Telemetry was flushed on shutdown.
	_, _, _, flushes := em.Stats()
	if flushes == 0 {
		t.Fatal("expected telemetry flush on shutdown")
	}

	// Verify zero goroutine leaks (allow tiny runtime background jitter).
	waitUntil(t, 2*time.Second, "goroutines return to baseline", func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseGoroutines+2
	})
}

func TestDaemonHostGuardBlocksNewWithoutKillingActive(t *testing.T) {
	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	var executions atomic.Int32

	eng, st, _, _, hr, _ := newTestHarness(t, func(ctx context.Context, req runner.Request) (runner.Result, error) {
		n := executions.Add(1)
		if n == 1 {
			firstStarted <- struct{}{}
			select {
			case <-ctx.Done():
				return runner.Result{Status: domain.RunCanceled}, nil
			case <-releaseFirst:
			}
		}
		exit := 0
		now := time.Now().UTC()
		return runner.Result{
			Status:   domain.RunPassed,
			ExitCode: &exit,
			Parsed:   domain.ParseResult{SeedsPassed: 1},
			Resource: domain.RunResource{
				RunID:      req.RunID,
				WallMS:     20,
				RecordedAt: now,
			},
			StartedAt:  now,
			FinishedAt: now,
		}, nil
	})
	eng.SetClock(nil)
	st.SetClock(nil)
	eng.cfg.PollInterval = 25 * time.Millisecond
	eng.cfg.MaxConcurrentRuns = 2

	ctx := context.Background()
	m := sampleManifest("object-store", t.TempDir())
	m.Experiments[0].Continuous.Enabled = false
	if _, err := eng.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}

	// Start with item 1 only.
	_, _, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		Slug:     domain.MustSlug("camp-one"),
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		GoalType: domain.GoalOnce,
	})
	if err != nil {
		t.Fatal(err)
	}

	dctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- eng.RunDaemon(dctx) }()

	// Wait for item 1 to be running.
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first run never started")
	}

	// Now spike host load above MaxLoad1m and enqueue item 2.
	hr.Set(hostguard.Reading{
		Load1m:     12.5,
		MemAvailMB: 8192,
		DiskFreeGB: 60,
		SampledAt:  time.Now().UTC(),
	}, nil)

	_, items2, err := eng.CreateCampaign(ctx, CreateCampaignOpts{
		Slug:     domain.MustSlug("camp-two"),
		RepoSlug: domain.MustSlug("object-store"),
		ExpSlug:  domain.MustSlug("dst-sweep"),
		GoalType: domain.GoalOnce,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until hostguard blocks at least once and records budget-throttled event.
	waitUntil(t, 2*time.Second, "hostguard throttles dispatch", func() bool {
		snap := eng.Snapshot()
		if snap.HostDecision.Allowed || snap.Rejected == 0 {
			return false
		}
		evs, err := st.ListEvents(ctx, store.EventFilter{EventType: EventTypeBudgetThrottled})
		if err != nil {
			t.Fatal(err)
		}
		return len(evs) > 0
	})

	// Item 2 must NOT have been dispatched yet, and item 1 must STILL be alive (not killed!).
	if executions.Load() != 1 {
		t.Fatalf("item 2 must not dispatch while hostguard blocks: executions=%d", executions.Load())
	}
	qi2, err := st.GetQueueItem(ctx, items2[0].ID)
	if err != nil || qi2.Status != domain.QueueQueued {
		t.Fatalf("expected item 2 to stay queued, got %s err=%v", qi2.Status, err)
	}

	// Release item 1 -> it must complete as RunPassed (proving hostguard never killed it).
	close(releaseFirst)
	waitUntil(t, 2*time.Second, "first run passed", func() bool {
		runs, err := eng.ListRuns(ctx, store.RunFilter{Status: domain.RunPassed})
		return err == nil && len(runs) == 1
	})

	// Clear host pressure -> item 2 now dispatches and completes!
	hr.Set(hostguard.Reading{
		Load1m:     1.0,
		MemAvailMB: 8192,
		DiskFreeGB: 60,
		SampledAt:  time.Now().UTC(),
	}, nil)
	waitUntil(t, 2*time.Second, "second run passed after pressure clears", func() bool {
		runs, err := eng.ListRuns(ctx, store.RunFilter{Status: domain.RunPassed})
		return err == nil && len(runs) == 2
	})

	// Verify bounded campaign auto-completed once worker finishes finalizing queue item.
	waitUntil(t, 2*time.Second, "camp-two auto-completed", func() bool {
		c2, err := eng.GetCampaign(ctx, domain.MustSlug("camp-two"))
		return err == nil && c2.Status == domain.CampaignCompleted
	})

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunDaemon shutdown error: %v", err)
	}
}
