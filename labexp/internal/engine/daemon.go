package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// EventTypeBudgetThrottled is appended to events when host pressure blocks new
// dispatches in the daemon loop.
const EventTypeBudgetThrottled = "budget-throttled"

// RunDaemon runs the bounded supervisor loop until ctx is canceled.
//
// On every PollInterval tick:
//  1. Releases expired queue leases.
//  2. Refills enabled continuous experiments/campaigns (with circuit breaker).
//  3. Checks hostguard pressure (blocking new dispatches without killing active runs).
//  4. Plans a resource-aware FFD batch, leases selected items, and dispatches
//     bounded worker goroutines with lease-renewal heartbeats.
//
// On every HeartbeatInterval tick:
//   - Emits RecordScheduler + RecordHeartbeat + Flush.
//
// On ctx.Done():
//   - Stops dispatching new work, cancels active worker contexts, waits via
//     sync.WaitGroup until every worker finalizes its SQLite run row and exits,
//     flushes telemetry, and returns nil.
func (e *Engine) RunDaemon(ctx context.Context) error {
	if !e.daemonRunning.CompareAndSwap(false, true) {
		return ErrAlreadyRunning
	}
	defer e.daemonRunning.Store(false)

	workerCtx, cancelWorkers := context.WithCancel(context.Background())
	var wg sync.WaitGroup

	// Ensure clean shutdown on every exit path.
	defer func() {
		cancelWorkers()
		wg.Wait()
		flushCtx, cancelFlush := context.WithTimeout(context.Background(), telemetryOpTimeout)
		defer cancelFlush()
		e.refreshCachedCounts(flushCtx)
		e.emitDaemonTelemetry(flushCtx)
	}()

	// Immediate startup tick & heartbeat so callers observe liveness promptly.
	if ctx.Err() == nil {
		e.pollOnce(ctx, workerCtx, &wg)
		e.emitDaemonTelemetry(ctx)
	}

	pollTicker := time.NewTicker(e.cfg.PollInterval)
	defer pollTicker.Stop()

	hbTicker := time.NewTicker(e.cfg.HeartbeatInterval)
	defer hbTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pollTicker.C:
			if ctx.Err() != nil {
				return nil
			}
			e.pollOnce(ctx, workerCtx, &wg)
		case <-hbTicker.C:
			if ctx.Err() != nil {
				return nil
			}
			e.emitDaemonTelemetry(ctx)
		}
	}
}

