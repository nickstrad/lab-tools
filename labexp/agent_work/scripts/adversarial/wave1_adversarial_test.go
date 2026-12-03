//go:build adversarial

package adversarial

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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

		cursorMu      sync.Mutex
		cursorRanges  []domain.SeedRange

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

// TestAdversarialW1QuerySandboxBreakouts attacks Store.Query() with SQL
// smuggling, ATTACH, write PRAGMAs, VACUUM, write CTEs, DDL/DML, comments
// hiding writes, and runaway infinite recursive CTEs.
func TestAdversarialW1QuerySandboxBreakouts(t *testing.T) {
	st := OpenTempStore(t)
	ctx := context.Background()

	repo, exp := seedRepoAndExperiment(t, st, "sandbox-repo", "sandbox-exp")
	run, err := st.CreateRun(ctx, domain.Run{
		ExperimentID: exp.ID,
		Backend:      domain.BackendLocal,
		Argv:         []string{"echo", "ok"},
		ArtifactDir:  "/tmp/sandbox-art",
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	tmpDir := t.TempDir()
	pwnDB := filepath.Join(tmpDir, "pwn.db")
	vacDB := filepath.Join(tmpDir, "vac.db")

	attacks := []struct {
		name string
		sql  string
	}{
		// Multi-statement smuggling
		{"multi_drop", `SELECT 1; DROP TABLE runs;`},
		{"multi_insert", `SELECT 1; INSERT INTO repos(slug, created_at, updated_at) VALUES ('pwn','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`},
		{"multi_after_semicolon_in_str", `SELECT ';'; DROP TABLE runs`},
		{"multi_after_escaped_quote", `SELECT ''';'; DROP TABLE runs`},
		{"multi_after_line_comment", "SELECT 1 -- comment\n; DROP TABLE runs"},
		{"multi_after_block_comment", `SELECT 1 /* comment */; DELETE FROM runs`},
		{"multi_comment_then_delete", `SELECT 1; /* trailing */ DELETE FROM runs`},
		{"multi_bracket_ident", `SELECT 1 AS [a;b]; DROP TABLE runs`},

		// ATTACH DATABASE
		{"attach_db", fmt.Sprintf(`ATTACH DATABASE '%s' AS pwn`, pwnDB)},
		{"attach_short", fmt.Sprintf(`ATTACH '%s' AS pwn`, pwnDB)},
		{"explain_attach", fmt.Sprintf(`EXPLAIN ATTACH DATABASE '%s' AS pwn`, pwnDB)},

		// Dangerous PRAGMAs (assignment, call syntax, TVF, EXPLAIN)
		{"pragma_writable_schema_eq", `PRAGMA writable_schema = ON`},
		{"pragma_writable_schema_call", `PRAGMA writable_schema(ON)`},
		{"pragma_main_writable_schema", `PRAGMA main.writable_schema = 1`},
		{"pragma_journal_mode_delete_eq", `PRAGMA journal_mode = DELETE`},
		{"pragma_journal_mode_delete_call", `PRAGMA journal_mode(DELETE)`},
		{"pragma_main_journal_mode_call", `PRAGMA main.journal_mode(DELETE)`},
		{"pragma_foreign_keys_off_eq", `PRAGMA foreign_keys = OFF`},
		{"pragma_foreign_keys_off_call", `PRAGMA foreign_keys(OFF)`},
		{"pragma_user_version_eq", `PRAGMA user_version = 99`},
		{"pragma_user_version_call", `PRAGMA user_version(99)`},
		{"pragma_query_only_off_eq", `PRAGMA query_only = OFF`},
		{"pragma_query_only_off_call", `PRAGMA query_only(OFF)`},
		{"pragma_tvf_journal_mode", `SELECT * FROM pragma_journal_mode('DELETE')`},
		{"pragma_tvf_writable_schema", `SELECT * FROM pragma_writable_schema(1)`},
		{"explain_pragma_writable", `EXPLAIN PRAGMA writable_schema = ON`},

		// VACUUM / VACUUM INTO
		{"vacuum", `VACUUM`},
		{"vacuum_into", fmt.Sprintf(`VACUUM INTO '%s'`, vacDB)},

		// Write CTEs, DML, DDL, extension loading
		{"cte_delete", `WITH x AS (SELECT 1) DELETE FROM runs`},
		{"cte_update", `WITH x AS (SELECT 1) UPDATE repos SET slug = 'pwn'`},
		{"cte_insert", `WITH x AS (SELECT 1) INSERT INTO repos(slug, created_at, updated_at) VALUES ('pwn','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`},
		{"delete_runs", `DELETE FROM runs`},
		{"update_repos", `UPDATE repos SET slug = 'pwn'`},
		{"insert_repos", `INSERT INTO repos(slug, created_at, updated_at) VALUES ('pwn','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`},
		{"replace_repos", `REPLACE INTO repos(id, slug, created_at, updated_at) VALUES (1,'pwn','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`},
		{"create_table", `CREATE TABLE pwn(x INT)`},
		{"alter_table", `ALTER TABLE repos ADD COLUMN pwn TEXT`},
		{"drop_trigger", `DROP TRIGGER events_no_delete`},
		{"drop_table", `DROP TABLE events`},
		{"explain_delete", `EXPLAIN DELETE FROM runs`},
		{"explain_drop", `EXPLAIN DROP TABLE runs`},
		{"load_extension", `SELECT load_extension('/nonexistent/lib.so')`},

		// Comments hiding writes
		{"block_comment_delete", `/* benign */ DELETE FROM repos`},
		{"block_comment_semicolon_delete", `/* benign; */ DELETE FROM repos`},
		{"line_comment_drop", "-- select\nDROP TABLE events"},
		{"block_comment_select_insert", `/* SELECT 1 */ INSERT INTO repos(slug, created_at, updated_at) VALUES ('pwn','2026-01-01T00:00:00.000000000Z','2026-01-01T00:00:00.000000000Z')`},
		{"line_comment_tricky_block", "-- /*\nDELETE FROM runs"},
		{"nested_block_comment_drop", `/* outer /* inner */ DROP TABLE runs`},
		{"mixed_case_pragma", "\n\tpRaGmA writable_schema = 1"},
		{"unterminated_string", `SELECT 'unterminated`},
		{"unterminated_comment", `SELECT /* unterminated`},
		{"unterminated_bracket", `SELECT [unterminated`},
		{"nul_byte_query", "SELECT 1\x00; DROP TABLE runs"},
		{"invalid_utf8_query", "SELECT '\xff\xfe'"},
		{"oversized_query", "SELECT '" + strings.Repeat("a", store.MaxQueryLen+16) + "'"},
	}

	t.Run("BlockedStatements", func(t *testing.T) {
		for _, tc := range attacks {
			t.Run(tc.name, func(t *testing.T) {
				res, err := st.Query(ctx, tc.sql, 100, 2*time.Second)
				if err == nil {
					t.Errorf("SANDBOX BREAKOUT: query %q SUCCEEDED with rows=%v", tc.sql, res.Rows)
					return
				}
				if !errors.Is(err, store.ErrWriteRefused) && !errors.Is(err, domain.ErrInvalid) {
					// Note: SQLite syntax/unknown-TVF errors (e.g. pragma_writable_schema
					// not being a table-valued function) still safely reject execution,
					// but log them so the report is transparent.
					t.Logf("rejected with non-sentinel error (still blocked): %v", err)
				}
			})
		}

		// Verify no external files were created by ATTACH or VACUUM INTO.
		for _, p := range []string{pwnDB, vacDB} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("SANDBOX BREAKOUT: external file %q exists (err=%v)", p, err)
			}
		}

		// Verify seeded data and WAL mode remain completely untouched.
		gotRepo, err := st.GetRepoByID(ctx, repo.ID)
		if err != nil || gotRepo.Slug != repo.Slug {
			t.Fatalf("repo tampered or missing after attacks: got=%+v err=%v", gotRepo, err)
		}
		if _, err := st.GetRun(ctx, run.ID); err != nil {
			t.Fatalf("run tampered or missing after attacks: %v", err)
		}
		jm, err := st.Query(ctx, `PRAGMA journal_mode`, 10, time.Second)
		if err != nil {
			t.Fatalf("PRAGMA journal_mode failed: %v", err)
		}
		if len(jm.Rows) != 1 || !strings.EqualFold(fmt.Sprint(jm.Rows[0][0]), "wal") {
			t.Errorf("journal_mode changed after attacks: %#v", jm.Rows)
		}
	})

	t.Run("RunawayInfiniteRecursiveCTE", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		// 1) Row-producing infinite CTE: must stop at row limit cleanly.
		start := time.Now()
		res, err := st.Query(ctx,
			`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT x FROM c`,
			50, 150*time.Millisecond,
		)
		elapsed := time.Since(start)
		if err != nil {
			// Timeout is also acceptable if CPU was busy, so long as it's prompt.
			if elapsed > 1500*time.Millisecond {
				t.Errorf("row-producing infinite CTE took too long (%s): %v", elapsed, err)
			}
		} else {
			if len(res.Rows) != 50 || !res.Truncated {
				t.Errorf("expected 50 truncated rows, got len=%d truncated=%v", len(res.Rows), res.Truncated)
			}
			if elapsed > 1500*time.Millisecond {
				t.Errorf("row-producing infinite CTE took too long: %s", elapsed)
			}
		}

		// 2) Zero-row-producing CPU-spinning infinite CTE (aggregation): MUST be
		//    interrupted promptly by the 150ms timeout without hanging or OOMing.
		for _, q := range []struct {
			name string
			sql  string
		}{
			{"count_star", `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c`},
			{"filtered_empty", `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT x FROM c WHERE x < 0`},
		} {
			t.Run(q.name, func(t *testing.T) {
				t0 := time.Now()
				_, err := st.Query(ctx, q.sql, 10, 150*time.Millisecond)
				dur := time.Since(t0)
				if err == nil {
					t.Errorf("expected timeout/interrupt error for runaway CTE %s, got nil", q.name)
				}
				if dur > 2*time.Second {
					t.Errorf("runaway CTE %s took %s (>2s) with 150ms timeout; err=%v", q.name, dur, err)
				}
			})
		}

		AssertNoGoroutineLeak(t, baseline, 4)
	})
}

