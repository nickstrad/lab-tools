package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func openTestStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "labexp.db")
	s, err := Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	now := time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	s.SetClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	// Store a synchronized clock pointer helper? Tests that mutate now run serially
	// or replace SetClock with a mutex-backed clock.
	return s, &now
}

func sampleLocalSpec() domain.ExperimentSpec {
	return domain.ExperimentSpec{
		DefaultChunkSize:  10,
		MinChunkSize:      1,
		MaxChunkSize:      100,
		TargetDurationSec: 240,
		Command: domain.CommandSpec{
			Argv:   []string{"go", "test", "./...", "-json"},
			Env:    map[string]string{"GOMAXPROCS": "1"},
			Parser: domain.ParserGoTestJSON,
		},
		Resources: domain.ResourceSpec{
			EstCPUMillis: 1000,
			EstMemoryMB:  512,
			MaxMemoryMB:  1536,
			TimeoutSec:   900,
		},
		Continuous: domain.ContinuousSpec{
			Enabled:     true,
			Priority:    50,
			TargetSeeds: 1000,
		},
	}
}

func seedRepoAndExp(t *testing.T, s *Store) (domain.Repo, domain.Experiment) {
	t.Helper()
	ctx := WithActor(context.Background(), "test-actor")
	repo, err := s.UpsertRepo(ctx, domain.Repo{
		Slug:       domain.MustSlug("object-store"),
		GitURL:     "https://github.com/nickstrad/object-store",
		LocalPath:  "/tmp/object-store",
		DefaultRef: "main",
	})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	exp, err := s.UpsertExperiment(ctx, domain.Experiment{
		RepoID:     repo.ID,
		Slug:       domain.MustSlug("dst-e1-put-get"),
		Kind:       domain.KindDST,
		Backend:    domain.BackendLocal,
		SeedMode:   domain.SeedModeRange,
		Spec:       sampleLocalSpec(),
		Enabled:    true,
		Priority:   50,
		SeedCursor: 1,
		SeedTarget: 1000,
	})
	if err != nil {
		t.Fatalf("UpsertExperiment: %v", err)
	}
	return repo, exp
}

func TestOpenPragmasAndMigrationIdempotency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "labexp.db")

	s1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	ver, err := s1.SchemaVersion(ctx)
	if err != nil || ver != SchemaLatest() {
		t.Fatalf("SchemaVersion = %d (err=%v), want %d", ver, err, SchemaLatest())
	}

	// Verify pragmas on write connection.
	var journal string
	if err := s1.write.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("journal_mode = %q (err=%v), want wal", journal, err)
	}
	var fk int
	if err := s1.write.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys = %d (err=%v), want 1", fk, err)
	}
	var busy int
	if err := s1.write.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != BusyTimeoutMS {
		t.Fatalf("busy_timeout = %d (err=%v), want %d", busy, err, BusyTimeoutMS)
	}
	var syncMode int
	if err := s1.write.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&syncMode); err != nil || syncMode != 1 {
		t.Fatalf("synchronous = %d (err=%v), want 1 (NORMAL)", syncMode, err)
	}
	var tempStore int
	if err := s1.write.QueryRowContext(ctx, `PRAGMA temp_store`).Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("temp_store = %d (err=%v), want 2 (MEMORY)", tempStore, err)
	}

	// Verify restricted directory (0700) and DB file (0600) permissions.
	dirInfo, err := os.Stat(filepath.Dir(dbPath))
	if err != nil {
		t.Fatalf("stat db dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("db dir perm = %o, want 0700", perm)
	}
	fileInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db file perm = %o, want 0600", perm)
	}

	if err := s1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Re-open must be idempotent.
	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer s2.Close()
	ver2, err := s2.SchemaVersion(ctx)
	if err != nil || ver2 != SchemaLatest() {
		t.Fatalf("second SchemaVersion = %d (err=%v), want %d", ver2, err, SchemaLatest())
	}
}

