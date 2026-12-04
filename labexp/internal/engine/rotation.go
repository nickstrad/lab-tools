package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	mrand "math/rand/v2"
	"slices"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// Explicit cycle scheduler (plan section 4, build item B3).
//
// Members are the enabled experiments with spec.rotation.enabled that are not
// quarantined. A cycle gives every member `weight` turns. Each refill pass
// enqueues the next due turn for every member that has none in flight; the
// existing FFD scheduler then packs the queued items into the budget. A
// cycle ends when no member has a turn left to take or in flight; the cycle
// number then increments, forever. A slow member therefore delays only the
// cycle boundary, never another member's turn.

// rotationMemberRef is the cycle's view of one member.
type rotationMemberRef struct {
	exp    domain.Experiment
	weight int
}

// cycleOrder returns the order in which the members take their turns in the
// given cycle, as experiment ids, plus the PRNG seed used (0 for round-robin).
//
// Round-robin follows labexp/labext/queue.yaml: items in queue position order
// (set by `labexp registry sync`), then any unlisted members by (repo slug,
// experiment slug). Shuffle draws a permutation of that list from a PRNG
// seeded by H(policySeed, cycle), so the order is reproducible from the
// recorded seed.
func cycleOrder(mode string, policySeed, cycle int64, members []domain.Experiment) (order []int64, cycleSeed int64) {
	sorted := slices.Clone(members)
	slices.SortFunc(sorted, func(a, b domain.Experiment) int {
		switch {
		case a.QueuePosition != nil && b.QueuePosition != nil:
			if c := cmp.Compare(*a.QueuePosition, *b.QueuePosition); c != 0 {
				return c
			}
		case a.QueuePosition != nil:
			return -1
		case b.QueuePosition != nil:
			return 1
		}
		if c := strings.Compare(a.RepoSlug.String(), b.RepoSlug.String()); c != 0 {
			return c
		}
		return strings.Compare(a.Slug.String(), b.Slug.String())
	})
	order = make([]int64, len(sorted))
	for i, m := range sorted {
		order[i] = m.ID
	}
	if mode != domain.RotationOrderShuffle {
		return order, 0
	}
	cycleSeed = cycleSeedOf(policySeed, cycle)
	rng := mrand.New(mrand.NewPCG(uint64(cycleSeed), bits.RotateLeft64(uint64(cycleSeed), 32)^0x9e3779b97f4a7c15))
	rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	return order, cycleSeed
}

