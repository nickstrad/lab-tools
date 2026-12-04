package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func TestPlanBatchSpecification(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	budget := domain.Budget{CPUMillis: 2000, MemoryMB: 2048}

	t.Run("oversized goes to Unfittable without blocking smaller items", func(t *testing.T) {
		cands := []Candidate{
			{
				Item:   domain.QueueItem{ID: 1, Priority: 100, EstCPUMillis: 4000, EstMemMB: 512, CreatedAt: now},
				RepoID: 1,
			},
			{
				Item:   domain.QueueItem{ID: 2, Priority: 50, EstCPUMillis: 1000, EstMemMB: 1024, CreatedAt: now},
				RepoID: 1,
			},
			{
				Item:   domain.QueueItem{ID: 3, Priority: 50, EstCPUMillis: 1000, EstMemMB: 1024, CreatedAt: now},
				RepoID: 2,
			},
		}
		plan := PlanBatch(budget, 4, nil, cands, nil, now, 1.0)
		if len(plan.Unfittable) != 1 || plan.Unfittable[0].Candidate.Item.ID != 1 {
			t.Fatalf("expected item 1 in Unfittable, got %+v", plan.Unfittable)
		}
		if len(plan.Selected) != 2 {
			t.Fatalf("expected items 2 & 3 selected, got %d", len(plan.Selected))
		}
	})

	t.Run("exclusive top candidate drains active runs without preemption", func(t *testing.T) {
		active := []ActiveSlot{
			{QueueItemID: 99, RepoID: 1, EstCPUMillis: 500, EstMemMB: 256},
		}
		cands := []Candidate{
			{
				Item:      domain.QueueItem{ID: 1, Priority: 90, EstCPUMillis: 1500, EstMemMB: 1024, CreatedAt: now},
				RepoID:    1,
				Exclusive: true,
			},
			{
				Item:   domain.QueueItem{ID: 2, Priority: 50, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID: 2,
			},
		}
		plan := PlanBatch(budget, 4, active, cands, nil, now, 1.0)
		if !plan.DrainingForExclusive || len(plan.Selected) != 0 || len(plan.Deferred) != 2 {
			t.Fatalf("expected DrainingForExclusive with 0 selected, got %+v", plan)
		}
	})

	t.Run("exclusive top candidate runs completely alone when idle", func(t *testing.T) {
		cands := []Candidate{
			{
				Item:      domain.QueueItem{ID: 1, Priority: 90, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID:    1,
				Exclusive: true,
			},
			{
				Item:   domain.QueueItem{ID: 2, Priority: 50, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID: 2,
			},
		}
		plan := PlanBatch(budget, 4, nil, cands, nil, now, 1.0)
		if plan.DrainingForExclusive || len(plan.Selected) != 1 || plan.Selected[0].Item.ID != 1 {
			t.Fatalf("expected only exclusive item 1 selected, got %+v", plan)
		}
	})

	t.Run("non-exclusive batch never co-schedules lower-priority exclusive item", func(t *testing.T) {
		cands := []Candidate{
			{
				Item:   domain.QueueItem{ID: 1, Priority: 80, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID: 1,
			},
			{
				Item:      domain.QueueItem{ID: 2, Priority: 70, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID:    2,
				Exclusive: true,
			},
			{
				Item:   domain.QueueItem{ID: 3, Priority: 60, EstCPUMillis: 500, EstMemMB: 256, CreatedAt: now},
				RepoID: 3,
			},
		}
		plan := PlanBatch(budget, 4, nil, cands, nil, now, 1.0)
		if len(plan.Selected) != 2 || plan.Selected[0].Item.ID != 1 || plan.Selected[1].Item.ID != 3 {
			t.Fatalf("expected items 1 and 3 selected (skipping exclusive 2), got %+v", plan.Selected)
		}
		if len(plan.Deferred) != 1 || plan.Deferred[0].Item.ID != 2 {
			t.Fatalf("expected exclusive item 2 deferred, got %+v", plan.Deferred)
		}
	})

	t.Run("active exclusive run blocks all new selections", func(t *testing.T) {
		active := []ActiveSlot{
			{QueueItemID: 99, RepoID: 1, EstCPUMillis: 500, EstMemMB: 256, Exclusive: true},
		}
		cands := []Candidate{
			{Item: domain.QueueItem{ID: 1, Priority: 100, EstCPUMillis: 100, EstMemMB: 64, CreatedAt: now}, RepoID: 2},
		}
		plan := PlanBatch(budget, 4, active, cands, nil, now, 1.0)
		if len(plan.Selected) != 0 || len(plan.Deferred) != 1 {
			t.Fatalf("expected nothing selected alongside active exclusive, got %+v", plan)
		}
	})

	t.Run("multi-repo aging boosts waiting repo past busy higher-priority repo", func(t *testing.T) {
		repoLastRun := map[int64]time.Time{
			1: now,                        // repo 1 just ran
			2: now.Add(-60 * time.Minute), // repo 2 waited 60 minutes
		}
		cands := []Candidate{
			{Item: domain.QueueItem{ID: 1, Priority: 80, EstCPUMillis: 2000, EstMemMB: 1024, CreatedAt: now}, RepoID: 1},
			{Item: domain.QueueItem{ID: 2, Priority: 40, EstCPUMillis: 2000, EstMemMB: 1024, CreatedAt: now.Add(-30 * time.Minute)}, RepoID: 2},
		}
		plan := PlanBatch(budget, 1, nil, cands, repoLastRun, now, 1.0)
		if len(plan.Selected) != 1 || plan.Selected[0].Item.ID != 2 {
			t.Fatalf("expected aged repo 2 item to win over busy repo 1, got %+v", plan.Selected)
		}
	})
}

func TestPropertyFFDBinPackingAndFairness(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 5001))
	baseTime := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	// Part 1: 500 randomized single-round packing & invariant checks.
	for trial := range 500 {
		budget := domain.Budget{
			CPUMillis: 500 + rng.IntN(4000),
			MemoryMB:  512 + rng.IntN(4096),
		}
		maxSlots := 1 + rng.IntN(8)
		agingWeight := 0.5 + rng.Float64()*2.5

		// Generate active slots (either 0..maxSlots normal or 1 exclusive).
		var active []ActiveSlot
		if rng.IntN(6) == 0 {
			active = []ActiveSlot{{
				QueueItemID:  9000,
				RepoID:       1,
				EstCPUMillis: 1 + rng.IntN(budget.CPUMillis),
				EstMemMB:     1 + rng.IntN(budget.MemoryMB),
				Exclusive:    true,
			}}
		} else {
			nActive := rng.IntN(min(4, maxSlots+1))
			remCPU, remMem := budget.CPUMillis, budget.MemoryMB
			for i := range nActive {
				if remCPU <= 10 || remMem <= 10 {
					break
				}
				c := 1 + rng.IntN(remCPU/2+1)
				m := 1 + rng.IntN(remMem/2+1)
				if c > remCPU || m > remMem {
					continue
				}
				active = append(active, ActiveSlot{
					QueueItemID:  int64(8000 + i),
					RepoID:       int64(1 + rng.IntN(4)),
					EstCPUMillis: c,
					EstMemMB:     m,
				})
				remCPU -= c
				remMem -= m
			}
		}

		// Generate mix of normal, exclusive, and oversized candidates across 4 repos.
		nCands := rng.IntN(25)
		cands := make([]Candidate, 0, nCands)
		expectedUnfittable := 0
		for i := range nCands {
			cpu := 1 + rng.IntN(budget.CPUMillis+budget.CPUMillis/3)
			mem := 1 + rng.IntN(budget.MemoryMB+budget.MemoryMB/3)
			if cpu > budget.CPUMillis || mem > budget.MemoryMB {
				expectedUnfittable++
			}
			cands = append(cands, Candidate{
				Item: domain.QueueItem{
					ID:           int64(i + 1),
					Priority:     rng.IntN(100),
					EstCPUMillis: cpu,
					EstMemMB:     mem,
					CreatedAt:    baseTime.Add(-time.Duration(rng.IntN(180)) * time.Minute),
				},
				RepoID:    int64(1 + rng.IntN(4)),
				Exclusive: rng.IntN(6) == 0,
			})
		}

		repoLastRun := map[int64]time.Time{}
		for r := int64(1); r <= 4; r++ {
			if rng.IntN(4) != 0 {
				repoLastRun[r] = baseTime.Add(-time.Duration(rng.IntN(120)) * time.Minute)
			}
		}

		res := PlanBatch(budget, maxSlots, active, cands, repoLastRun, baseTime, agingWeight)

		// Independent invariant assertions beyond PlanBatch's own postconditions.
		if len(res.Unfittable) != expectedUnfittable {
			t.Fatalf("trial %d: unfittable count=%d want=%d", trial, len(res.Unfittable), expectedUnfittable)
		}
		if len(res.Selected)+len(res.Deferred)+len(res.Unfittable) != len(cands) {
			t.Fatalf("trial %d: candidate conservation violated", trial)
		}
		seen := make(map[int64]bool, len(cands))
		for _, s := range res.Selected {
			if seen[s.Item.ID] {
				t.Fatalf("trial %d: duplicate candidate %d", trial, s.Item.ID)
			}
			seen[s.Item.ID] = true
		}
		for _, d := range res.Deferred {
			if seen[d.Item.ID] {
				t.Fatalf("trial %d: duplicate candidate %d", trial, d.Item.ID)
			}
			seen[d.Item.ID] = true
		}
		for _, u := range res.Unfittable {
			if seen[u.Candidate.Item.ID] {
				t.Fatalf("trial %d: duplicate candidate %d", trial, u.Candidate.Item.ID)
			}
			seen[u.Candidate.Item.ID] = true
		}
		if len(res.Selected) > 0 {
			if res.UsedAfter.CPUMillis > budget.CPUMillis || res.UsedAfter.MemoryMB > budget.MemoryMB {
				t.Fatalf("trial %d: budget exceeded: %+v > %+v", trial, res.UsedAfter, budget)
			}
			if len(active)+len(res.Selected) > maxSlots {
				t.Fatalf("trial %d: maxSlots exceeded", trial)
			}
			for _, s := range res.Selected {
				if s.Exclusive && (len(active) != 0 || len(res.Selected) != 1) {
					t.Fatalf("trial %d: exclusive co-scheduled", trial)
				}
			}
		}
		// Determinism check: identical inputs produce identical selected IDs.
		res2 := PlanBatch(budget, maxSlots, active, cands, repoLastRun, baseTime, agingWeight)
		if len(res2.Selected) != len(res.Selected) {
			t.Fatalf("trial %d: non-deterministic selection count", trial)
		}
		for i := range res.Selected {
			if res2.Selected[i].Item.ID != res.Selected[i].Item.ID {
				t.Fatalf("trial %d: non-deterministic selection order", trial)
			}
		}
	}

	// Part 2: Multi-round fairness simulation — verify aging prevents starvation across repos.
	for trial := range 25 {
		budget := domain.Budget{CPUMillis: 2000, MemoryMB: 2048}
		maxSlots := 1 + rng.IntN(3)
		numRepos := 2 + rng.IntN(4) // 2..5 repos
		simNow := baseTime

		repoPrio := make([]int, numRepos)
		repoRuns := make([]int, numRepos)
		repoLast := make(map[int64]time.Time, numRepos)
		for r := range numRepos {
			// Wide base priority spread (e.g., 10 vs 100) to stress aging fairness.
			repoPrio[r] = 10 + rng.IntN(91)
		}

		// Queue of waiting items: each repo always has a fittable item waiting (some exclusive).
		nextID := int64(1)
		waiting := make([]Candidate, 0, numRepos)
		makeItemForRepo := func(r int, created time.Time) Candidate {
			id := nextID
			nextID++
			return Candidate{
				Item: domain.QueueItem{
					ID:           id,
					Priority:     repoPrio[r],
					EstCPUMillis: 500 + rng.IntN(1000),
					EstMemMB:     256 + rng.IntN(1024),
					CreatedAt:    created,
				},
				RepoID:    int64(r + 1),
				Exclusive: r == numRepos-1 && trial%2 == 0, // stress exclusive fairness too!
			}
		}
		for r := range numRepos {
			waiting = append(waiting, makeItemForRepo(r, simNow))
		}

		// Also include one permanent oversized item to ensure it never starves fittable repos.
		oversized := Candidate{
			Item: domain.QueueItem{
				ID:           999999,
				Priority:     1000,
				EstCPUMillis: budget.CPUMillis + 500,
				EstMemMB:     budget.MemoryMB + 500,
				CreatedAt:    simNow.Add(-24 * time.Hour),
			},
			RepoID: 99,
		}

		const rounds = 200
		for range rounds {
			simNow = simNow.Add(5 * time.Minute)
			cands := append([]Candidate{oversized}, waiting...)
			plan := PlanBatch(budget, maxSlots, nil, cands, repoLast, simNow, 1.0)
			if len(plan.Unfittable) != 1 || plan.Unfittable[0].Candidate.Item.ID != oversized.Item.ID {
				t.Fatalf("fairness trial %d: oversized item must be in Unfittable", trial)
			}
			if len(plan.Selected) == 0 {
				t.Fatalf("fairness trial %d: idle scheduler with fittable candidates selected nothing", trial)
			}

			selectedIDs := make(map[int64]bool, len(plan.Selected))
			for _, s := range plan.Selected {
				selectedIDs[s.Item.ID] = true
				rIdx := int(s.RepoID - 1)
				repoRuns[rIdx]++
				repoLast[s.RepoID] = simNow
			}

			// Replace each selected repo's item with a freshly queued item at simNow.
			nextWaiting := make([]Candidate, 0, len(waiting))
			for _, w := range waiting {
				if selectedIDs[w.Item.ID] {
					nextWaiting = append(nextWaiting, makeItemForRepo(int(w.RepoID-1), simNow))
				} else {
					nextWaiting = append(nextWaiting, w)
				}
			}
			waiting = nextWaiting
		}

		for r := range numRepos {
			if repoRuns[r] == 0 {
				t.Fatalf("fairness trial %d: repo %d (prio=%d) starved over %d rounds! runs=%v",
					trial, r+1, repoPrio[r], rounds, repoRuns)
			}
		}
	}
}

func TestPropertyContinuousCursorAndCircuitBreaker(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 5002))
	ctx := context.Background()

	// Run 15 independent randomized histories with varying K (2..4) and chunk sizes.
	for trial := range 15 {
		kLimit := 2 + rng.IntN(3) // 2, 3, or 4
		chunkSize := 2 + rng.IntN(7)
		seedTarget := int64(30 + rng.IntN(40)) // finite target to verify clamping too

		eng, st, _, _, _, clk := newTestHarness(t, nil)
		eng.cfg.ConsecutiveFailureLimit = kLimit

		m := sampleManifest("prop-repo", t.TempDir())
		m.Experiments[0].DefaultChunkSize = chunkSize
		m.Experiments[0].MinChunkSize = 1
		m.Experiments[0].MaxChunkSize = chunkSize * 2
		m.Experiments[0].Continuous.Enabled = true
		m.Experiments[0].Continuous.TargetSeeds = seedTarget

		applied, err := eng.ApplyManifest(ctx, m)
		if err != nil {
			t.Fatalf("trial %d ApplyManifest: %v", trial, err)
		}
		expID := applied.Experiments[0].ID

		// Reference model state.
		var expectedNextSeed int64 = 1
		seenSeeds := make(map[int64]bool)
		streakFP := ""
		streakCount := 0
		modelPaused := false

		fingerprints := []string{"fp-alpha", "fp-beta", "fp-gamma", ""}

		for step := range 45 {
			clk.Advance(time.Second)

			// If paused by circuit breaker, occasionally simulate operator re-enabling after fix!
			if modelPaused {
				if rng.IntN(3) == 0 {
					if _, err := eng.ReleaseExperiment(ctx, domain.MustSlug("prop-repo"), domain.MustSlug("dst-sweep"), "prop-test"); err != nil {
						t.Fatalf("trial %d step %d release: %v", trial, step, err)
					}
					modelPaused = false
					streakFP = ""
					streakCount = 0
				} else {
					// While disabled, RefillContinuous must enqueue nothing.
					rep, err := eng.RefillContinuous(ctx)
					if err != nil {
						t.Fatalf("trial %d step %d RefillContinuous while paused: %v", trial, step, err)
					}
					if len(rep.Enqueued) != 0 {
						t.Fatalf("trial %d step %d paused experiment must not refill", trial, step)
					}
					continue
				}
			}

			rep, err := eng.RefillContinuous(ctx)
			if err != nil {
				t.Fatalf("trial %d step %d RefillContinuous: %v", trial, step, err)
			}

			// Should circuit breaker trip now?
			if streakFP != "" && streakCount >= kLimit {
				if len(rep.TrippedExpIDs) != 1 || rep.TrippedExpIDs[0] != expID {
					t.Fatalf("trial %d step %d expected circuit breaker trip (K=%d, fp=%q), got %+v",
						trial, step, kLimit, streakFP, rep)
				}
				if len(rep.Enqueued) != 0 {
					t.Fatalf("trial %d step %d tripped experiment must not enqueue", trial, step)
				}
				exp, err := st.GetExperimentByID(ctx, expID)
				if err != nil || !exp.Enabled || exp.Quarantine.State != domain.QuarantineQuarantined {
					t.Fatalf("trial %d step %d expected quarantined (still enabled) after trip, enabled=%v state=%v err=%v", trial, step, exp.Enabled, exp.Quarantine.State, err)
				}
				evs, err := st.ListEvents(ctx, store.EventFilter{
					EntityType: "experiment",
					EntityID:   expID,
					EventType:  store.EventItemQuarantined,
				})
				if err != nil || len(evs) == 0 {
					t.Fatalf("trial %d step %d expected item.quarantined event", trial, step)
				}
				modelPaused = true
				continue
			}

			// Breaker should NOT trip!
			if len(rep.TrippedExpIDs) != 0 {
				t.Fatalf("trial %d step %d unexpected circuit breaker trip (streak=%d fp=%q K=%d)",
					trial, step, streakCount, streakFP, kLimit)
			}

			// Check target completion.
			if expectedNextSeed > seedTarget {
				if len(rep.Enqueued) != 0 || len(rep.CompletedExpIDs) != 1 {
					t.Fatalf("trial %d step %d expected target completed (cursor=%d target=%d), got %+v",
						trial, step, expectedNextSeed, seedTarget, rep)
				}
				break
			}

			if len(rep.Enqueued) != 1 {
				t.Fatalf("trial %d step %d expected 1 enqueued chunk, got %+v", trial, step, rep)
			}
			qi := rep.Enqueued[0]

			// Verify contiguous, gap-free, duplicate-free seed interval.
			wantCount := min(int64(chunkSize), seedTarget-expectedNextSeed+1)
			if qi.SeedBase == nil || qi.SeedCount == nil || *qi.SeedBase != expectedNextSeed || *qi.SeedCount != wantCount {
				t.Fatalf("trial %d step %d seed chunk mismatch: got [%v, +%v) want [%d, +%d)",
					trial, step, qi.SeedBase, qi.SeedCount, expectedNextSeed, wantCount)
			}
			for s := *qi.SeedBase; s < *qi.SeedBase+*qi.SeedCount; s++ {
				if seenSeeds[s] {
					t.Fatalf("trial %d step %d duplicate seed %d allocated", trial, step, s)
				}
				seenSeeds[s] = true
			}
			expectedNextSeed += *qi.SeedCount

			// Verify RefillContinuous skips while this queue item is still busy!
			busyRep, err := eng.RefillContinuous(ctx)
			if err != nil {
				t.Fatalf("trial %d step %d busy RefillContinuous: %v", trial, step, err)
			}
			if len(busyRep.Enqueued) != 0 || busyRep.SkippedBusy != 1 {
				t.Fatalf("trial %d step %d expected busy skip, got %+v", trial, step, busyRep)
			}

			// Simulate leasing, running, and finishing the queued item with a random outcome.
			if _, err := st.LeaseQueueItem(ctx, qi.ID, "worker", time.Minute); err != nil {
				t.Fatalf("lease: %v", err)
			}
			if _, err := st.MarkQueueRunning(ctx, qi.ID, "worker"); err != nil {
				t.Fatalf("mark running: %v", err)
			}

			qid := qi.ID
			runRow, err := st.CreateRun(ctx, domain.Run{
				QueueItemID:  &qid,
				ExperimentID: expID,
				Attempt:      1,
				Backend:      domain.BackendLocal,
				Argv:         []string{"echo"},
				SeedBase:     qi.SeedBase,
				SeedCount:    qi.SeedCount,
				Status:       domain.RunRunning,
				ArtifactDir:  fmt.Sprintf("%s/prop/%d", eng.Config().ArtifactRoot, step+1),
				StartedAt:    clk.Now(),
			})
			if err != nil {
				t.Fatalf("CreateRun: %v", err)
			}

			// Choose outcome: bias slightly toward repeating failure fingerprints so trips actually happen!
			var outcome domain.RunStatus
			var fp string
			roll := rng.IntN(10)
			switch {
			case roll < 3:
				outcome = domain.RunPassed
				streakFP = ""
				streakCount = 0
			case roll < 5:
				outcome = domain.RunInfraError
				fp = "infra:timeout"
				// infra_error runs form their own streak (reason infra).
				if streakFP == "<infra>" {
					streakCount++
				} else {
					streakFP = "<infra>"
					streakCount = 1
				}
			default:
				outcome = domain.RunFailed
				if streakFP != "" && streakFP != "<infra>" && rng.IntN(2) == 0 {
					fp = streakFP
				} else {
					fp = fingerprints[rng.IntN(len(fingerprints))]
				}
				if fp == "" {
					streakFP = ""
					streakCount = 0
				} else if fp == streakFP {
					streakCount++
				} else {
					streakFP = fp
					streakCount = 1
				}
			}

			clk.Advance(time.Second)
			if _, err := st.FinishRun(ctx, store.RunFinishUpdate{
				RunID:              runRow.ID,
				Status:             outcome,
				FailureFingerprint: fp,
				FinishedAt:         clk.Now(),
				DurationMS:         1000,
			}, domain.RunResource{
				RunID:      runRow.ID,
				WallMS:     1000,
				RecordedAt: clk.Now(),
			}); err != nil {
				t.Fatalf("FinishRun: %v", err)
			}
			if err := st.CompleteQueueItem(ctx, qi.ID, "worker"); err != nil {
				t.Fatalf("CompleteQueueItem: %v", err)
			}
		}

		// Final conservation check: every seed in [1, expectedNextSeed) was allocated exactly once.
		if int64(len(seenSeeds)) != expectedNextSeed-1 {
			t.Fatalf("trial %d: seed conservation violated: seen=%d expected=%d",
				trial, len(seenSeeds), expectedNextSeed-1)
		}
		for s := int64(1); s < expectedNextSeed; s++ {
			if !seenSeeds[s] {
				t.Fatalf("trial %d: seed gap detected at seed %d", trial, s)
			}
		}
	}
}