func TestRepoExperimentCRUDAndSeedCursor(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := WithActor(context.Background(), "cli")

	repo, exp := seedRepoAndExp(t, s)

	// Get by slug & ID.
	gotRepo, err := s.GetRepoBySlug(ctx, repo.Slug)
	if err != nil || gotRepo.ID != repo.ID {
		t.Fatalf("GetRepoBySlug: %+v, err=%v", gotRepo, err)
	}
	gotRepo2, err := s.GetRepoByID(ctx, repo.ID)
	if err != nil || gotRepo2.Slug != repo.Slug {
		t.Fatalf("GetRepoByID: %+v, err=%v", gotRepo2, err)
	}
	repos, err := s.ListRepos(ctx)
	if err != nil || len(repos) != 1 {
		t.Fatalf("ListRepos: len=%d err=%v", len(repos), err)
	}

	// GetExperiment by slugs & ID.
	gotExp, err := s.GetExperiment(ctx, repo.Slug, exp.Slug)
	if err != nil || gotExp.ID != exp.ID || gotExp.RepoSlug != repo.Slug {
		t.Fatalf("GetExperiment: %+v err=%v", gotExp, err)
	}
	gotExp2, err := s.GetExperimentByID(ctx, exp.ID)
	if err != nil || gotExp2.Slug != exp.Slug {
		t.Fatalf("GetExperimentByID: %+v err=%v", gotExp2, err)
	}

	// SetExperimentEnabled.
	if err := s.SetExperimentEnabled(ctx, exp.ID, false); err != nil {
		t.Fatalf("SetExperimentEnabled: %v", err)
	}
	enabledFalse := false
	exps, err := s.ListExperiments(ctx, ExperimentFilter{RepoSlug: repo.Slug, Enabled: &enabledFalse})
	if err != nil || len(exps) != 1 || exps[0].Enabled {
		t.Fatalf("ListExperiments disabled filter failed: %+v err=%v", exps, err)
	}

	// AdvanceSeedCursor monotonically.
	r1, err := s.AdvanceSeedCursor(ctx, exp.ID, 25)
	if err != nil || r1.Base != 1 || r1.Count != 25 {
		t.Fatalf("first AdvanceSeedCursor: %+v err=%v", r1, err)
	}
	r2, err := s.AdvanceSeedCursor(ctx, exp.ID, 15)
	if err != nil || r2.Base != 26 || r2.Count != 15 {
		t.Fatalf("second AdvanceSeedCursor: %+v err=%v", r2, err)
	}

	// Re-upserting experiment with SeedCursor=1 must NOT regress seed_cursor!
	reupserted, err := s.UpsertExperiment(ctx, domain.Experiment{
		RepoID:     repo.ID,
		Slug:       exp.Slug,
		Kind:       domain.KindDST,
		Backend:    domain.BackendLocal,
		SeedMode:   domain.SeedModeRange,
		Spec:       sampleLocalSpec(),
		Enabled:    true,
		Priority:   60,
		SeedCursor: 1,
		SeedTarget: 5000,
	})
	if err != nil {
		t.Fatalf("re-UpsertExperiment: %v", err)
	}
	if reupserted.SeedCursor != 41 {
		t.Fatalf("seed_cursor regressed after upsert: got %d, want 41", reupserted.SeedCursor)
	}

	// Overflow refused cleanly.
	if _, err := s.AdvanceSeedCursor(ctx, exp.ID, math.MaxInt64); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on cursor overflow, got %v", err)
	}

	// DeleteRepo cascades to experiments.
	if err := s.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}
	if _, err := s.GetExperimentByID(ctx, exp.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after repo cascade delete, got %v", err)
	}
}

