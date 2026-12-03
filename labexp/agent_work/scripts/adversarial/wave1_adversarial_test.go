//go:build adversarial

package adversarial

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func validLocalSpec() domain.ExperimentSpec {
	return domain.ExperimentSpec{
		DefaultChunkSize:  10,
		MinChunkSize:      1,
		MaxChunkSize:      100,
		TargetDurationSec: 60,
		Command: domain.CommandSpec{
			Argv:   []string{"echo", "ok"},
			Parser: domain.ParserExitCode,
		},
		Resources: domain.ResourceSpec{
			EstCPUMillis: 500,
			EstMemoryMB:  128,
			MaxMemoryMB:  512,
			TimeoutSec:   30,
		},
	}
}

func seedRepoAndExperiment(t *testing.T, st *store.Store, repoSlug, expSlug string) (domain.Repo, domain.Experiment) {
	t.Helper()
	ctx := store.WithActor(context.Background(), "adv-setup")
	repo, err := st.UpsertRepo(ctx, domain.Repo{
		Slug:       domain.MustSlug(repoSlug),
		GitURL:     "https://example.com/" + repoSlug + ".git",
		LocalPath:  "/tmp/" + repoSlug,
		DefaultRef: "main",
	})
	if err != nil {
		t.Fatalf("UpsertRepo(%q): %v", repoSlug, err)
	}
	exp, err := st.UpsertExperiment(ctx, domain.Experiment{
		RepoID:   repo.ID,
		Slug:     domain.MustSlug(expSlug),
		Kind:     domain.KindDST,
		Backend:  domain.BackendLocal,
		SeedMode: domain.SeedModeRange,
		Spec:     validLocalSpec(),
		Enabled:  true,
		Priority: 50,
	})
	if err != nil {
		t.Fatalf("UpsertExperiment(%q): %v", expSlug, err)
	}
	return repo, exp
}

func assertSQLiteHealthy(t *testing.T, st *store.Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := st.Query(ctx, `PRAGMA integrity_check`, 100, 2*time.Second)
	if err != nil {
		t.Fatalf("PRAGMA integrity_check failed: %v", err)
	}
	if len(res.Rows) != 1 || len(res.Rows[0]) != 1 || res.Rows[0][0] != "ok" {
		t.Fatalf("PRAGMA integrity_check unexpected result: %#v", res.Rows)
	}

	fkRes, err := st.Query(ctx, `PRAGMA foreign_key_check`, 100, 2*time.Second)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed: %v", err)
	}
	if len(fkRes.Rows) != 0 {
		t.Fatalf("PRAGMA foreign_key_check found violations: %#v", fkRes.Rows)
	}
}

func isBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database busy") ||
		strings.Contains(msg, "sqlite_locked")
}

