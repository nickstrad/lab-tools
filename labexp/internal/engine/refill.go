package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// RefillReport summarizes one continuous refill pass.
type RefillReport struct {
	Enqueued []domain.QueueItem `json:"enqueued"`
	// TrippedExpIDs lists experiments newly quarantined by this pass.
	TrippedExpIDs   []int64          `json:"tripped_experiment_ids"`
	Quarantine      QuarantineReport `json:"quarantine"`
	CompletedExpIDs []int64          `json:"completed_experiment_ids"`
	SkippedBusy     int              `json:"skipped_busy"`
}

type continuousTarget struct {
	exp         domain.Experiment
	campaign    *domain.Campaign
	chunkSize   int
	priority    int
	seedTarget  int64
	durationSec *int
}

// RefillContinuous first reconciles quarantine state (trip, probation, release;
// see quarantine.go), then scans enabled continuous experiments and active
// continuous campaigns, skips quarantined items, and otherwise advances seed
// cursors atomically and enqueues the next sized chunk for each idle
// experiment. A quarantined item never stalls the others: it is skipped, not
// waited on.
func (e *Engine) RefillContinuous(ctx context.Context) (RefillReport, error) {
	report := RefillReport{
		Enqueued:        []domain.QueueItem{},
		TrippedExpIDs:   []int64{},
		CompletedExpIDs: []int64{},
		Quarantine:      newQuarantineReport(),
	}

	qrep, err := e.ReconcileQuarantine(ctx)
	if err != nil {
		// A failing quarantine pass must not stall refill of other items:
		// log and carry on with the state as stored.
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		e.logger.Warn("quarantine reconcile failed", "err", err)
	}
	report.Quarantine = qrep
	report.TrippedExpIDs = append(report.TrippedExpIDs, qrep.Quarantined...)

	targets, err := e.collectContinuousTargets(ctx)
	if err != nil {
		return report, err
	}

	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return report, err
		}

		// 1. Skip if experiment already has queued, leased, or running work.
		busy, err := e.st.ListQueueItems(ctx, store.QueueFilter{
			ExperimentID: t.exp.ID,
			Statuses:     []domain.QueueStatus{domain.QueueQueued, domain.QueueLeased, domain.QueueRunning},
			Limit:        1,
		})
		if err != nil {
			return report, fmt.Errorf("refill check busy for exp %d: %w", t.exp.ID, err)
		}
		if len(busy) > 0 {
			report.SkippedBusy++
			continue
		}

		// 2. Quarantine: a quarantined item gets no new work; an item on
		// probation gets exactly one turn.
		switch t.exp.Quarantine.State.Normalized() {
		case domain.QuarantineQuarantined:
			continue
		case domain.QuarantineProbation:
			inFlight, err := e.probationTurnInFlight(ctx, t.exp)
			if err != nil {
				return report, fmt.Errorf("refill probation check for exp %d: %w", t.exp.ID, err)
			}
			if inFlight {
				report.SkippedBusy++
				continue
			}
		}

		// 2b. An artifact-bound item with no good bundle skips its turn.
		if !e.itemArtifactAvailable(ctx, t.exp) {
			continue
		}

				// 3. Size the next turn from the rolling profile (shared with the
		// rotation scheduler).
		var campID *int64
		if t.campaign != nil {
			id := t.campaign.ID
			campID = &id
		}
		item, built, err := e.buildTurnItem(ctx, t)
		if err != nil {
			return report, err
		}
		if built == turnExhausted {
			if t.campaign != nil {
				if err := e.st.UpdateCampaignStatus(ctx, t.campaign.ID, domain.CampaignCompleted); err != nil {
					e.logger.Warn("failed to complete continuous campaign at seed target",
						"campaign_id", t.campaign.ID, "err", err)
				}
			}
			report.CompletedExpIDs = append(report.CompletedExpIDs, t.exp.ID)
			continue
		}

		var enqueued domain.QueueItem
		err = e.st.WriteQueue(ctx, func(w *store.QueueWriter) error {
			ready, err := w.CanRefill(ctx, t.exp.ID, t.exp.SeedCursor, campID)
			if err != nil || !ready {
				return err
			}
			if item.SeedCount != nil {
				if _, err := w.AdvanceSeedCursor(ctx, t.exp.ID, *item.SeedCount); err != nil {
					return err
				}
			}
			enqueued, err = w.EnqueueItem(ctx, item)
			return err
		})
		if err != nil {
			return report, fmt.Errorf("refill enqueue for exp %d: %w", t.exp.ID, err)
		}
		if enqueued.ID == 0 {
			report.SkippedBusy++
			continue
		}
		e.accepted.Add(1)
		report.Enqueued = append(report.Enqueued, enqueued)
	}

	if err := e.rotationPass(ctx, &report); err != nil {
		return report, err
	}

	if len(report.Enqueued) > 0 {
		e.refreshCachedCounts(ctx)
	}
	return report, nil
}

type turnBuild int

const (
	turnReady turnBuild = iota
	// turnExhausted means a seeded item has covered its seed target.
	turnExhausted
)