func TestCampaignsRunsProfilesAndEvents(t *testing.T) {
	s, now := openTestStore(t)
	ctx := WithActor(context.Background(), "daemon")
	_, exp := seedRepoAndExp(t, s)

	// Campaign lifecycle.
	start, end := int64(1), int64(100)
	camp, err := s.CreateCampaign(ctx, domain.Campaign{
		Slug:         domain.MustSlug("sweep-e1-100"),
		ExperimentID: exp.ID,
		GoalType:     domain.GoalSeedRange,
		SeedStart:    &start,
		SeedEnd:      &end,
		Status:       domain.CampaignActive,
	})
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	if _, err := s.CreateCampaign(ctx, domain.Campaign{
		Slug:         camp.Slug,
		ExperimentID: exp.ID,
		GoalType:     domain.GoalOnce,
	}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate campaign slug expected ErrAlreadyExists, got %v", err)
	}
	if err := s.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignPaused); err != nil {
		t.Fatalf("pause campaign: %v", err)
	}
	if err := s.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignActive); err != nil {
		t.Fatalf("resume campaign: %v", err)
	}
	if err := s.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignCompleted); err != nil {
		t.Fatalf("complete campaign: %v", err)
	}
	if err := s.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignActive); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState transitioning from terminal campaign, got %v", err)
	}
	gotCamp, err := s.GetCampaign(ctx, camp.Slug)
	if err != nil || gotCamp.CompletedAt == nil || gotCamp.Status != domain.CampaignCompleted {
		t.Fatalf("GetCampaign after complete: %+v err=%v", gotCamp, err)
	}

	// Run + FinishRun + RecentCompletedRunsForProfile + ResourceProfile.
	seedBase, seedCount := int64(1), int64(10)
	run, err := s.CreateRun(ctx, domain.Run{
		CampaignID:   &camp.ID,
		ExperimentID: exp.ID,
		Backend:      domain.BackendLocal,
		GitCommit:    "deadbeef",
		Argv:         []string{"go", "test", "./..."},
		SeedBase:     &seedBase,
		SeedCount:    &seedCount,
		ArtifactDir:  "/tmp/artifacts/1",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	*now = now.Add(30 * time.Second)
	exitZero := 0
	finished, err := s.FinishRun(ctx, RunFinishUpdate{
		RunID:       run.ID,
		Status:      domain.RunPassed,
		ExitCode:    &exitZero,
		SeedsPassed: 10,
		DurationMS:  30_000,
	}, domain.RunResource{
		WallMS:       30_000,
		CPUUserMS:    28_000,
		CPUSysMS:     2_000,
		PeakRSSBytes: 200 * 1024 * 1024,
		OOMKilled:    false,
	})
	if err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if finished.Status != domain.RunPassed || finished.FinishedAt == nil {
		t.Fatalf("unexpected finished run: %+v", finished)
	}
	// Finishing twice must fail.
	if _, err := s.FinishRun(ctx, RunFinishUpdate{
		RunID: run.ID, Status: domain.RunPassed, DurationMS: 1,
	}, domain.RunResource{WallMS: 1}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState on double FinishRun, got %v", err)
	}

	resRow, err := s.GetRunResource(ctx, run.ID)
	if err != nil || resRow.PeakRSSBytes != 200*1024*1024 {
		t.Fatalf("GetRunResource: %+v err=%v", resRow, err)
	}

	samples, err := s.RecentCompletedRunsForProfile(ctx, exp.ID, 30)
	if err != nil || len(samples) != 1 || samples[0].SeedCount != 10 {
		t.Fatalf("RecentCompletedRunsForProfile: %+v err=%v", samples, err)
	}

	prof := domain.ComputeResourceProfile(samples, exp.Spec, domain.ResourceProfile{ExperimentID: exp.ID})
	savedProf, err := s.UpsertResourceProfile(ctx, prof)
	if err != nil {
		t.Fatalf("UpsertResourceProfile: %v", err)
	}
	gotProf, err := s.GetResourceProfile(ctx, exp.ID)
	if err != nil || gotProf.RecommendedChunkSize != savedProf.RecommendedChunkSize {
		t.Fatalf("GetResourceProfile: %+v err=%v", gotProf, err)
	}
	allProfs, err := s.ListResourceProfiles(ctx)
	if err != nil || len(allProfs) != 1 {
		t.Fatalf("ListResourceProfiles: len=%d err=%v", len(allProfs), err)
	}

	// Events were recorded for every mutating op and are strictly monotonic.
	events, err := s.ListEvents(ctx, EventFilter{})
	if err != nil || len(events) < 8 {
		t.Fatalf("expected >=8 audit events, got %d (err=%v)", len(events), err)
	}
	for i := 1; i < len(events); i++ {
		if events[i].ID <= events[i-1].ID {
			t.Fatalf("event IDs not strictly monotonic: %d <= %d", events[i].ID, events[i-1].ID)
		}
	}
}

func TestQueueLeaseContentionExpiryAndConcurrency(t *testing.T) {
	s, now := openTestStore(t)
	ctx := context.Background()
	_, exp := seedRepoAndExp(t, s)

	sb, sc := int64(1), int64(10)
	item, err := s.EnqueueItem(ctx, domain.QueueItem{
		ExperimentID:   exp.ID,
		Priority:       80,
		SeedBase:       &sb,
		SeedCount:      &sc,
		EstCPUMillis:   1000,
		EstMemMB:       512,
		EstDurationSec: 120,
	})
	if err != nil {
		t.Fatalf("EnqueueItem: %v", err)
	}

	// Concurrent goroutines race to lease the exact same item: exactly ONE wins!
	const workers = 12
	var winners atomic.Int64
	var conflicts atomic.Int64
	var wg sync.WaitGroup
	startCh := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			holder := "worker-" + string(rune('a'+idx))
			_, err := s.LeaseQueueItem(ctx, item.ID, holder, 5*time.Minute)
			if err == nil {
				winners.Add(1)
			} else if errors.Is(err, ErrLeaseConflict) {
				conflicts.Add(1)
			} else {
				t.Errorf("worker %d unexpected err: %v", idx, err)
			}
		}(i)
	}
	close(startCh)
	wg.Wait()

	if winners.Load() != 1 || conflicts.Load() != workers-1 {
		t.Fatalf("lease race violated exclusivity: winners=%d conflicts=%d", winners.Load(), conflicts.Load())
	}

	leased, err := s.GetQueueItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetQueueItem: %v", err)
	}
	origHolder := leased.LeaseHolder

	// Wrong holder cannot renew or mark running.
	if _, err := s.RenewQueueLease(ctx, item.ID, "impostor", 5*time.Minute); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("impostor renew expected ErrLeaseConflict, got %v", err)
	}
	if _, err := s.MarkQueueRunning(ctx, item.ID, "impostor"); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("impostor mark running expected ErrLeaseConflict, got %v", err)
	}

	// Advance clock past lease expiry -> another holder reclaims directly!
	*now = now.Add(6 * time.Minute)
	reclaimed, err := s.LeaseQueueItem(ctx, item.ID, "reclaimer", 5*time.Minute)
	if err != nil {
		t.Fatalf("expected expired lease reclaim to succeed: %v", err)
	}
	if reclaimed.LeaseHolder != "reclaimer" || reclaimed.LeaseHolder == origHolder {
		t.Fatalf("unexpected reclaimed holder: %q", reclaimed.LeaseHolder)
	}

	// Mark running, renew while running, then expire and release via ReleaseExpiredLeases.
	running, err := s.MarkQueueRunning(ctx, item.ID, "reclaimer")
	if err != nil || running.Status != domain.QueueRunning {
		t.Fatalf("MarkQueueRunning: %+v err=%v", running, err)
	}
	renewed, err := s.RenewQueueLease(ctx, item.ID, "reclaimer", 10*time.Minute)
	if err != nil || !renewed.LeaseExpiresAt.After(*now) {
		t.Fatalf("RenewQueueLease: %+v err=%v", renewed, err)
	}

	*now = now.Add(11 * time.Minute)
	released, err := s.ReleaseExpiredLeases(ctx, *now)
	if err != nil || released != 1 {
		t.Fatalf("ReleaseExpiredLeases = %d (err=%v), want 1", released, err)
	}
	requeued, err := s.GetQueueItem(ctx, item.ID)
	if err != nil || requeued.Status != domain.QueueQueued || requeued.LeaseHolder != "" {
		t.Fatalf("expected requeued item after ReleaseExpiredLeases, got %+v (err=%v)", requeued, err)
	}

	// Re-lease and complete.
	if _, err := s.LeaseQueueItem(ctx, item.ID, "finisher", 5*time.Minute); err != nil {
		t.Fatalf("re-lease: %v", err)
	}
	if err := s.CompleteQueueItem(ctx, item.ID, "finisher"); err != nil {
		t.Fatalf("CompleteQueueItem: %v", err)
	}
	if err := s.CancelQueueItem(ctx, item.ID); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState canceling done item, got %v", err)
	}
}