// cycleSeedOf is H(policySeed, cycle): the first 8 bytes of SHA-256 over both.
func cycleSeedOf(policySeed, cycle int64) int64 {
	var buf [16]byte
	binary.BigEndian.PutUint64(buf[:8], uint64(policySeed))
	binary.BigEndian.PutUint64(buf[8:], uint64(cycle))
	sum := sha256.Sum256(buf[:])
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// rotationMembers lists the current members, sorted by (repo, experiment).
func (e *Engine) rotationMembers(ctx context.Context) ([]domain.Experiment, error) {
	enabled := true
	exps, err := e.st.ListExperiments(ctx, store.ExperimentFilter{Enabled: &enabled})
	if err != nil {
		return nil, err
	}
	var out []domain.Experiment
	for _, ex := range exps {
		if ex.Spec.Rotation.Active() && ex.Quarantine.State.Normalized() != domain.QuarantineQuarantined {
			out = append(out, ex)
		}
	}
	return out, nil
}

// memberStatus is one member's situation in the current pass.
type memberStatus struct {
	exp      domain.Experiment
	inFlight bool // queued/leased/running work, or a probation verdict still pending
	due      bool // has a turn left this cycle and the turn is due
	item     domain.QueueItem
}

// rotationPolicySeed picks the policy seed for a new cycle: the explicit flag,
// else the one already recorded, else (shuffle only) a fresh random one.
func (e *Engine) rotationPolicySeed(prev int64) int64 {
	if e.cfg.RotationOrder != domain.RotationOrderShuffle {
		return 0
	}
	if e.cfg.RotationSeed != 0 {
		return e.cfg.RotationSeed
	}
	if prev != 0 {
		return prev
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	if s := int64(binary.BigEndian.Uint64(b[:]) >> 1); s != 0 {
		return s
	}
	return 1
}

// newCycleState builds the state of a fresh cycle over members.
func (e *Engine) newCycleState(cycle int64, prevSeed int64, members []domain.Experiment) domain.RotationState {
	seed := e.rotationPolicySeed(prevSeed)
	order, cseed := cycleOrder(e.cfg.RotationOrder, seed, cycle, members)
	st := domain.RotationState{
		Cycle: cycle, Mode: e.cfg.RotationOrder, PolicySeed: seed, CycleSeed: cseed,
		Order: order, Weights: map[int64]int{}, Issued: map[int64]int{},
	}
	for _, m := range members {
		st.Weights[m.ID] = m.Spec.Rotation.EffectiveWeight()
		st.Issued[m.ID] = 0
	}
	return st
}

func slugOf(exps map[int64]domain.Experiment, id int64) string {
	if x, ok := exps[id]; ok {
		return x.RepoSlug.String() + "/" + x.Slug.String()
	}
	return fmt.Sprintf("exp-%d", id)
}

func cycleStartedPayload(st domain.RotationState, byID map[int64]domain.Experiment) map[string]any {
	order := make([]string, 0, len(st.Order))
	for _, id := range st.Order {
		order = append(order, slugOf(byID, id))
	}
	return map[string]any{
		"cycle": st.Cycle, "order": order, "mode": st.Mode,
		"seed": st.PolicySeed, "cycle_seed": st.CycleSeed,
	}
}

// rotationPass advances the cycle scheduler by at most one cycle boundary and
// enqueues every due turn. It is called by RefillContinuous after quarantine
// reconciliation, so quarantined items are already excluded.
func (e *Engine) rotationPass(ctx context.Context, report *RefillReport) error {
	members, err := e.rotationMembers(ctx)
	if err != nil {
		return fmt.Errorf("rotation members: %w", err)
	}
	st, err := e.st.GetRotationState(ctx)
	have := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("rotation state: %w", err)
	}
	if have {
		e.rotationCycle.Store(st.Cycle)
	}
	if len(members) == 0 {
		return nil // nothing to cycle; hold the position
	}
	byID := make(map[int64]domain.Experiment, len(members))
	for _, m := range members {
		byID[m.ID] = m
	}

	if !have {
		st = e.newCycleState(1, 0, members)
		if err := e.saveRotation(ctx, st, rotationEvent{store.EventRotationCycleStarted, cycleStartedPayload(st, byID)}); err != nil {
			return err
		}
		e.rotationCycle.Store(st.Cycle)
		e.logger.Info("rotation cycle started", "cycle", st.Cycle, "members", len(members), "mode", st.Mode)
	}

	for iter := 0; iter < 2; iter++ {
		// Members that joined (new, or released from quarantine) take their
		// turns after the members already in this cycle.
		joined := false
		for _, m := range members {
			if _, ok := st.Weights[m.ID]; !ok {
				st.Order = append(st.Order, m.ID)
				st.Weights[m.ID] = m.Spec.Rotation.EffectiveWeight()
				st.Issued[m.ID] = 0
				joined = true
			}
		}
		if joined {
			if err := e.saveRotation(ctx, st); err != nil {
				return err
			}
		}

		statuses := e.rotationStatuses(ctx, st, byID)
		inFlight, pending, skipped := false, false, []string{}
		for _, id := range st.Order {
			ms, ok := statuses[id]
			if !ok {
				continue // not a member right now (quarantined, disabled): owes nothing
			}
			if ms.inFlight {
				inFlight = true
			} else if st.Issued[id] < st.Weights[id] {
				if ms.due {
					pending = true
				} else {
					skipped = append(skipped, slugOf(byID, id))
				}
			}
		}
		if iter == 0 && st.Position > 0 && !inFlight && !pending {
			// Every member has had its turns (or is skipped): next cycle.
			prev := st
			slices.Sort(skipped)
			next := e.newCycleState(prev.Cycle+1, prev.PolicySeed, members)
			if err := e.saveRotation(ctx, next,
				rotationEvent{store.EventRotationCycleCompleted, map[string]any{"cycle": prev.Cycle, "turns": prev.Position, "skipped": skipped}},
				rotationEvent{store.EventRotationCycleStarted, cycleStartedPayload(next, byID)},
			); err != nil {
				return err
			}
			st = next
			e.rotationCycle.Store(st.Cycle)
			e.logger.Info("rotation cycle started", "cycle", st.Cycle, "completed_turns", prev.Position, "skipped", len(skipped))
			continue // re-evaluate the new cycle's due turns
		}

		return e.issueTurns(ctx, st, statuses, report)
	}
	return nil
}

// issueTurns enqueues the next due turn of every idle member, in cycle order
// (round-major, so weight-2 members come around again after everyone's first).
func (e *Engine) issueTurns(ctx context.Context, st domain.RotationState, statuses map[int64]*memberStatus, report *RefillReport) error {
	maxRound := 0
	for _, id := range st.Order {
		maxRound = max(maxRound, st.Weights[id])
	}
	for round := 1; round <= maxRound; round++ {
		for _, id := range st.Order {
			ms, ok := statuses[id]
			if !ok || ms.inFlight || !ms.due || st.Weights[id] < round || st.Issued[id] >= round {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			next := st.Clone()
			next.Issued[id]++
			next.Position++
			item := ms.item
			item.Cycle, item.CyclePosition = st.Cycle, next.Position
			enq, err := e.enqueueRotationTurn(ctx, ms.exp, item, next)
			if err != nil {
				return fmt.Errorf("rotation enqueue for exp %d: %w", id, err)
			}
			if enq.ID == 0 {
				report.SkippedBusy++
				continue
			}
			st = next
			ms.inFlight = true
			e.accepted.Add(1)
			report.Enqueued = append(report.Enqueued, enq)
		}
	}
	return nil
}

// enqueueRotationTurn enqueues one turn and persists the advanced state in the
// same transaction. It returns a zero item when the experiment changed under
// us (cursor moved, disabled, or new work appeared).
func (e *Engine) enqueueRotationTurn(ctx context.Context, exp domain.Experiment, item domain.QueueItem, next domain.RotationState) (domain.QueueItem, error) {
	var enqueued domain.QueueItem
	err := e.st.WriteQueue(ctx, func(w *store.QueueWriter) error {
		ready, err := w.CanRefill(ctx, exp.ID, exp.SeedCursor, nil)
		if err != nil || !ready {
			return err
		}
		if item.SeedCount != nil {
			if _, err := w.AdvanceSeedCursor(ctx, exp.ID, *item.SeedCount); err != nil {
				return err
			}
		}
		if enqueued, err = w.EnqueueItem(ctx, item); err != nil {
			return err
		}
		return w.PutRotationState(ctx, next)
	})
	return enqueued, err
}

type rotationEvent struct {
	typ     string
	payload map[string]any
}

// saveRotation persists st and the given events atomically.
func (e *Engine) saveRotation(ctx context.Context, st domain.RotationState, events ...rotationEvent) error {
	return e.st.WriteQueue(ctx, func(w *store.QueueWriter) error {
		for _, ev := range events {
			if err := w.AppendRotationEvent(ctx, ev.typ, ev.payload); err != nil {
				return err
			}
		}
		return w.PutRotationState(ctx, st)
	})
}

// rotationStatuses evaluates every current member for this pass. A member that
// cannot be evaluated is treated as in flight, so it blocks only the cycle
// boundary and never anyone else's turn.
func (e *Engine) rotationStatuses(ctx context.Context, st domain.RotationState, members map[int64]domain.Experiment) map[int64]*memberStatus {
	out := make(map[int64]*memberStatus, len(members))
	for id, exp := range members {
		ms := &memberStatus{exp: exp}
		out[id] = ms
		busy, err := e.st.ListQueueItems(ctx, store.QueueFilter{
			ExperimentID: id,
			Statuses:     []domain.QueueStatus{domain.QueueQueued, domain.QueueLeased, domain.QueueRunning},
			Limit:        1,
		})
		if err != nil {
			e.logger.Warn("rotation: busy check failed", "experiment_id", id, "err", err)
			ms.inFlight = true
			continue
		}
		if len(busy) > 0 {
			ms.inFlight = true
			continue
		}
		if exp.Quarantine.State.Normalized() == domain.QuarantineProbation {
			blocked, err := e.probationBlocked(ctx, exp)
			if err != nil {
				e.logger.Warn("rotation: probation check failed", "experiment_id", id, "err", err)
			}
			if blocked || err != nil {
				ms.inFlight = true
				continue
			}
		}
		if st.Issued[id] >= st.Weights[id] && st.Weights[id] > 0 {
			continue // all turns taken; not due
		}
		// An artifact-bound member with no good bundle skips this cycle's turn
		// (B13). It is not "in flight", so it never holds the cycle back.
		if !e.itemArtifactAvailable(ctx, exp) {
			continue
		}
		due, item, err := e.rotationTurn(ctx, exp)
		if err != nil {
			e.logger.Warn("rotation: turn evaluation failed", "experiment_id", id, "err", err)
			ms.inFlight = true
			continue
		}
		ms.due, ms.item = due, item
	}
	return out
}

// probationBlocked reports whether a probation item already has its single
// turn in flight or finished-but-not-yet-judged.
func (e *Engine) probationBlocked(ctx context.Context, exp domain.Experiment) (bool, error) {
	runs, err := e.runsAfterFloor(ctx, exp)
	if err != nil {
		return false, err
	}
	q := exp.Quarantine
	for _, r := range runs {
		if !r.Status.Terminal() || domain.ProbationVerdict(q.Reason, q.Fingerprint, r) != domain.ProbationPending {
			return true, nil
		}
	}
	return false, nil
}

// rotationTurn decides whether a member's next turn is due and sizes it.
func (e *Engine) rotationTurn(ctx context.Context, exp domain.Experiment) (bool, domain.QueueItem, error) {
	if !e.rotationPaced(ctx, exp) {
		return false, domain.QueueItem{}, nil
	}
	item, built, err := e.buildTurnItem(ctx, continuousTarget{exp: exp, priority: exp.Priority, seedTarget: exp.SeedTarget})
	if err != nil {
		return false, domain.QueueItem{}, err
	}
	if built == turnExhausted {
		return false, domain.QueueItem{}, nil
	}
	return true, item, nil
}

// rotationPaced applies perCommit and minIntervalSec (seedless and duration
// items only; validation rejects both on seeded items). With neither set the
// turn is always due.
func (e *Engine) rotationPaced(ctx context.Context, exp domain.Experiment) bool {
	r := exp.Spec.Rotation
	if r == nil || (!r.PerCommit && r.MinIntervalSec <= 0) || exp.SeedMode.UsesSeeds() {
		return true
	}
	last, err := e.st.RotationLastCompletedRun(ctx, exp.ID)
	if err != nil {
		return errors.Is(err, store.ErrNotFound) // never run: the first turn is due
	}
	if r.PerCommit {
		if cur := e.currentItemCommit(ctx, exp); cur != "" && cur != itemCommit(last) {
			return true
		}
	}
	if r.MinIntervalSec > 0 {
		at := last.StartedAt
		if last.FinishedAt != nil {
			at = *last.FinishedAt
		}
		if e.now().Sub(at).Seconds() >= float64(r.MinIntervalSec) {
			return true
		}
	}
	return false
}
