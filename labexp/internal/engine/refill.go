package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// EventTypeCircuitBreakerTripped is recorded in the append-only events table
// when consecutive identical failure fingerprints auto-pause an experiment.
const EventTypeCircuitBreakerTripped = "circuit-breaker-tripped"

// RefillReport summarizes one continuous refill pass.
type RefillReport struct {
	Enqueued        []domain.QueueItem `json:"enqueued"`
	TrippedExpIDs   []int64            `json:"tripped_experiment_ids"`
	CompletedExpIDs []int64            `json:"completed_experiment_ids"`
	SkippedBusy     int                `json:"skipped_busy"`
}

// ShouldTripCircuitBreaker inspects runs (ordered newest-first) and reports
// whether the most recent limit terminal runs after afterRunID all failed with
// the same non-empty FailureFingerprint.
func ShouldTripCircuitBreaker(runs []domain.Run, limit int, afterRunID int64) (tripped bool, fingerprint string, newestRunID int64) {
	if limit <= 0 {
		return false, "", 0
	}
	checked := 0
	var targetFP string
	for _, r := range runs {
		if r.ID <= afterRunID {
			continue
		}
		if !r.Status.Terminal() {
			continue
		}
		if checked == 0 {
			newestRunID = r.ID
		}
		if r.Status != domain.RunFailed || r.FailureFingerprint == "" {
			return false, "", 0
		}
		if checked == 0 {
			targetFP = r.FailureFingerprint
		} else if r.FailureFingerprint != targetFP {
			return false, "", 0
		}
		checked++
		if checked == limit {
			domain.Assert(targetFP != "" && newestRunID > afterRunID, "circuit breaker trip postcondition")
			return true, targetFP, newestRunID
		}
	}
	return false, "", 0
}

type continuousTarget struct {
	exp         domain.Experiment
	campaign    *domain.Campaign
	chunkSize   int
	priority    int
	seedTarget  int64
	durationSec *int
}