func (e *Engine) pollOnce(daemonCtx, workerCtx context.Context, wg *sync.WaitGroup) {
	if daemonCtx.Err() != nil {
		return
	}

	// 1. Release expired leases.
	if released, err := e.st.ReleaseExpiredLeases(daemonCtx, e.now()); err != nil {
		if daemonCtx.Err() == nil {
			e.logger.Warn("release expired leases failed", "err", err)
		}
	} else if released > 0 {
		e.logger.Info("released expired queue leases", "count", released)
	}

	// 2. Continuous refill + failure circuit breaker.
	if rep, err := e.RefillContinuous(daemonCtx); err != nil {
		if daemonCtx.Err() == nil {
			e.logger.Warn("continuous refill failed", "err", err)
		}
	} else if len(rep.Enqueued) > 0 || len(rep.TrippedExpIDs) > 0 {
		e.logger.Info("continuous refill completed",
			"enqueued", len(rep.Enqueued),
			"tripped", len(rep.TrippedExpIDs),
			"completed", len(rep.CompletedExpIDs),
		)
	}

	// 3. Refresh cached queue/paused counts for Snapshot().
	e.refreshCachedCounts(daemonCtx)

	// 4. Host pressure guardrail (blocks new dispatches, never kills active work).
	if e.guard != nil {
		dec, err := e.guard.Check(daemonCtx)
		if err != nil {
			if daemonCtx.Err() != nil {
				return
			}
			dec = hostguard.Decision{
				Allowed: false,
				Reasons: []string{err.Error()},
				Reading: dec.Reading,
			}
		}

		e.mu.Lock()
		wasBlocked := e.hostBlockedPrev
		queuedCount := e.queueQueued
		e.lastHostDecision = dec.Clone()
		e.hostBlockedPrev = !dec.Allowed
		e.mu.Unlock()

		if !dec.Allowed {
			e.rejected.Add(1)
			e.logger.Warn("hostguard blocked dispatch", "reasons", dec.Reasons)
			if !wasBlocked || queuedCount > 0 {
				if _, evErr := e.st.AppendEvent(daemonCtx, domain.Event{
					EntityType: "daemon",
					EventType:  EventTypeBudgetThrottled,
					PayloadJSON: domain.EncodePayload(map[string]any{
						"instance":     e.cfg.InstanceID,
						"reasons":      dec.Reasons,
						"load_1m":      dec.Reading.Load1m,
						"mem_avail_mb": dec.Reading.MemAvailMB,
						"disk_free_gb": dec.Reading.DiskFreeGB,
						"queued":       queuedCount,
					}),
				}); evErr != nil && daemonCtx.Err() == nil {
					e.logger.Warn("failed to append budget-throttled event", "err", evErr)
				}
			}
			return
		}
	}

	// 5. Gather scheduling inputs and run pure FFD PlanBatch.
	active, candidates, repoLastRun, expByID, repoByID, err := e.gatherSchedulingInputs(daemonCtx)
	if err != nil {
		if daemonCtx.Err() == nil {
			e.logger.Warn("gather scheduling inputs failed", "err", err)
		}
		return
	}

	dispatchable := candidates[:0]
	for _, candidate := range candidates {
		exp := expByID[candidate.Item.ExperimentID]
		if _, ok := e.runners[exp.Backend]; !ok {
			e.logger.Warn("skipping scheduling: no runner registered for backend",
				"queue_item_id", candidate.Item.ID, "backend", exp.Backend)
			continue
		}
		if !e.itemArtifactAvailable(daemonCtx, exp) {
			continue // queued turn waits until the artifact has a good bundle
		}
		dispatchable = append(dispatchable, candidate)
	}
	plan := PlanBatch(
		e.cfg.Budget,
		e.cfg.MaxConcurrentRuns,
		active,
		dispatchable,
		repoLastRun,
		e.now(),
		e.cfg.AgingWeightPerMin,
	)

	for _, unf := range plan.Unfittable {
		e.logger.Warn("queue item exceeds scheduler budget",
			"queue_item_id", unf.Candidate.Item.ID,
			"repo", unf.Candidate.RepoSlug,
			"experiment", unf.Candidate.ExpSlug,
			"reason", unf.Reason,
		)
	}

	// 6. Lease and launch selected items.
	for _, cand := range plan.Selected {
		if daemonCtx.Err() != nil {
			return
		}
		exp, ok := expByID[cand.Item.ExperimentID]
		if !ok {
			continue
		}
		repo, ok := repoByID[exp.RepoID]
		if !ok {
			continue
		}
		if _, ok := e.reserveSlot(repo, exp, exp.Backend, &cand.Item, ""); !ok {
			continue
		}
		// Each acquisition has its own holder so a stale worker cannot renew
		// or complete a replacement lease, even with the same daemon instance ID.
		holder := "labexp-" + rand.Text()
		leased, err := e.st.AdmitQueueItem(daemonCtx, cand.Item.ID, holder, e.cfg.LeaseTTL, e.admission())
		if err != nil {
			e.removeActiveSlot(cand.Item.ID)
			if errors.Is(err, store.ErrCapacity) || errors.Is(err, store.ErrLeaseConflict) || errors.Is(err, store.ErrInvalidState) || errors.Is(err, store.ErrNotFound) {
				continue
			}
			if daemonCtx.Err() == nil {
				e.logger.Warn("lease queue item failed", "queue_item_id", cand.Item.ID, "err", err)
			}
			continue
		}

		wg.Add(1)
		go e.runQueuedWorker(workerCtx, wg, leased, exp, repo)
	}

	if len(plan.Selected) > 0 {
		e.refreshCachedCounts(daemonCtx)
	}
}