// TestAdversarialW1SQLiteConcurrencyStorm hammers a single WAL Store with 24
// concurrent goroutines performing mixed writes, lease races, cursor advances,
// run lifecycles, and ad-hoc read-only queries simultaneously.
func TestAdversarialW1SQLiteConcurrencyStorm(t *testing.T) {
	st := OpenTempStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, exp1 := seedRepoAndExperiment(t, st, "storm-repo", "storm-exp-1")
	_, exp2 := seedRepoAndExperiment(t, st, "storm-repo", "storm-exp-2")

	// Pre-enqueue contested items with long TTL: exactly ONE goroutine may win
	// each item's lease.
	const numContested = 18
	contestedIDs := make([]int64, 0, numContested)
	for i := range numContested {
		item, err := st.EnqueueItem(ctx, domain.QueueItem{
			ExperimentID:   exp1.ID,
			Priority:       50 + (i % 10),
			EstCPUMillis:   250,
			EstMemMB:       64,
			EstDurationSec: 30,
		})
		if err != nil {
			t.Fatalf("EnqueueItem contested[%d]: %v", i, err)
		}
		contestedIDs = append(contestedIDs, item.ID)
	}

	// Pre-enqueue short-TTL items that will be leased, expired, and released
	// concurrently.
	const numExpiring = 6
	expiringIDs := make([]int64, 0, numExpiring)
	for i := range numExpiring {
		item, err := st.EnqueueItem(ctx, domain.QueueItem{
			ExperimentID:   exp2.ID,
			Priority:       40,
			EstCPUMillis:   250,
			EstMemMB:       64,
			EstDurationSec: 30,
		})
		if err != nil {
			t.Fatalf("EnqueueItem expiring[%d]: %v", i, err)
		}
		expiringIDs = append(expiringIDs, item.ID)
	}

	baselineGoroutines := runtime.NumGoroutine()

	var (
		wg            sync.WaitGroup
		start         = make(chan struct{})
		busyErrors    atomic.Int64
		panicCount    atomic.Int64
		unexpectedErr sync.Mutex
		errs          []string

		cursorMu     sync.Mutex
		cursorRanges []domain.SeedRange

		leaseMu       sync.Mutex
		contestedWins = make(map[int64][]string, numContested)
	)

	recordErr := func(op string, err error) {
		if err == nil {
			return
		}
		if isBusyErr(err) {
			busyErrors.Add(1)
		}
		unexpectedErr.Lock()
		errs = append(errs, fmt.Sprintf("%s: %v", op, err))
		unexpectedErr.Unlock()
	}

	launch := func(name string, fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					panicCount.Add(1)
					unexpectedErr.Lock()
					errs = append(errs, fmt.Sprintf("PANIC in %s: %v", name, r))
					unexpectedErr.Unlock()
				}
			}()
			<-start
			fn()
		}()
	}

	// 1) 6 goroutines hammering AdvanceSeedCursor on exp1.
	for g := range 6 {
		gid := g
		launch(fmt.Sprintf("cursor-%d", gid), func() {
			wctx := store.WithActor(ctx, fmt.Sprintf("cursor-%d", gid))
			for iter := range 15 {
				count := int64(1 + (gid+iter)%7)
				sr, err := st.AdvanceSeedCursor(wctx, exp1.ID, count)
				if err != nil {
					recordErr("AdvanceSeedCursor", err)
					return
				}
				cursorMu.Lock()
				cursorRanges = append(cursorRanges, sr)
				cursorMu.Unlock()
			}
		})
	}

	// 2) 4 goroutines hammering UpsertExperiment on exp1 (trying to reset cursor=1
	//    while AdvanceSeedCursor advances it concurrently).
	for g := range 4 {
		gid := g
		launch(fmt.Sprintf("upsert-%d", gid), func() {
			wctx := store.WithActor(ctx, fmt.Sprintf("upsert-%d", gid))
			for iter := range 12 {
				expCopy := exp1
				expCopy.Priority = 20 + ((gid + iter) % 50)
				expCopy.SeedCursor = 1 // must NEVER regress persisted seed_cursor
				out, err := st.UpsertExperiment(wctx, expCopy)
				if err != nil {
					recordErr("UpsertExperiment", err)
					return
				}
				if out.SeedCursor < 1 {
					recordErr("UpsertExperiment", fmt.Errorf("invalid seed_cursor=%d", out.SeedCursor))
				}
			}
		})
	}

	// 3) 6 goroutines racing to lease contested items, renew leases, enqueue new
	//    items, and lease short-TTL items.
	for g := range 6 {
		gid := g
		holder := fmt.Sprintf("worker-%d", gid)
		launch(holder, func() {
			wctx := store.WithActor(ctx, holder)
			// Race for every contested item with a 10s lease.
			for _, id := range contestedIDs {
				leased, err := st.LeaseQueueItem(wctx, id, holder, 10*time.Second)
				if err == nil {
					leaseMu.Lock()
					contestedWins[id] = append(contestedWins[id], holder)
					leaseMu.Unlock()

					// Renew once, then mark running, then complete.
					if _, err := st.RenewQueueLease(wctx, leased.ID, holder, 15*time.Second); err != nil {
						recordErr("RenewQueueLease", err)
					}
					if _, err := st.MarkQueueRunning(wctx, leased.ID, holder); err != nil {
						recordErr("MarkQueueRunning", err)
					}
					if err := st.CompleteQueueItem(wctx, leased.ID, holder); err != nil {
						recordErr("CompleteQueueItem", err)
					}
				} else if !errors.Is(err, store.ErrLeaseConflict) && !errors.Is(err, store.ErrInvalidState) {
					recordErr("LeaseQueueItem(contested)", err)
				}
			}

			// Dynamically enqueue + lease + renew + complete fresh items.
			for iter := range 5 {
				item, err := st.EnqueueItem(wctx, domain.QueueItem{
					ExperimentID:   exp2.ID,
					Priority:       30 + iter,
					EstCPUMillis:   200,
					EstMemMB:       64,
					EstDurationSec: 20,
				})
				if err != nil {
					recordErr("EnqueueItem(dynamic)", err)
					continue
				}
				if _, err := st.LeaseQueueItem(wctx, item.ID, holder, 5*time.Second); err != nil {
					recordErr("LeaseQueueItem(dynamic)", err)
					continue
				}
				if _, err := st.RenewQueueLease(wctx, item.ID, holder, 10*time.Second); err != nil {
					recordErr("RenewQueueLease(dynamic)", err)
				}
				if err := st.CompleteQueueItem(wctx, item.ID, holder); err != nil {
					recordErr("CompleteQueueItem(dynamic)", err)
				}
			}

			// Lease short-TTL items that ReleaseExpiredLeases is concurrently sweeping.
			for _, id := range expiringIDs {
				_, err := st.LeaseQueueItem(wctx, id, holder, 10*time.Millisecond)
				if err != nil && !errors.Is(err, store.ErrLeaseConflict) && !errors.Is(err, store.ErrInvalidState) {
					recordErr("LeaseQueueItem(expiring)", err)
				}
			}
		})
	}

	// 4) 2 goroutines hammering ReleaseExpiredLeases.
	for g := range 2 {
		gid := g
		launch(fmt.Sprintf("reaper-%d", gid), func() {
			wctx := store.WithActor(ctx, fmt.Sprintf("reaper-%d", gid))
			for range 15 {
				if _, err := st.ReleaseExpiredLeases(wctx, time.Now().UTC()); err != nil {
					recordErr("ReleaseExpiredLeases", err)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}

	// 5) 3 goroutines hammering CreateRun + FinishRun.
	for g := range 3 {
		gid := g
		launch(fmt.Sprintf("runner-%d", gid), func() {
			wctx := store.WithActor(ctx, fmt.Sprintf("runner-%d", gid))
			for iter := range 10 {
				sb := int64(1 + gid*100 + iter)
				sc := int64(5)
				run, err := st.CreateRun(wctx, domain.Run{
					ExperimentID: exp2.ID,
					Attempt:      1,
					Backend:      domain.BackendLocal,
					Argv:         []string{"echo", "run"},
					SeedBase:     &sb,
					SeedCount:    &sc,
					ArtifactDir:  fmt.Sprintf("/tmp/art-%d-%d", gid, iter),
				})
				if err != nil {
					recordErr("CreateRun", err)
					continue
				}
				code := 0
				_, err = st.FinishRun(wctx, store.RunFinishUpdate{
					RunID:       run.ID,
					Status:      domain.RunPassed,
					ExitCode:    &code,
					SeedsPassed: sc,
					DurationMS:  25,
				}, domain.RunResource{
					RunID:        run.ID,
					WallMS:       25,
					CPUUserMS:    10,
					CPUSysMS:     5,
					PeakRSSBytes: 16 * 1024 * 1024,
				})
				if err != nil {
					recordErr("FinishRun", err)
				}
			}
		})
	}

	// 6) 3 goroutines hammering read-only Query concurrently with writes.
	// Total goroutines: 6 + 4 + 6 + 2 + 3 + 3 = 24.
	queries := []string{
		`SELECT COUNT(*) FROM events`,
		`SELECT id, seed_cursor FROM experiments ORDER BY id`,
		`SELECT status, COUNT(*) FROM queue_items GROUP BY status`,
		`SELECT COUNT(*) FROM runs WHERE status = 'passed'`,
	}
	for g := range 3 {
		gid := g
		launch(fmt.Sprintf("reader-%d", gid), func() {
			for iter := range 10 {
				q := queries[(gid+iter)%len(queries)]
				res, err := st.Query(ctx, q, 100, 2*time.Second)
				if err != nil {
					recordErr("Query("+q+")", err)
					continue
				}
				if res == nil || len(res.Columns) == 0 {
					recordErr("Query", fmt.Errorf("empty result columns for %q", q))
				}
			}
		})
	}

	close(start)
	wg.Wait()

	if panicCount.Load() != 0 {
		t.Errorf("observed %d panics during concurrency storm", panicCount.Load())
	}
	if busyErrors.Load() != 0 {
		t.Errorf("observed %d SQLITE_BUSY/LOCKED errors during concurrency storm", busyErrors.Load())
	}
	if len(errs) > 0 {
		limit := min(len(errs), 20)
		t.Errorf("concurrency storm recorded %d errors (first %d):\n%s",
			len(errs), limit, strings.Join(errs[:limit], "\n"))
	}

	// Verify zero double-leases on contested items (each won exactly once).
	for _, id := range contestedIDs {
		winners := contestedWins[id]
		if len(winners) != 1 {
			t.Errorf("contested queue item %d had %d lease winners (%v), want exactly 1", id, len(winners), winners)
		}
	}

	// Verify zero lost/overlapping seed cursor allocations.
	expectedAllocations := 6 * 15
	if len(cursorRanges) != expectedAllocations {
		t.Fatalf("got %d seed cursor allocations, want %d", len(cursorRanges), expectedAllocations)
	}
	slices.SortFunc(cursorRanges, func(a, b domain.SeedRange) int {
		if a.Base < b.Base {
			return -1
		}
		if a.Base > b.Base {
			return 1
		}
		return 0
	})
	if cursorRanges[0].Base != 1 {
		t.Errorf("first allocated seed base = %d, want 1", cursorRanges[0].Base)
	}
	for i := 1; i < len(cursorRanges); i++ {
		prevEnd := cursorRanges[i-1].End()
		if cursorRanges[i].Base != prevEnd {
			t.Fatalf("seed cursor gap/overlap at index %d: prev=[%d,%d) cur=[%d,%d)",
				i, cursorRanges[i-1].Base, prevEnd, cursorRanges[i].Base, cursorRanges[i].End())
		}
	}
	finalExp, err := st.GetExperimentByID(ctx, exp1.ID)
	if err != nil {
		t.Fatalf("GetExperimentByID: %v", err)
	}
	wantCursor := cursorRanges[len(cursorRanges)-1].End()
	if finalExp.SeedCursor != wantCursor {
		t.Errorf("final persisted seed_cursor = %d, want %d", finalExp.SeedCursor, wantCursor)
	}

	// Verify SQLite integrity & foreign keys clean.
	assertSQLiteHealthy(t, st)
	AssertNoGoroutineLeak(t, baselineGoroutines, 4)
}
