package engine

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ActiveSlot describes a currently leased or running workload consuming
// scheduler budget and concurrency slots.
type ActiveSlot struct {
	QueueItemID  int64 `json:"queue_item_id,omitempty"`
	RunID        int64 `json:"run_id,omitempty"`
	ExperimentID int64 `json:"experiment_id"`
	RepoID       int64 `json:"repo_id"`
	EstCPUMillis int   `json:"est_cpu_millis"`
	EstMemMB     int   `json:"est_mem_mb"`
	Exclusive    bool  `json:"exclusive"`
}

// Candidate is a ready queued work item considered by PlanBatch.
type Candidate struct {
	Item              domain.QueueItem `json:"item"`
	RepoID            int64            `json:"repo_id"`
	RepoSlug          string           `json:"repo_slug,omitempty"`
	ExpSlug           string           `json:"exp_slug,omitempty"`
	Exclusive         bool             `json:"exclusive"`
	EffectivePriority float64          `json:"effective_priority"`
}

// UnfittableCandidate pairs a candidate whose resource estimate exceeds the
// total configured budget with a human-readable explanation.
type UnfittableCandidate struct {
	Candidate Candidate `json:"candidate"`
	Reason    string    `json:"reason"`
}

// PlanResult is the pure, deterministic scheduling decision produced by PlanBatch.
type PlanResult struct {
	Budget               domain.Budget         `json:"budget"`
	UsedBefore           domain.Budget         `json:"used_before"`
	UsedAfter            domain.Budget         `json:"used_after"`
	Remaining            domain.Budget         `json:"remaining"`
	Selected             []Candidate           `json:"selected"`
	Deferred             []Candidate           `json:"deferred"`
	Unfittable           []UnfittableCandidate `json:"unfittable"`
	DrainingForExclusive bool                  `json:"draining_for_exclusive"`
}