// buildTurnItem sizes the next unit of work for t: for seeded items the next
// chunk from the seed cursor (adaptive size), for duration items one time
// box, for seedless items one run. It does not write anything.
func (e *Engine) buildTurnItem(ctx context.Context, t continuousTarget) (domain.QueueItem, turnBuild, error) {
	prof, profErr := e.st.GetResourceProfile(ctx, t.exp.ID)
	hasProf := profErr == nil
	if profErr != nil && !errors.Is(profErr, store.ErrNotFound) {
		return domain.QueueItem{}, turnReady, fmt.Errorf("refill profile for exp %d: %w", t.exp.ID, profErr)
	}
	var campID *int64
	if t.campaign != nil {
		id := t.campaign.ID
		campID = &id
	}
	if t.exp.SeedMode.UsesSeeds() {
		// SeedCursor starts at 1, so covering target N seeds advances cursor to N+1.
		if t.seedTarget > 0 && t.exp.SeedCursor > t.seedTarget {
			return domain.QueueItem{}, turnExhausted, nil
		}
		chunkSize := resolveChunkSize(t.exp, prof, hasProf, t.chunkSize)
		count := int64(chunkSize)
		if t.seedTarget > 0 {
			rem := t.seedTarget - t.exp.SeedCursor + 1
			if rem <= 0 {
				return domain.QueueItem{}, turnExhausted, nil
			}
			if count > rem {
				count = rem
			}
		}
		estCPU, estMem, estDur := estimateQueueResources(t.exp, prof, hasProf, nil)
		base, cnt := t.exp.SeedCursor, count
		return domain.QueueItem{
			CampaignID:     campID,
			ExperimentID:   t.exp.ID,
			Priority:       t.priority,
			SeedBase:       &base,
			SeedCount:      &cnt,
			EstCPUMillis:   estCPU,
			EstMemMB:       estMem,
			EstDurationSec: estDur,
			Status:         domain.QueueQueued,
		}, turnReady, nil
	}
	var durSec *int
	if t.exp.SeedMode == domain.SeedModeDuration {
		if t.durationSec != nil && *t.durationSec > 0 {
			d := *t.durationSec
			durSec = &d
		} else {
			d := resolveDurationSec(t.exp, 0)
			durSec = &d
		}
	}
	estCPU, estMem, estDur := estimateQueueResources(t.exp, prof, hasProf, durSec)
	return domain.QueueItem{
		CampaignID:     campID,
		ExperimentID:   t.exp.ID,
		Priority:       t.priority,
		DurationSec:    durSec,
		EstCPUMillis:   estCPU,
		EstMemMB:       estMem,
		EstDurationSec: estDur,
		Status:         domain.QueueQueued,
	}, turnReady, nil
}

func (e *Engine) collectContinuousTargets(ctx context.Context) ([]continuousTarget, error) {
	enabled := true
	enabledExps, err := e.st.ListExperiments(ctx, store.ExperimentFilter{Enabled: &enabled})
	if err != nil {
		return nil, err
	}
	expByID := make(map[int64]domain.Experiment, len(enabledExps))
	for _, ex := range enabledExps {
		expByID[ex.ID] = ex
	}

	activeCamps, err := e.st.ListCampaigns(ctx, store.CampaignFilter{Status: domain.CampaignActive})
	if err != nil {
		return nil, err
	}

	targetsByExp := make(map[int64]continuousTarget)
	var order []int64

	// 1. Active continuous campaigns whose experiment is enabled.
	for i := range activeCamps {
		c := activeCamps[i]
		if c.GoalType != domain.GoalContinuous {
			continue
		}
		ex, ok := expByID[c.ExperimentID]
		if !ok {
			continue
		}
		if _, exists := targetsByExp[ex.ID]; exists {
			continue
		}
		var cp campaignParams
		if len(c.ParamsJSON) > 0 {
			_ = json.Unmarshal(c.ParamsJSON, &cp)
		}
		prio := ex.Priority
		if cp.Priority != nil {
			prio = *cp.Priority
		}
		target := ex.SeedTarget
		if cp.TargetSeeds > 0 {
			target = cp.TargetSeeds
		} else if c.SeedEnd != nil && *c.SeedEnd > 0 {
			target = *c.SeedEnd
		}
		campCopy := c
		targetsByExp[ex.ID] = continuousTarget{
			exp:         ex,
			campaign:    &campCopy,
			chunkSize:   cp.ChunkSize,
			priority:    prio,
			seedTarget:  target,
			durationSec: c.DurationSec,
		}
		order = append(order, ex.ID)
	}

	// 2. Enabled experiments with spec.continuous.enabled = true.
	for _, ex := range enabledExps {
		if !ex.Spec.Continuous.Enabled || ex.Spec.Rotation.Active() {
			continue // rotation items are driven by the cycle (rotation.go)
		}
		if _, exists := targetsByExp[ex.ID]; exists {
			continue
		}
		prio := ex.Priority
		if ex.Spec.Continuous.Priority > 0 {
			prio = ex.Spec.Continuous.Priority
		}
		targetsByExp[ex.ID] = continuousTarget{
			exp:        ex,
			priority:   prio,
			seedTarget: ex.SeedTarget,
		}
		order = append(order, ex.ID)
	}

	out := make([]continuousTarget, 0, len(order))
	for _, id := range order {
		out = append(out, targetsByExp[id])
	}
	return out, nil
}