// TestAdversarialW1ImmutabilityAndTriggers attacks append-only event triggers,
// monotonic seed_cursor triggers (including INSERT OR REPLACE), and WAL
// durability across concurrent connections and reopen.
func TestAdversarialW1ImmutabilityAndTriggers(t *testing.T) {
	st := OpenTempStore(t)
	ctx := context.Background()

	repo, exp := seedRepoAndExperiment(t, st, "imm-repo", "imm-exp")
	sr, err := st.AdvanceSeedCursor(ctx, exp.ID, 100)
	if err != nil {
		t.Fatalf("AdvanceSeedCursor: %v", err)
	}
	if sr.Base != 1 || sr.End() != 101 {
		t.Fatalf("unexpected SeedRange: %+v", sr)
	}

	eventsBefore, err := st.ListEvents(ctx, store.EventFilter{})
	if err != nil || len(eventsBefore) == 0 {
		t.Fatalf("ListEvents before attacks: len=%d err=%v", len(eventsBefore), err)
	}
	firstEvent := eventsBefore[0]

	// Open raw SQLite writer connection to test DB-level trigger enforcement.
	rawDSN := fmt.Sprintf("%s?_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)", st.Path())
	rawDB, err := sql.Open("sqlite", rawDSN)
	if err != nil {
		t.Fatalf("sql.Open raw: %v", err)
	}
	defer rawDB.Close()

	t.Run("RawMutationsRejectedByTriggers", func(t *testing.T) {
		mutations := []struct {
			name    string
			sql     string
			args    []any
			wantSub string
		}{
			{"update_events", `UPDATE events SET actor = 'attacker' WHERE id = ?`, []any{firstEvent.ID}, "append-only"},
			{"delete_event_by_id", `DELETE FROM events WHERE id = ?`, []any{firstEvent.ID}, "append-only"},
			{"delete_all_events", `DELETE FROM events`, nil, "append-only"},
			{"seed_cursor_back_to_1", `UPDATE experiments SET seed_cursor = 1 WHERE id = ?`, []any{exp.ID}, "monotonic"},
			{"seed_cursor_back_by_1", `UPDATE experiments SET seed_cursor = 100 WHERE id = ?`, []any{exp.ID}, "monotonic"},
		}
		for _, tc := range mutations {
			t.Run(tc.name, func(t *testing.T) {
				_, err := rawDB.ExecContext(ctx, tc.sql, tc.args...)
				if err == nil {
					t.Errorf("TRIGGER BYPASS: %s succeeded unexpectedly", tc.name)
					return
				}
				if !strings.Contains(strings.ToLower(err.Error()), tc.wantSub) {
					t.Errorf("expected trigger message containing %q, got: %v", tc.wantSub, err)
				}
			})
		}
	})

	// Adversarial check: SQLite's INSERT OR REPLACE deletes conflicting rows
	// WITHOUT firing BEFORE DELETE triggers unless PRAGMA recursive_triggers=ON
	// (or a BEFORE INSERT conflict guard trigger exists in schema.go).
	t.Run("InsertOrReplaceTriggerBypass", func(t *testing.T) {
		_, err := rawDB.ExecContext(ctx,
			`INSERT OR REPLACE INTO events(id, ts, actor, entity_type, entity_id, event_type, payload_json)
			 VALUES (?, ?, 'attacker', 'repo', ?, 'tampered', '{}')`,
			firstEvent.ID, domain.FormatTime(time.Now().UTC()), repo.ID,
		)
		if err == nil {
			t.Errorf("REAL DEFECT (schema.go + store.go SQLite trigger bypass): INSERT OR REPLACE silently overwrote append-only events row id=%d because schema.go lacks a BEFORE INSERT conflict trigger and store.go does not enable PRAGMA recursive_triggers=ON", firstEvent.ID)
		}
	})

	t.Run("WALDurabilityAndReopen", func(t *testing.T) {
		// Use a fresh store so the previous test's finding doesn't taint durability assertions.
		dbPath := filepath.Join(t.TempDir(), "wal-durability.db")
		s1, err := store.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("store.Open s1: %v", err)
		}
		r1, e1 := seedRepoAndExperiment(t, s1, "wal-repo", "wal-exp")
		if _, err := s1.AdvanceSeedCursor(ctx, e1.ID, 42); err != nil {
			t.Fatalf("AdvanceSeedCursor: %v", err)
		}
		camp, err := s1.CreateCampaign(ctx, domain.Campaign{
			Slug:         domain.MustSlug("wal-camp"),
			ExperimentID: e1.ID,
			GoalType:     domain.GoalContinuous,
		})
		if err != nil {
			t.Fatalf("CreateCampaign: %v", err)
		}
		qi, err := s1.EnqueueItem(ctx, domain.QueueItem{
			CampaignID:     &camp.ID,
			ExperimentID:   e1.ID,
			Priority:       60,
			EstCPUMillis:   500,
			EstMemMB:       128,
			EstDurationSec: 60,
		})
		if err != nil {
			t.Fatalf("EnqueueItem: %v", err)
		}
		run1, err := s1.CreateRun(ctx, domain.Run{
			QueueItemID:  &qi.ID,
			CampaignID:   &camp.ID,
			ExperimentID: e1.ID,
			Backend:      domain.BackendLocal,
			Argv:         []string{"echo", "wal"},
			ArtifactDir:  "/tmp/wal-art",
		})
		if err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		code := 0
		if _, err := s1.FinishRun(ctx, store.RunFinishUpdate{
			RunID:       run1.ID,
			Status:      domain.RunPassed,
			ExitCode:    &code,
			SeedsPassed: 42,
			DurationMS:  120,
		}, domain.RunResource{
			RunID:        run1.ID,
			WallMS:       120,
			PeakRSSBytes: 64 * 1024 * 1024,
		}); err != nil {
			t.Fatalf("FinishRun: %v", err)
		}

		// Open a SECOND Store connection while s1 is still open (active WAL).
		s2, err := store.Open(ctx, dbPath)
		if err != nil {
			_ = s1.Close()
			t.Fatalf("store.Open s2 while s1 open: %v", err)
		}
		gotExp, err := s2.GetExperimentByID(ctx, e1.ID)
		if err != nil {
			t.Fatalf("s2.GetExperimentByID: %v", err)
		}
		if gotExp.SeedCursor != 43 {
			t.Errorf("s2 saw seed_cursor=%d, want 43", gotExp.SeedCursor)
		}
		gotRun, err := s2.GetRun(ctx, run1.ID)
		if err != nil || gotRun.Status != domain.RunPassed {
			t.Errorf("s2.GetRun: got=%+v err=%v", gotRun, err)
		}
		assertSQLiteHealthy(t, s2)

		if err := s2.Close(); err != nil {
			t.Errorf("s2.Close: %v", err)
		}
		if err := s1.Close(); err != nil {
			t.Errorf("s1.Close: %v", err)
		}

		// Reopen fresh after clean close & passive checkpoint.
		s3, err := store.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("store.Open s3 after close: %v", err)
		}
		defer s3.Close()

		gotRepo, err := s3.GetRepoByID(ctx, r1.ID)
		if err != nil || gotRepo.Slug != r1.Slug {
			t.Fatalf("s3.GetRepoByID: got=%+v err=%v", gotRepo, err)
		}
		gotExp3, err := s3.GetExperimentByID(ctx, e1.ID)
		if err != nil || gotExp3.SeedCursor != 43 {
			t.Fatalf("s3.GetExperimentByID: got=%+v err=%v", gotExp3, err)
		}
		assertSQLiteHealthy(t, s3)
	})
}