// PlanBatch computes a pure, deterministic, side-effect-free batch selection
// for a single scheduler round.
//
// Rules enforced (and guarded by postcondition assertions):
//  1. Selected items plus active slots never exceed budget.CPUMillis,
//     budget.MemoryMB, or maxSlots.
//  2. Any candidate whose EstCPUMillis > budget.CPUMillis or
//     EstMemMB > budget.MemoryMB is classified in Unfittable (never silently
//     dropped and never blocks smaller candidates).
//  3. Effective priority incorporates item wait age and repo wait age
//     (multi-repo aging fairness) so no fittable repo can starve indefinitely.
//  4. If an active slot is Exclusive, nothing new is selected. If the highest
//     effective-priority fittable candidate is Exclusive:
//     - when len(active) > 0: returns empty Selected with DrainingForExclusive=true
//     so running work drains cleanly without preemption;
//     - when len(active) == 0: selects ONLY that single exclusive candidate.
//  5. Otherwise, packs non-exclusive candidates in priority-ordered FFD order
//     into the remaining (CPU, Memory) budget without co-scheduling any
//     exclusive candidate.
func PlanBatch(
	budget domain.Budget,
	maxSlots int,
	active []ActiveSlot,
	candidates []Candidate,
	repoLastRun map[int64]time.Time,
	now time.Time,
	agingWeight float64,
) PlanResult {
	budget.AssertValid()
	domain.Assert(maxSlots >= 0, "PlanBatch maxSlots must be >= 0")
	domain.Assert(agingWeight >= 0 && !math.IsNaN(agingWeight) && !math.IsInf(agingWeight, 0),
		"PlanBatch agingWeight must be finite and >= 0")

	var usedBefore domain.Budget
	activeHasExclusive := false
	for _, slot := range active {
		domain.Assert(slot.EstCPUMillis >= 0 && slot.EstMemMB >= 0, "ActiveSlot resources must be non-negative")
		usedBefore.CPUMillis += slot.EstCPUMillis
		usedBefore.MemoryMB += slot.EstMemMB
		if slot.Exclusive {
			activeHasExclusive = true
		}
	}

	res := PlanResult{
		Budget:     budget,
		UsedBefore: usedBefore,
		UsedAfter:  usedBefore,
		Remaining:  remainingBudget(budget, usedBefore),
		Selected:   []Candidate{},
		Deferred:   []Candidate{},
		Unfittable: []UnfittableCandidate{},
	}

	if len(candidates) == 0 {
		assertPlanPostconditions(res, budget, maxSlots, active, candidates)
		return res
	}

	fittable := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		domain.Assert(c.Item.EstCPUMillis >= 0 && c.Item.EstMemMB >= 0, "Candidate resources must be non-negative")
		c.EffectivePriority = computeEffectivePriority(c, repoLastRun, now, agingWeight)
		if reason := unfittableReason(c.Item, budget); reason != "" {
			res.Unfittable = append(res.Unfittable, UnfittableCandidate{
				Candidate: c,
				Reason:    reason,
			})
			continue
		}
		fittable = append(fittable, c)
	}

	// Deterministic priority + aging + FFD ordering.
	slices.SortStableFunc(fittable, func(a, b Candidate) int {
		// 1. Higher effective priority first.
		if c := cmp.Compare(b.EffectivePriority, a.EffectivePriority); c != 0 {
			return c
		}
		// 2. Higher base priority first.
		if c := cmp.Compare(b.Item.Priority, a.Item.Priority); c != 0 {
			return c
		}
		// 3. FFD: larger normalized resource footprint first.
		if c := cmp.Compare(normalizedDemand(b.Item, budget), normalizedDemand(a.Item, budget)); c != 0 {
			return c
		}
		// 4. Older queued item first.
		if !a.Item.CreatedAt.Equal(b.Item.CreatedAt) {
			if a.Item.CreatedAt.Before(b.Item.CreatedAt) {
				return -1
			}
			return 1
		}
		// 5. Lower queue item ID first.
		return cmp.Compare(a.Item.ID, b.Item.ID)
	})

	if len(fittable) == 0 {
		assertPlanPostconditions(res, budget, maxSlots, active, candidates)
		return res
	}

	// Never co-schedule anything alongside an already-active exclusive run.
	if activeHasExclusive {
		res.Deferred = append(res.Deferred, fittable...)
		assertPlanPostconditions(res, budget, maxSlots, active, candidates)
		return res
	}

	// Rule 4: highest-effective-priority fittable item is exclusive.
	if fittable[0].Exclusive {
		if len(active) > 0 {
			res.DrainingForExclusive = true
			res.Deferred = append(res.Deferred, fittable...)
			assertPlanPostconditions(res, budget, maxSlots, active, candidates)
			return res
		}
		if maxSlots >= 1 && fitsRemaining(fittable[0].Item, res.Remaining) {
			chosen := fittable[0]
			res.Selected = append(res.Selected, chosen)
			res.UsedAfter.CPUMillis += chosen.Item.EstCPUMillis
			res.UsedAfter.MemoryMB += chosen.Item.EstMemMB
			res.Remaining = remainingBudget(budget, res.UsedAfter)
			res.Deferred = append(res.Deferred, fittable[1:]...)
		} else {
			res.Deferred = append(res.Deferred, fittable...)
		}
		assertPlanPostconditions(res, budget, maxSlots, active, candidates)
		return res
	}

	// Rule 5: pack non-exclusive items via priority-ordered FFD bin-packing.
	remSlots := maxSlots - len(active)
	if remSlots < 0 {
		remSlots = 0
	}
	remCPU := res.Remaining.CPUMillis
	remMem := res.Remaining.MemoryMB

	for _, c := range fittable {
		// Exclusive items never co-schedule with active or selected non-exclusive work.
		if c.Exclusive {
			res.Deferred = append(res.Deferred, c)
			continue
		}
		if remSlots > 0 && c.Item.EstCPUMillis <= remCPU && c.Item.EstMemMB <= remMem {
			res.Selected = append(res.Selected, c)
			res.UsedAfter.CPUMillis += c.Item.EstCPUMillis
			res.UsedAfter.MemoryMB += c.Item.EstMemMB
			remCPU -= c.Item.EstCPUMillis
			remMem -= c.Item.EstMemMB
			remSlots--
		} else {
			res.Deferred = append(res.Deferred, c)
		}
	}
	res.Remaining = remainingBudget(budget, res.UsedAfter)

	assertPlanPostconditions(res, budget, maxSlots, active, candidates)
	return res
}

func computeEffectivePriority(c Candidate, repoLastRun map[int64]time.Time, now time.Time, agingWeight float64) float64 {
	base := float64(c.Item.Priority)
	if agingWeight <= 0 || now.IsZero() {
		return base
	}
	var itemWait time.Duration
	if !c.Item.CreatedAt.IsZero() && now.After(c.Item.CreatedAt) {
		itemWait = now.Sub(c.Item.CreatedAt)
	}
	repoWait := itemWait
	if repoLastRun != nil {
		if last, ok := repoLastRun[c.RepoID]; ok && !last.IsZero() {
			if now.After(last) {
				repoWait = now.Sub(last)
			} else {
				repoWait = 0
			}
		}
	}
	boost := agingBoost(itemWait, repoWait, agingWeight)
	eff := base + boost
	domain.Assert(!math.IsNaN(eff) && !math.IsInf(eff, 0), "effective priority must be finite")
	return eff
}

func agingBoost(itemWait, repoWait time.Duration, agingWeightPerMin float64) float64 {
	if agingWeightPerMin <= 0 {
		return 0
	}
	var totalMins float64
	if itemWait > 0 {
		totalMins += itemWait.Minutes()
	}
	if repoWait > 0 {
		totalMins += repoWait.Minutes()
	}
	boost := totalMins * agingWeightPerMin
	if math.IsInf(boost, 0) || math.IsNaN(boost) {
		return 0
	}
	return boost
}