func (e *Engine) runQueuedWorker(
	ctx context.Context,
	wg *sync.WaitGroup,
	item domain.QueueItem,
	exp domain.Experiment,
	repo domain.Repo,
) {
	defer wg.Done()
	defer func() {
		e.removeActiveSlot(item.ID)
		refreshCtx, cancel := context.WithTimeout(context.Background(), finalizeGraceTimeout)
		defer cancel()
		e.refreshCachedCounts(refreshCtx)
	}()

	if ctx.Err() != nil {
		return
	}

	if _, err := e.st.MarkQueueRunning(ctx, item.ID, item.LeaseHolder); err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("mark queue item running failed", "queue_item_id", item.ID, "err", err)
		}
		return
	}

	runCtx, stopRenewal := e.renewExecutionLease(ctx, func(ctx context.Context) error {
		_, err := e.st.RenewQueueLease(ctx, item.ID, item.LeaseHolder, e.cfg.LeaseTTL)
		return err
	})
	defer stopRenewal()

	var duration time.Duration
	if item.DurationSec != nil && *item.DurationSec > 0 {
		duration = time.Duration(*item.DurationSec) * time.Second
	} else if exp.SeedMode == domain.SeedModeDuration {
		duration = time.Duration(resolveDurationSec(exp, 0)) * time.Second
	}

	qid := item.ID
	_, _, runErr := e.executeRun(runCtx, runExecParams{
		slotKey:       item.ID,
		leaseHolder:   item.LeaseHolder,
		repo:          repo,
		exp:           exp,
		backend:       exp.Backend,
		queueItemID:   &qid,
		campaignID:    item.CampaignID,
		attempt:       1,
		seedBase:      item.SeedBase,
		seedCount:     item.SeedCount,
		duration:      duration,
		cycle:         item.Cycle,
		cyclePosition: item.CyclePosition,
	})
	lostLease := stopRenewal()
	finalizeCtx, cancelFinalize := context.WithTimeout(context.Background(), finalizeGraceTimeout)
	defer cancelFinalize()
	defer func() {
		if err := e.st.ReleaseForegroundLease(finalizeCtx, item.LeaseHolder); err != nil {
			e.logger.Warn("release canceled queue capacity failed", "queue_item_id", item.ID, "err", err)
		}
	}()
	if lostLease {
		return
	}
	if runErr != nil && ctx.Err() == nil {
		e.logger.Warn("queued run execution error",
			"queue_item_id", item.ID,
			"experiment_id", exp.ID,
			"err", runErr,
		)
	}

	// Finalize queue item & campaign completion using bounded non-canceled context.
	if err := e.st.CompleteQueueItem(finalizeCtx, item.ID, item.LeaseHolder); err != nil {
		e.logger.Warn("complete queue item failed", "queue_item_id", item.ID, "err", err)
	}
	if item.CampaignID != nil {
		e.maybeCompleteCampaign(finalizeCtx, *item.CampaignID)
	}
}

// renewExecutionLease cancels execution when its lease can no longer be renewed.
// The returned function stops the heartbeat and reports whether the lease was lost.
func (e *Engine) renewExecutionLease(ctx context.Context, renew func(context.Context) error) (context.Context, func() bool) {
	runCtx, cancelRun := context.WithCancel(ctx)
	renewCtx, cancelRenew := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	lost := false
	go func() {
		defer close(done)
		ticker := time.NewTicker(max(time.Nanosecond, e.cfg.LeaseTTL/3))
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				rctx, cancel := context.WithTimeout(renewCtx, finalizeGraceTimeout)
				err := renew(rctx)
				cancel()
				if err != nil {
					if renewCtx.Err() == nil {
						e.logger.Warn("renew execution lease failed", "err", err)
						lost = true
						cancelRun()
					}
					return
				}
			}
		}
	}()
	return runCtx, func() bool {
		cancelRenew()
		<-done
		cancelRun()
		return lost
	}
}

func (e *Engine) emitDaemonTelemetry(ctx context.Context) {
	tctx, cancel := context.WithTimeout(ctx, telemetryOpTimeout)
	defer cancel()

	e.writeHeartbeatFile()
	snap := e.Snapshot().ToTelemetrySnapshot()
	if err := e.emitter.RecordScheduler(tctx, snap); err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("telemetry RecordScheduler failed", "err", err)
		}
	}
	if err := e.emitter.RecordHeartbeat(tctx, e.cfg.InstanceID); err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("telemetry RecordHeartbeat failed", "err", err)
		}
	}
	if err := e.emitter.Flush(tctx); err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("telemetry Flush failed", "err", err)
		}
	}
}

// writeHeartbeatFile records the heartbeat time atomically for the report
// writer. A failure is logged and never stops the daemon.
func (e *Engine) writeHeartbeatFile() {
	path := e.cfg.HeartbeatFile
	if path == "" {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(domain.FormatTime(e.now())+"\n"), 0o644); err != nil {
		e.logger.Warn("heartbeat file write failed", "err", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		e.logger.Warn("heartbeat file rename failed", "err", err)
	}
}