// RefillContinuous scans enabled continuous experiments and active continuous
// campaigns, trips the consecutive-failure circuit breaker when K identical
// failures occur in a row, and otherwise advances seed cursors atomically and
// enqueues the next sized chunk for each idle experiment.
func (e *Engine) RefillContinuous(ctx context.Context) (RefillReport, error) {
	report := RefillReport{
		Enqueued:        []domain.QueueItem{},
		TrippedExpIDs:   []int64{},
		CompletedExpIDs: []int64{},
	}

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

		// 2. Check consecutive-failure circuit breaker.
		tripped, fp, err := e.checkAndTripCircuitBreaker(ctx, t.exp, t.campaign)
		if err != nil {
			return report, fmt.Errorf("refill circuit breaker for exp %d: %w", t.exp.ID, err)
		}
		if tripped {
			e.logger.Warn("circuit breaker tripped; experiment paused",
				"experiment_id", t.exp.ID,
				"repo", t.exp.RepoSlug.String(),
				"experiment", t.exp.Slug.String(),
				"fingerprint", fp,
				"limit", e.cfg.ConsecutiveFailureLimit,
			)
			report.TrippedExpIDs = append(report.TrippedExpIDs, t.exp.ID)
			continue
		}

		// 3. Load rolling profile for chunk sizing & resource estimation.
		prof, profErr := e.st.GetResourceProfile(ctx, t.exp.ID)
		hasProf := profErr == nil
		if profErr != nil && !errors.Is(profErr, store.ErrNotFound) {
			return report, fmt.Errorf("refill profile for exp %d: %w", t.exp.ID, profErr)
		}

		var campID *int64
		if t.campaign != nil {
			id := t.campaign.ID
			campID = &id
		}

		var item domain.QueueItem
		if t.exp.SeedMode.UsesSeeds() {
			// Check whether target seed frontier has been reached.
			// SeedCursor starts at 1, so covering target N seeds advances cursor to N+1.
			if t.seedTarget > 0 && t.exp.SeedCursor > t.seedTarget {
				if t.campaign != nil {
					if err := e.st.UpdateCampaignStatus(ctx, t.campaign.ID, domain.CampaignCompleted); err != nil {
						e.logger.Warn("failed to complete continuous campaign at seed target",
							"campaign_id", t.campaign.ID, "err", err)
					}
				}
				report.CompletedExpIDs = append(report.CompletedExpIDs, t.exp.ID)
				continue
			}

			chunkSize := resolveChunkSize(t.exp, prof, hasProf, t.chunkSize)
			count := int64(chunkSize)
			if t.seedTarget > 0 {
				rem := t.seedTarget - t.exp.SeedCursor + 1
				if rem <= 0 {
					report.CompletedExpIDs = append(report.CompletedExpIDs, t.exp.ID)
					continue
				}
				if count > rem {
					count = rem
				}
			}

			estCPU, estMem, estDur := estimateQueueResources(t.exp, prof, hasProf, nil)
			base, cnt := t.exp.SeedCursor, count
			item = domain.QueueItem{
				CampaignID:     campID,
				ExperimentID:   t.exp.ID,
				Priority:       t.priority,
				SeedBase:       &base,
				SeedCount:      &cnt,
				EstCPUMillis:   estCPU,
				EstMemMB:       estMem,
				EstDurationSec: estDur,
				Status:         domain.QueueQueued,
			}
		} else {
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
			item = domain.QueueItem{
				CampaignID:     campID,
				ExperimentID:   t.exp.ID,
				Priority:       t.priority,
				DurationSec:    durSec,
				EstCPUMillis:   estCPU,
				EstMemMB:       estMem,
				EstDurationSec: estDur,
				Status:         domain.QueueQueued,
			}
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

	if len(report.Enqueued) > 0 || len(report.TrippedExpIDs) > 0 {
		e.refreshCachedCounts(ctx)
	}
	return report, nil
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
		if !ex.Spec.Continuous.Enabled {
			continue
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

func (e *Engine) checkAndTripCircuitBreaker(ctx context.Context, exp domain.Experiment, camp *domain.Campaign) (bool, string, error) {
	limit := e.cfg.ConsecutiveFailureLimit
	if limit <= 0 {
		return false, "", nil
	}

	var afterRunID int64
	tripEvents, err := e.st.ListEvents(ctx, store.EventFilter{
		EntityType: "experiment",
		EntityID:   exp.ID,
		EventType:  EventTypeCircuitBreakerTripped,
		Limit:      1,
	})
	if err != nil {
		return false, "", err
	}
	if len(tripEvents) > 0 {
		var payload struct {
			LastRunID int64 `json:"last_run_id"`
		}
		if err := json.Unmarshal(tripEvents[0].PayloadJSON, &payload); err == nil && payload.LastRunID > 0 {
			afterRunID = payload.LastRunID
		}
	}

	// Fetch a small buffer beyond limit so non-terminal runs don't starve the window.
	recent, err := e.st.ListRuns(ctx, store.RunFilter{
		ExperimentID: exp.ID,
		Limit:        limit + 4,
	})
	if err != nil {
		return false, "", err
	}

	tripped, fp, newestRunID := ShouldTripCircuitBreaker(recent, limit, afterRunID)
	if !tripped {
		return false, "", nil
	}

	if err := e.st.SetExperimentEnabled(ctx, exp.ID, false); err != nil {
		return false, "", err
	}
	if camp != nil && camp.Status == domain.CampaignActive {
		if err := e.st.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignPaused); err != nil {
			e.logger.Warn("failed to pause campaign on circuit breaker trip",
				"campaign_id", camp.ID, "err", err)
		}
	}

	expID := exp.ID
	if _, err := e.st.AppendEvent(ctx, domain.Event{
		EntityType: "experiment",
		EntityID:   &expID,
		EventType:  EventTypeCircuitBreakerTripped,
		PayloadJSON: domain.EncodePayload(map[string]any{
			"repo_slug":            exp.RepoSlug.String(),
			"experiment_slug":      exp.Slug.String(),
			"failure_fingerprint":  fp,
			"consecutive_failures": limit,
			"last_run_id":          newestRunID,
		}),
	}); err != nil {
		return true, fp, err
	}

	return true, fp, nil
}