func unfittableReason(item domain.QueueItem, budget domain.Budget) string {
	cpuOver := item.EstCPUMillis > budget.CPUMillis
	memOver := item.EstMemMB > budget.MemoryMB
	switch {
	case cpuOver && memOver:
		return fmt.Sprintf("requires %dm CPU and %d MiB RAM, exceeding budget (%dm CPU, %d MiB RAM)",
			item.EstCPUMillis, item.EstMemMB, budget.CPUMillis, budget.MemoryMB)
	case cpuOver:
		return fmt.Sprintf("requires %dm CPU, exceeding budget %dm CPU", item.EstCPUMillis, budget.CPUMillis)
	case memOver:
		return fmt.Sprintf("requires %d MiB RAM, exceeding budget %d MiB RAM", item.EstMemMB, budget.MemoryMB)
	default:
		return ""
	}
}

func normalizedDemand(item domain.QueueItem, budget domain.Budget) float64 {
	var d float64
	if budget.CPUMillis > 0 {
		d += float64(item.EstCPUMillis) / float64(budget.CPUMillis)
	}
	if budget.MemoryMB > 0 {
		d += float64(item.EstMemMB) / float64(budget.MemoryMB)
	}
	return d
}

func remainingBudget(budget, used domain.Budget) domain.Budget {
	remCPU := budget.CPUMillis - used.CPUMillis
	if remCPU < 0 {
		remCPU = 0
	}
	remMem := budget.MemoryMB - used.MemoryMB
	if remMem < 0 {
		remMem = 0
	}
	return domain.Budget{CPUMillis: remCPU, MemoryMB: remMem}
}

func fitsRemaining(item domain.QueueItem, rem domain.Budget) bool {
	return item.EstCPUMillis <= rem.CPUMillis && item.EstMemMB <= rem.MemoryMB
}

func assertPlanPostconditions(
	res PlanResult,
	budget domain.Budget,
	maxSlots int,
	active []ActiveSlot,
	candidates []Candidate,
) {
	// Conservation: every candidate is accounted for exactly once.
	domain.Assertf(
		len(res.Selected)+len(res.Deferred)+len(res.Unfittable) == len(candidates),
		"PlanBatch partition conservation violated: selected=%d deferred=%d unfittable=%d total=%d",
		len(res.Selected), len(res.Deferred), len(res.Unfittable), len(candidates),
	)

	// Unfittable items truly exceed budget.
	for _, u := range res.Unfittable {
		domain.Assert(
			u.Candidate.Item.EstCPUMillis > budget.CPUMillis || u.Candidate.Item.EstMemMB > budget.MemoryMB,
			"Unfittable candidate must exceed budget CPU or memory",
		)
		domain.Assert(u.Reason != "", "Unfittable candidate must include a reason")
	}

	// Active exclusivity check.
	activeExclusive := false
	for _, s := range active {
		if s.Exclusive {
			activeExclusive = true
			break
		}
	}
	if activeExclusive {
		domain.Assert(len(res.Selected) == 0, "cannot select new items while an exclusive run is active")
	}

	if res.DrainingForExclusive {
		domain.Assert(len(res.Selected) == 0, "DrainingForExclusive must not select items")
		domain.Assert(len(active) > 0, "DrainingForExclusive requires active runs")
	}

	if len(res.Selected) > 0 {
		// Slot and budget bounds.
		domain.Assertf(
			len(active)+len(res.Selected) <= maxSlots,
			"PlanBatch exceeded maxSlots: active=%d selected=%d max=%d",
			len(active), len(res.Selected), maxSlots,
		)
		domain.Assertf(
			res.UsedAfter.CPUMillis <= budget.CPUMillis && res.UsedAfter.MemoryMB <= budget.MemoryMB,
			"PlanBatch exceeded budget: used=(%dm,%dMiB) budget=(%dm,%dMiB)",
			res.UsedAfter.CPUMillis, res.UsedAfter.MemoryMB, budget.CPUMillis, budget.MemoryMB,
		)

		// Exclusive isolation.
		hasSelectedExclusive := false
		var selCPU, selMem int
		for _, s := range res.Selected {
			selCPU += s.Item.EstCPUMillis
			selMem += s.Item.EstMemMB
			if s.Exclusive {
				hasSelectedExclusive = true
			}
		}
		if hasSelectedExclusive {
			domain.Assert(len(active) == 0 && len(res.Selected) == 1,
				"exclusive candidate must run completely alone")
		}
		domain.Assert(res.UsedAfter.CPUMillis == res.UsedBefore.CPUMillis+selCPU,
			"UsedAfter CPU must equal UsedBefore + Selected CPU")
		domain.Assert(res.UsedAfter.MemoryMB == res.UsedBefore.MemoryMB+selMem,
			"UsedAfter Mem must equal UsedBefore + Selected Mem")
	}

	res.Remaining.AssertValid()
}