func TestImmutableEventsTriggersAndMonotonicCursorTrigger(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := context.Background()
	_, exp := seedRepoAndExp(t, s)

	// Events cannot be UPDATED or DELETED even directly via SQL.
	if _, err := s.write.ExecContext(ctx, `UPDATE events SET actor = 'tampered'`); err == nil {
		t.Fatal("UPDATE on events succeeded; BEFORE UPDATE trigger failed!")
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM events`); err == nil {
		t.Fatal("DELETE on events succeeded; BEFORE DELETE trigger failed!")
	}

	// Advance cursor, then attempt direct backward update -> DB trigger must reject.
	if _, err := s.AdvanceSeedCursor(ctx, exp.ID, 50); err != nil {
		t.Fatalf("AdvanceSeedCursor: %v", err)
	}
	if _, err := s.write.ExecContext(ctx, `UPDATE experiments SET seed_cursor = 1 WHERE id = ?`, exp.ID); err == nil {
		t.Fatal("backward seed_cursor UPDATE succeeded; trigger failed!")
	}
}

func TestReadOnlyQueryAndRefusals(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := context.Background()
	seedRepoAndExp(t, s)

	// Valid SELECT with truncation check.
	res, err := s.Query(ctx, `SELECT id, event_type FROM events ORDER BY id ASC;`, 1, 5*time.Second)
	if err != nil {
		t.Fatalf("Query SELECT: %v", err)
	}
	if len(res.Columns) != 2 || len(res.Rows) != 1 || !res.Truncated {
		t.Fatalf("unexpected QueryResult: %+v", res)
	}

	// Read-only PRAGMA works.
	if _, err := s.Query(ctx, `PRAGMA table_list`, 100, 5*time.Second); err != nil {
		t.Fatalf("Query PRAGMA table_list: %v", err)
	}

	// Write statements refused by Query().
	refused := []string{
		`INSERT INTO repos(slug, created_at, updated_at) VALUES ('x','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`,
		`UPDATE repos SET default_ref = 'bad'`,
		`DELETE FROM repos`,
		`DROP TABLE events`,
		`CREATE TABLE evil(x INT)`,
		`SELECT 1; DELETE FROM repos`,
		`PRAGMA query_only = OFF`,
		`PRAGMA user_version = 99`,
		`ATTACH DATABASE '/tmp/evil.db' AS evil`,
		`WITH cte AS (SELECT 1) DELETE FROM repos`,
	}
	for _, q := range refused {
		if _, err := s.Query(ctx, q, 10, 5*time.Second); !errors.Is(err, ErrWriteRefused) {
			t.Errorf("Query(%q) expected ErrWriteRefused, got %v", q, err)
		}
	}

	// Verify the read-only connection lockDown alone refuses writes even bypassing PrepareQuery.
	dsn, err := readOnlyQueryDSN(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	roDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer roDB.Close()
	conn, err := roDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		t.Fatal(err)
	}
	if err := lockDownReadOnlyConn(conn); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO repos(slug, created_at, updated_at) VALUES ('z','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`,
		`UPDATE repos SET default_ref = 'bad'`,
		`DELETE FROM repos`,
		`DROP TABLE events`,
		`CREATE TEMP TABLE t(a INT)`,
		`PRAGMA query_only = OFF`,
		`SELECT load_extension('evil')`,
		`VACUUM`,
	} {
		if _, err := conn.ExecContext(ctx, q); err == nil {
			t.Errorf("locked-down read-only conn accepted %q", q)
		}
	}
}