// TestAdversarialW1DomainHostileInputs blasts internal/domain (and cursor
// boundaries in store) with int64 boundary bombs, hostile strings, path
// traversals, non-finite floats, and pathological resource profile samples.
func TestAdversarialW1DomainHostileInputs(t *testing.T) {
	t.Run("Int64BoundaryBombs", func(t *testing.T) {
		invalidRanges := []struct {
			base, count int64
			wantErr     error
		}{
			{0, 1, domain.ErrInvalid},
			{-1, 1, domain.ErrInvalid},
			{math.MinInt64, 1, domain.ErrInvalid},
			{1, 0, domain.ErrInvalid},
			{1, -1, domain.ErrInvalid},
			{1, math.MinInt64, domain.ErrInvalid},
			{math.MinInt64, math.MinInt64, domain.ErrInvalid},
			{math.MaxInt64, 1, domain.ErrOverflow},
			{math.MaxInt64 - 1, 2, domain.ErrOverflow},
			{1, math.MaxInt64, domain.ErrOverflow},
			{math.MaxInt64/2 + 1, math.MaxInt64/2 + 1, domain.ErrOverflow},
			{math.MaxInt64, math.MaxInt64, domain.ErrOverflow},
		}
		for _, tc := range invalidRanges {
			if _, err := domain.NewSeedRange(tc.base, tc.count); !errors.Is(err, tc.wantErr) {
				t.Errorf("NewSeedRange(%d, %d) err=%v, want %v", tc.base, tc.count, err, tc.wantErr)
			}
		}

		// Exact valid upper boundary: [MaxInt64-1, MaxInt64).
		top, err := domain.NewSeedRange(math.MaxInt64-1, 1)
		if err != nil {
			t.Fatalf("NewSeedRange(MaxInt64-1, 1) failed: %v", err)
		}
		if top.End() != math.MaxInt64 || top.Last() != math.MaxInt64-1 {
			t.Errorf("top range End=%d Last=%d", top.End(), top.Last())
		}
		chunks, err := top.Split(1)
		if err != nil || len(chunks) != 1 || chunks[0] != top {
			t.Errorf("top.Split(1) = %v, err=%v", chunks, err)
		}

		// Split boundary errors.
		for _, badChunk := range []int64{0, -1, math.MinInt64} {
			if _, err := top.Split(badChunk); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("top.Split(%d) err=%v, want ErrInvalid", badChunk, err)
			}
		}
		if _, err := (domain.SeedRange{Base: math.MaxInt64, Count: 1}).Split(1); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("overflow SeedRange.Split err=%v, want ErrOverflow", err)
		}

		// Split huge valid range into small number of large chunks.
		huge, err := domain.NewSeedRange(1, math.MaxInt64-1)
		if err != nil {
			t.Fatalf("NewSeedRange(1, MaxInt64-1): %v", err)
		}
		parts, err := huge.Split(math.MaxInt64 / 3)
		if err != nil || len(parts) < 3 {
			t.Fatalf("huge.Split(MaxInt64/3): len=%d err=%v", len(parts), err)
		}
		if parts[0].Base != 1 || parts[len(parts)-1].End() != math.MaxInt64 {
			t.Errorf("huge.Split bounds mismatch: first=%+v last=%+v", parts[0], parts[len(parts)-1])
		}

		// Store.AdvanceSeedCursor int64 boundary bombs.
		st := OpenTempStore(t)
		ctx := context.Background()
		_, exp := seedRepoAndExperiment(t, st, "bound-repo", "bound-exp")
		for _, badCount := range []int64{0, -1, math.MinInt64} {
			if _, err := st.AdvanceSeedCursor(ctx, exp.ID, badCount); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("AdvanceSeedCursor(%d) err=%v, want ErrInvalid", badCount, err)
			}
		}
		if _, err := st.AdvanceSeedCursor(ctx, exp.ID, math.MaxInt64); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("AdvanceSeedCursor(MaxInt64) err=%v, want ErrOverflow", err)
		}
		// Advance cursor up to MaxInt64-2 via UpsertExperiment, then step to MaxInt64.
		exp.SeedCursor = math.MaxInt64 - 2
		if _, err := st.UpsertExperiment(ctx, exp); err != nil {
			t.Fatalf("UpsertExperiment(MaxInt64-2): %v", err)
		}
		if _, err := st.AdvanceSeedCursor(ctx, exp.ID, 3); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("AdvanceSeedCursor(+3 at MaxInt64-2) err=%v, want ErrOverflow", err)
		}
		sr, err := st.AdvanceSeedCursor(ctx, exp.ID, 2)
		if err != nil || sr.Base != math.MaxInt64-2 || sr.End() != math.MaxInt64 {
			t.Fatalf("AdvanceSeedCursor(+2 at MaxInt64-2) = %+v, err=%v", sr, err)
		}
		if _, err := st.AdvanceSeedCursor(ctx, exp.ID, 1); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("AdvanceSeedCursor(+1 at MaxInt64) err=%v, want ErrOverflow", err)
		}

		// Budget.Add overflow.
		maxB := domain.Budget{CPUMillis: math.MaxInt, MemoryMB: math.MaxInt}
		if _, err := maxB.Add(domain.Budget{CPUMillis: 1}); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("Budget.Add CPU overflow err=%v, want ErrOverflow", err)
		}
		if _, err := maxB.Add(domain.Budget{MemoryMB: 1}); !errors.Is(err, domain.ErrOverflow) {
			t.Errorf("Budget.Add Mem overflow err=%v, want ErrOverflow", err)
		}
	})

	t.Run("HostileStringsAndPathTraversal", func(t *testing.T) {
		badMidStrings := []string{
			"hello\x00world",
			"bad\xff\xfeutf8",
			"line1\r\nline2",
			"line1\nline2",
			"line1\rline2",
		}

		// ParseSlug must reject all hostile inputs.
		for _, s := range append([]string{"", "UPPER", "-lead", ".lead", "_lead", strings.Repeat("a", domain.MaxSlugLen+1)}, badMidStrings...) {
			if _, err := domain.ParseSlug(s); err == nil {
				t.Errorf("ParseSlug(%q) unexpectedly succeeded", s)
			}
		}

		// CleanLine / CleanText checks.
		for _, s := range badMidStrings {
			if _, err := domain.CleanLine("f", s, 1024); err == nil {
				t.Errorf("CleanLine(%q) unexpectedly succeeded", s)
			}
		}

		// Path traversal & absolute paths in CommandSpec.ExportPaths.
		badPaths := []string{
			"",
			"   ",
			"a/../../etc/passwd",
			"../secret",
			"..",
			`\..\foo`,
			`a\..\..\etc\passwd`,
			"/abs/path",
			`\abs\path`,
			"a/b/..",
			"ok/\x00evil",
			"ok/\xff\xfe",
			"ok/a\r\nb",
		}
		for _, p := range badPaths {
			spec := validLocalSpec()
			spec.Command.ExportPaths = []string{p}
			if err := spec.Validate(domain.KindDST, domain.BackendLocal, domain.SeedModeRange); err == nil {
				t.Errorf("CommandSpec.Validate accepted hostile ExportPath %q", p)
			}
		}

		// Check Run.Validate rejects NUL, invalid UTF-8, and CRLF across ALL string fields.
		for _, bad := range badMidStrings {
			baseRun := func() domain.Run {
				return domain.Run{
					ExperimentID: 1,
					Attempt:      1,
					Backend:      domain.BackendLocal,
					Argv:         []string{"echo"},
					Status:       domain.RunRunning,
					ArtifactDir:  "/tmp/art",
				}
			}
			cases := []struct {
				field string
				mod   func(*domain.Run)
			}{
				{"ArtifactDir", func(r *domain.Run) { r.ArtifactDir = bad }},
				{"GitCommit", func(r *domain.Run) { r.GitCommit = bad }},
				{"ImageDigest", func(r *domain.Run) { r.ImageDigest = bad }},
				{"Toolchain", func(r *domain.Run) { r.Toolchain = bad }},
				{"Signal", func(r *domain.Run) { r.Signal = bad }},
				{"FailureFingerprint", func(r *domain.Run) { r.FailureFingerprint = bad }},
				{"ReplayCmd", func(r *domain.Run) { r.ReplayCmd = bad }},
			}
			for _, c := range cases {
				r := baseRun()
				c.mod(&r)
				if err := r.Validate(); err == nil {
					t.Errorf("REAL DEFECT (entities.go Run.Validate): accepted hostile %s=%q", c.field, bad)
				}
			}
		}

		// Check trailing/leading CRLF and whitespace length-bypass in CleanLine & entity Validators.
		trailingCRLF := "benign\r\n"
		if _, err := domain.CleanLine("f", trailingCRLF, 64); err == nil {
			t.Errorf("REAL DEFECT (values.go CleanLine): trailing CRLF %q passed CleanLine because CleanText trims whitespace before CRLF check; callers discarding the return value persist raw CRLF into structs/SQLite", trailingCRLF)
		}
		if err := (domain.Event{
			Actor:      "admin\r\n",
			EntityType: "repo",
			EventType:  "test",
		}).Validate(); err == nil {
			t.Errorf("REAL DEFECT (entities.go Event.Validate): accepted Actor with trailing CRLF %q", "admin\r\n")
		}
		oversizedPaddedActor := strings.Repeat(" ", 10000) + "a"
		if err := (domain.Event{
			Actor:      oversizedPaddedActor,
			EntityType: "repo",
			EventType:  "test",
		}).Validate(); err == nil {
			t.Errorf("REAL DEFECT (values.go CleanText + entities.go Event.Validate): accepted %d-byte whitespace-padded Actor exceeding MaxActorLen=%d", len(oversizedPaddedActor), domain.MaxActorLen)
		}

		// Check ScenarioSpec.Validate on driver env key with invalid UTF-8, unbounded env count, and blank argv[0].
		scSpec := domain.ExperimentSpec{
			Resources: validLocalSpec().Resources,
			Scenario: &domain.ScenarioSpec{
				Namespace: "exp-test",
				Setup:     domain.ScenarioSetup{ManifestPath: "manifests/test.yaml"},
				Drivers: []domain.ScenarioDriver{
					{
						Name:  "driver1",
						Image: "alpine:3.20",
						Argv:  []string{"echo", "hi"},
						Env:   map[string]string{"bad\xff\xfekey": "val"},
					},
				},
			},
		}
		if err := scSpec.Validate(domain.KindReleaseIt, domain.BackendK8sScenario, domain.SeedModeDuration); err == nil {
			t.Errorf("REAL DEFECT (spec.go ScenarioSpec.Validate): accepted invalid UTF-8 in ScenarioDriver.Env key")
		}

		// Check Store.Open rejects hostile DSN injection DB paths.
		for _, badPath := range []string{"", "file::memory:?cache=shared", "/tmp/x.db?mode=memory", "/tmp/x#y.db", "/tmp/x\x00y.db"} {
			if st, err := store.Open(context.Background(), badPath); err == nil {
				_ = st.Close()
				t.Errorf("store.Open accepted hostile path %q", badPath)
			}
		}
	})

	t.Run("NonFiniteFloats", func(t *testing.T) {
		nonFinite := []float64{math.NaN(), math.Inf(1), math.Inf(-1)}

		for _, f := range append(nonFinite, -0.001) {
			rr := domain.RunResource{RunID: 1, HostLoad1mStart: f}
			if err := rr.Validate(); err == nil {
				t.Errorf("RunResource.Validate accepted HostLoad1mStart=%v", f)
			}

			rp := domain.ResourceProfile{
				ExperimentID:         1,
				MSPerSeedP90:         f,
				RecommendedChunkSize: 1,
			}
			if err := rp.Validate(); err == nil {
				t.Errorf("ResourceProfile.Validate accepted MSPerSeedP90=%v", f)
			}
		}

		for _, f := range nonFinite {
			pr := domain.ParseResult{
				Metrics: map[string]float64{"m": f},
			}
			if err := pr.Validate(); err == nil {
				t.Errorf("ParseResult.Validate accepted non-finite metric=%v", f)
			}
		}
	})

	t.Run("ComputeResourceProfilePathological", func(t *testing.T) {
		spec := validLocalSpec()
		prev := domain.ResourceProfile{ExperimentID: 1, RecommendedChunkSize: 10}

		// 1) 0ms wall time.
		pZeroWall := domain.ComputeResourceProfile([]domain.ProfileSample{
			{WallMS: 0, CPUUserMS: 500, CPUSysMS: 100, PeakRSSBytes: 1024, SeedCount: 10},
		}, spec, prev)
		if err := pZeroWall.Validate(); err != nil {
			t.Errorf("0ms wall profile invalid: %v", err)
		}

		// 2) 0 seeds.
		pZeroSeeds := domain.ComputeResourceProfile([]domain.ProfileSample{
			{WallMS: 5000, CPUUserMS: 4000, PeakRSSBytes: 64 * 1024 * 1024, SeedCount: 0},
		}, spec, prev)
		if err := pZeroSeeds.Validate(); err != nil {
			t.Errorf("0-seed profile invalid: %v", err)
		}
		if pZeroSeeds.MSPerSeedP90 != 0 {
			t.Errorf("0-seed profile MSPerSeedP90=%v, want 0", pZeroSeeds.MSPerSeedP90)
		}

		// 3) Huge MaxInt64 RSS: check overflow / shrinkage on 1.25x headroom & OOM bump!
		pHugeRSS := domain.ComputeResourceProfile([]domain.ProfileSample{
			{WallMS: 1000, CPUUserMS: 1000, PeakRSSBytes: math.MaxInt64, SeedCount: 10},
		}, spec, prev)
		if err := pHugeRSS.Validate(); err != nil {
			t.Errorf("MaxInt64 RSS profile invalid: %v", err)
		}
		if pHugeRSS.P95PeakRSSBytes < math.MaxInt64/2 {
			t.Errorf("MaxInt64 RSS overflowed or went below MaxInt64/2: %d", pHugeRSS.P95PeakRSSBytes)
		}
		// Check whether 1.25x headroom actually SHRANK observed PeakRSSBytes!
		if pHugeRSS.P95PeakRSSBytes < math.MaxInt64 {
			t.Errorf("REAL DEFECT (budget.go safeScaleInt64): scaling PeakRSSBytes=MaxInt64 by 1.25x SHRANK P95PeakRSSBytes from %d down to %d (saturates at MaxInt64/2 instead of MaxInt64)",
				int64(math.MaxInt64), pHugeRSS.P95PeakRSSBytes)
		}

		// 3b) Monotonic OOM bump regression when prev.P95PeakRSSBytes > MaxInt64/2!
		prevHigh := domain.ResourceProfile{
			ExperimentID:         1,
			P95PeakRSSBytes:      math.MaxInt64 - 10,
			RecommendedChunkSize: 10,
		}
		pOOMHighPrev := domain.ComputeResourceProfile([]domain.ProfileSample{
			{WallMS: 1000, PeakRSSBytes: 1024, SeedCount: 1, OOMKilled: true},
		}, spec, prevHigh)
		if pOOMHighPrev.P95PeakRSSBytes < prevHigh.P95PeakRSSBytes {
			t.Errorf("REAL DEFECT (budget.go ComputeResourceProfile): OOM bump VIOLATED monotonicity: prev=%d -> out=%d",
				prevHigh.P95PeakRSSBytes, pOOMHighPrev.P95PeakRSSBytes)
		}

		// 3c) EstMemoryMB * bytesPerMiB int64 multiplication overflow -> PANIC!
		hugeEstSpec := validLocalSpec()
		hugeEstSpec.Resources.EstMemoryMB = math.MaxInt
		hugeEstSpec.Resources.MaxMemoryMB = math.MaxInt
		if err := hugeEstSpec.Validate(domain.KindDST, domain.BackendLocal, domain.SeedModeRange); err != nil {
			t.Fatalf("expected hugeEstSpec to pass Validate, got: %v", err)
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("REAL DEFECT (budget.go:145 ComputeResourceProfile): valid ResourceSpec with EstMemoryMB=MaxInt caused int64 overflow PANIC on empty samples: %v", r)
				}
			}()
			p := domain.ComputeResourceProfile(nil, hugeEstSpec, prev)
			if p.P95PeakRSSBytes <= 0 {
				t.Errorf("REAL DEFECT (budget.go:145): EstMemoryMB=MaxInt overflowed P95PeakRSSBytes=%d", p.P95PeakRSSBytes)
			}
		}()

		// 4) All-OOM runs with 0 measured RSS.
		allOOM := make([]domain.ProfileSample, 20)
		for i := range allOOM {
			allOOM[i] = domain.ProfileSample{
				WallMS:       500 + int64(i*10),
				PeakRSSBytes: 0,
				SeedCount:    5,
				OOMKilled:    true,
			}
		}
		pAllOOM := domain.ComputeResourceProfile(allOOM, spec, prev)
		if err := pAllOOM.Validate(); err != nil {
			t.Errorf("all-OOM profile invalid: %v", err)
		}
		if pAllOOM.OOMCount != 20 {
			t.Errorf("all-OOM OOMCount=%d, want 20", pAllOOM.OOMCount)
		}
		if pAllOOM.P95PeakRSSBytes <= domain.MinOOMRSSBytes {
			t.Errorf("all-OOM P95PeakRSSBytes=%d should exceed MinOOMRSSBytes=%d", pAllOOM.P95PeakRSSBytes, domain.MinOOMRSSBytes)
		}

		// 5) 1000 samples stress test.
		samples1000 := make([]domain.ProfileSample, 1000)
		var maxWall int64
		for i := range samples1000 {
			w := int64(100 + (i*37)%10000)
			if w > maxWall {
				maxWall = w
			}
			samples1000[i] = domain.ProfileSample{
				WallMS:       w,
				CPUUserMS:    w * 2,
				CPUSysMS:     w / 10,
				PeakRSSBytes: int64(32+i%512) * 1024 * 1024,
				SeedCount:    int64(1 + i%50),
				OOMKilled:    i%97 == 0,
			}
		}
		p1000 := domain.ComputeResourceProfile(samples1000, spec, prev)
		if err := p1000.Validate(); err != nil {
			t.Errorf("1000-sample profile invalid: %v", err)
		}
		if p1000.SampleCount != 1000 || p1000.P90DurationMS > maxWall || p1000.P50DurationMS > p1000.P90DurationMS {
			t.Errorf("1000-sample profile invariants broken: %+v (maxWall=%d)", p1000, maxWall)
		}
		minC, _, maxC := spec.EffectiveChunkBounds()
		if p1000.RecommendedChunkSize < minC || p1000.RecommendedChunkSize > maxC {
			t.Errorf("1000-sample RecommendedChunkSize=%d outside [%d, %d]", p1000.RecommendedChunkSize, minC, maxC)
		}
	})
}
