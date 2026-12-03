package store

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

type modelQueueItem struct {
	id         int64
	status     domain.QueueStatus
	holder     string
	expiresAt  *time.Time
	everClosed bool
}

func (m *modelQueueItem) leaseLive(now time.Time) bool {
	return (m.status == domain.QueueLeased || m.status == domain.QueueRunning) &&
		m.holder != "" && m.expiresAt != nil && m.expiresAt.After(now)
}

// TestPropertyStatefulQueueLeaseAndCursorModel drives randomized sequences of
// enqueue, lease, renew, mark-running, complete, cancel, clock advance,
// expired-lease release, and seed-cursor advancement against both SQLite and
// an in-memory reference model. After every operation it asserts:
//   - exact state agreement between SQLite and the reference model
//   - at most one live lease per queue item
//   - terminal states (done, canceled) never revert
//   - seed_cursor strictly advances without gaps or backward movement
//   - events are strictly monotonic and append-only.
func TestPropertyStatefulQueueLeaseAndCursorModel(t *testing.T) {
	s, nowPtr := openTestStore(t)
	ctx := WithActor(context.Background(), "prop-test")
	_, exp := seedRepoAndExp(t, s)

	rng := rand.New(rand.NewPCG(20261203, 99))
	holders := []string{"worker-a", "worker-b", "worker-c"}

	items := map[int64]*modelQueueItem{}
	var itemIDs []int64
	modelCursor := int64(1)
	var lastEventCount int
	var lastEventID int64

	checkGlobalInvariants := func(step int) {
		t.Helper()
		now := *nowPtr

		// 1. Verify every tracked queue item matches the model.
		for _, id := range itemIDs {
			m := items[id]
			got, err := s.GetQueueItem(ctx, id)
			if err != nil {
				t.Fatalf("step %d: GetQueueItem(%d): %v", step, id, err)
			}
			if got.Status != m.status {
				t.Fatalf("step %d item %d: status=%s want=%s", step, id, got.Status, m.status)
			}
			if got.LeaseHolder != m.holder {
				t.Fatalf("step %d item %d: holder=%q want=%q", step, id, got.LeaseHolder, m.holder)
			}
			if (got.LeaseExpiresAt == nil) != (m.expiresAt == nil) {
				t.Fatalf("step %d item %d: expiresAt nil mismatch: got=%v want=%v", step, id, got.LeaseExpiresAt, m.expiresAt)
			}
			if got.LeaseExpiresAt != nil && !got.LeaseExpiresAt.Equal(*m.expiresAt) {
				t.Fatalf("step %d item %d: expiresAt=%v want=%v", step, id, got.LeaseExpiresAt, m.expiresAt)
			}
			if got.LeaseLive(now) != m.leaseLive(now) {
				t.Fatalf("step %d item %d: LeaseLive mismatch", step, id)
			}
			if m.everClosed && !got.Status.Terminal() {
				t.Fatalf("step %d item %d: terminal item reverted to %s", step, id, got.Status)
			}
			if got.Status.Terminal() {
				m.everClosed = true
			}
		}

		// 2. Verify seed_cursor matches model and never regressed.
		gotExp, err := s.GetExperimentByID(ctx, exp.ID)
		if err != nil {
			t.Fatalf("step %d: GetExperimentByID: %v", step, err)
		}
		if gotExp.SeedCursor != modelCursor {
			t.Fatalf("step %d: seed_cursor=%d want=%d", step, gotExp.SeedCursor, modelCursor)
		}

		// 3. Verify events are strictly monotonic & append-only.
		events, err := s.ListEvents(ctx, EventFilter{})
		if err != nil {
			t.Fatalf("step %d: ListEvents: %v", step, err)
		}
		if len(events) < lastEventCount {
			t.Fatalf("step %d: events shrank from %d to %d", step, lastEventCount, len(events))
		}
		if len(events) > 0 {
			if events[len(events)-1].ID < lastEventID {
				t.Fatalf("step %d: max event ID regressed %d < %d", step, events[len(events)-1].ID, lastEventID)
			}
			for i := 1; i < len(events); i++ {
				if events[i].ID <= events[i-1].ID {
					t.Fatalf("step %d: event IDs not strictly monotonic", step)
				}
			}
			lastEventID = events[len(events)-1].ID
		}
		lastEventCount = len(events)
	}

	// Start with 3 queued items.
	for range 3 {
		sb, sc := int64(1), int64(5)
		q, err := s.EnqueueItem(ctx, domain.QueueItem{
			ExperimentID:   exp.ID,
			Priority:       rng.IntN(100),
			SeedBase:       &sb,
			SeedCount:      &sc,
			EstCPUMillis:   500,
			EstMemMB:       256,
			EstDurationSec: 60,
		})
		if err != nil {
			t.Fatalf("initial EnqueueItem: %v", err)
		}
		items[q.ID] = &modelQueueItem{id: q.ID, status: domain.QueueQueued}
		itemIDs = append(itemIDs, q.ID)
	}
	checkGlobalInvariants(0)

	for step := 1; step <= 250; step++ {
		op := rng.IntN(9)
		now := *nowPtr
		switch op {
		case 0: // Enqueue new item (cap total items to keep model fast).
			if len(itemIDs) < 12 {
				sb, sc := modelCursor, int64(rng.IntN(20)+1)
				q, err := s.EnqueueItem(ctx, domain.QueueItem{
					ExperimentID:   exp.ID,
					Priority:       rng.IntN(100),
					SeedBase:       &sb,
					SeedCount:      &sc,
					EstCPUMillis:   500,
					EstMemMB:       256,
					EstDurationSec: 60,
				})
				if err != nil {
					t.Fatalf("step %d EnqueueItem: %v", step, err)
				}
				items[q.ID] = &modelQueueItem{id: q.ID, status: domain.QueueQueued}
				itemIDs = append(itemIDs, q.ID)
			}

		case 1: // LeaseQueueItem
			id := itemIDs[rng.IntN(len(itemIDs))]
			m := items[id]
			holder := holders[rng.IntN(len(holders))]
			ttl := time.Duration(rng.IntN(5)+1) * time.Minute

			_, err := s.LeaseQueueItem(ctx, id, holder, ttl)
			switch m.status {
			case domain.QueueQueued:
				if err != nil {
					t.Fatalf("step %d LeaseQueueItem queued item %d failed: %v", step, id, err)
				}
				expAt := now.Add(ttl)
				m.status = domain.QueueLeased
				m.holder = holder
				m.expiresAt = &expAt
			case domain.QueueLeased:
				if m.leaseLive(now) {
					if !errors.Is(err, ErrLeaseConflict) {
						t.Fatalf("step %d LeaseQueueItem live leased item %d got %v, want ErrLeaseConflict", step, id, err)
					}
				} else {
					if err != nil {
						t.Fatalf("step %d LeaseQueueItem expired leased item %d failed: %v", step, id, err)
					}
					expAt := now.Add(ttl)
					m.status = domain.QueueLeased
					m.holder = holder
					m.expiresAt = &expAt
				}
			case domain.QueueRunning:
				if m.leaseLive(now) {
					if !errors.Is(err, ErrLeaseConflict) {
						t.Fatalf("step %d LeaseQueueItem live running item %d got %v, want ErrLeaseConflict", step, id, err)
					}
				} else {
					if !errors.Is(err, ErrInvalidState) {
						t.Fatalf("step %d LeaseQueueItem expired running item %d got %v, want ErrInvalidState", step, id, err)
					}
				}
			default:
				if !errors.Is(err, ErrInvalidState) {
					t.Fatalf("step %d LeaseQueueItem terminal item %d got %v, want ErrInvalidState", step, id, err)
				}
			}

		case 2: // RenewQueueLease
			id := itemIDs[rng.IntN(len(itemIDs))]
			m := items[id]
			holder := holders[rng.IntN(len(holders))]
			ttl := time.Duration(rng.IntN(5)+1) * time.Minute

			_, err := s.RenewQueueLease(ctx, id, holder, ttl)
			if m.status != domain.QueueLeased && m.status != domain.QueueRunning {
				if !errors.Is(err, ErrInvalidState) {
					t.Fatalf("step %d RenewQueueLease non-leased item %d got %v, want ErrInvalidState", step, id, err)
				}
			} else if m.holder != holder || !m.leaseLive(now) {
				if !errors.Is(err, ErrLeaseConflict) {
					t.Fatalf("step %d RenewQueueLease conflict item %d got %v, want ErrLeaseConflict", step, id, err)
				}
			} else {
				if err != nil {
					t.Fatalf("step %d RenewQueueLease valid item %d failed: %v", step, id, err)
				}
				expAt := now.Add(ttl)
				m.expiresAt = &expAt
			}

		case 3: // MarkQueueRunning
			id := itemIDs[rng.IntN(len(itemIDs))]
			m := items[id]
			holder := holders[rng.IntN(len(holders))]

			_, err := s.MarkQueueRunning(ctx, id, holder)
			if m.status != domain.QueueLeased {
				if !errors.Is(err, ErrInvalidState) {
					t.Fatalf("step %d MarkQueueRunning non-leased item %d got %v, want ErrInvalidState", step, id, err)
				}
			} else if m.holder != holder || !m.leaseLive(now) {
				if !errors.Is(err, ErrLeaseConflict) {
					t.Fatalf("step %d MarkQueueRunning conflict item %d got %v, want ErrLeaseConflict", step, id, err)
				}
			} else {
				if err != nil {
					t.Fatalf("step %d MarkQueueRunning valid item %d failed: %v", step, id, err)
				}
				m.status = domain.QueueRunning
			}

		case 4: // CompleteQueueItem
			id := itemIDs[rng.IntN(len(itemIDs))]
			m := items[id]
			holder := holders[rng.IntN(len(holders))]

			err := s.CompleteQueueItem(ctx, id, holder)
			if m.status != domain.QueueLeased && m.status != domain.QueueRunning {
				if !errors.Is(err, ErrInvalidState) {
					t.Fatalf("step %d CompleteQueueItem invalid state item %d got %v, want ErrInvalidState", step, id, err)
				}
			} else if m.holder != holder || !m.leaseLive(now) {
				if !errors.Is(err, ErrLeaseConflict) {
					t.Fatalf("step %d CompleteQueueItem wrong holder item %d got %v, want ErrLeaseConflict", step, id, err)
				}
			} else {
				if err != nil {
					t.Fatalf("step %d CompleteQueueItem valid item %d failed: %v", step, id, err)
				}
				m.status = domain.QueueDone
				m.expiresAt = nil
			}

		case 5: // CancelQueueItem
			id := itemIDs[rng.IntN(len(itemIDs))]
			m := items[id]

			err := s.CancelQueueItem(ctx, id)
			if m.status.Terminal() {
				if !errors.Is(err, ErrInvalidState) {
					t.Fatalf("step %d CancelQueueItem terminal item %d got %v, want ErrInvalidState", step, id, err)
				}
			} else {
				if err != nil {
					t.Fatalf("step %d CancelQueueItem valid item %d failed: %v", step, id, err)
				}
				m.status = domain.QueueCanceled
				m.holder = ""
				m.expiresAt = nil
			}

		case 6: // Advance clock
			*nowPtr = now.Add(time.Duration(rng.IntN(4)+1) * time.Minute)

		case 7: // ReleaseExpiredLeases
			wantReleased := 0
			for _, id := range itemIDs {
				m := items[id]
				if (m.status == domain.QueueLeased || m.status == domain.QueueRunning) &&
					m.expiresAt != nil && !m.expiresAt.After(now) {
					wantReleased++
					m.status = domain.QueueQueued
					m.holder = ""
					m.expiresAt = nil
				}
			}
			gotReleased, err := s.ReleaseExpiredLeases(ctx, now)
			if err != nil || gotReleased != wantReleased {
				t.Fatalf("step %d ReleaseExpiredLeases=%d (err=%v), want %d", step, gotReleased, err, wantReleased)
			}

		case 8: // AdvanceSeedCursor
			count := int64(rng.IntN(50) + 1)
			sr, err := s.AdvanceSeedCursor(ctx, exp.ID, count)
			if err != nil {
				t.Fatalf("step %d AdvanceSeedCursor(%d): %v", step, count, err)
			}
			if sr.Base != modelCursor || sr.Count != count {
				t.Fatalf("step %d AdvanceSeedCursor got [%d, +%d), want [%d, +%d)", step, sr.Base, sr.Count, modelCursor, count)
			}
			modelCursor = sr.End()
		}

		checkGlobalInvariants(step)
	}
}
