package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ---- Campaigns ----

const campaignCols = `id, slug, experiment_id, goal_type, seed_start, seed_end, duration_sec,
	status, params_json, created_at, updated_at, completed_at`

func scanCampaign(sc interface{ Scan(...any) error }) (domain.Campaign, error) {
	var c domain.Campaign
	var slug, goalType, status, params, created, updated string
	var seedStart, seedEnd, durSec sql.NullInt64
	var completed sql.NullString
	if err := sc.Scan(
		&c.ID, &slug, &c.ExperimentID, &goalType, &seedStart, &seedEnd, &durSec,
		&status, &params, &created, &updated, &completed,
	); err != nil {
		return c, err
	}
	var err error
	if c.Slug, err = domain.ParseSlug(slug); err != nil {
		return c, corrupt("campaign", err)
	}
	if c.GoalType, err = domain.ParseCampaignGoalType(goalType); err != nil {
		return c, corrupt("campaign", err)
	}
	c.SeedStart = scanOptionalInt64(seedStart)
	c.SeedEnd = scanOptionalInt64(seedEnd)
	c.DurationSec = scanOptionalInt(durSec)
	if c.Status, err = domain.ParseCampaignStatus(status); err != nil {
		return c, corrupt("campaign", err)
	}
	c.ParamsJSON = json.RawMessage(params)
	if c.CreatedAt, err = domain.ParseTime(created); err != nil {
		return c, corrupt("campaign", err)
	}
	if c.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return c, corrupt("campaign", err)
	}
	if c.CompletedAt, err = scanOptionalTime(completed); err != nil {
		return c, corrupt("campaign", err)
	}
	if err := c.Validate(); err != nil || c.ID <= 0 {
		return c, corrupt("campaign", errors.Join(err, errors.New("id")))
	}
	return c, nil
}

// CampaignFilter filters ListCampaigns results.
type CampaignFilter struct {
	ExperimentID int64
	Status       domain.CampaignStatus
}

// CreateCampaign inserts a new campaign and appends an event.
func (s *Store) CreateCampaign(ctx context.Context, c domain.Campaign) (domain.Campaign, error) {
	var result domain.Campaign
	err := s.WriteQueue(ctx, func(w *QueueWriter) error {
		var err error
		result, err = w.CreateCampaign(ctx, c)
		return err
	})
	return result, err
}

func (w *QueueWriter) CreateCampaign(ctx context.Context, c domain.Campaign) (domain.Campaign, error) {
	if c.Status == "" {
		c.Status = domain.CampaignActive
	}
	if len(c.ParamsJSON) == 0 {
		c.ParamsJSON = json.RawMessage(`{}`)
	}
	if err := c.Validate(); err != nil {
		return domain.Campaign{}, err
	}

	var out domain.Campaign
	now := w.store.now()
	ts := domain.FormatTime(now)
	res, err := w.tx.ExecContext(ctx, `
		INSERT INTO campaigns(
			slug, experiment_id, goal_type, seed_start, seed_end, duration_sec,
			status, params_json, created_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Slug.String(), c.ExperimentID, string(c.GoalType),
		nullInt64(c.SeedStart), nullInt64(c.SeedEnd), nullInt(c.DurationSec),
		string(c.Status), normalizeJSONObject(c.ParamsJSON), ts, ts, nullTime(c.CompletedAt),
	)
	if isUniqueErr(err) {
		return domain.Campaign{}, ErrAlreadyExists
	}
	if isForeignKeyErr(err) {
		return domain.Campaign{}, ErrNotFound
	}
	if err != nil {
		return domain.Campaign{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.Campaign{}, err
	}
	out, err = scanCampaign(w.tx.QueryRowContext(ctx, `SELECT `+campaignCols+` FROM campaigns WHERE id = ?`, id))
	if err != nil {
		return domain.Campaign{}, err
	}
	_, err = w.store.appendEventTx(ctx, w.tx, "campaign", &id, "campaign.created", map[string]any{
		"slug":          out.Slug.String(),
		"experiment_id": out.ExperimentID,
		"goal_type":     string(out.GoalType),
		"status":        string(out.Status),
	})
	return out, err
}

// GetCampaign returns the campaign with the given slug.
func (s *Store) GetCampaign(ctx context.Context, slug domain.Slug) (domain.Campaign, error) {
	if slug.IsZero() {
		return domain.Campaign{}, fmt.Errorf("%w: campaign slug is required", domain.ErrInvalid)
	}
	var out domain.Campaign
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanCampaign(tx.QueryRowContext(ctx, `SELECT `+campaignCols+` FROM campaigns WHERE slug = ?`, slug.String()))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// GetCampaignByID returns the campaign with the given ID.
func (s *Store) GetCampaignByID(ctx context.Context, id int64) (domain.Campaign, error) {
	if id <= 0 {
		return domain.Campaign{}, fmt.Errorf("%w: campaign id must be > 0", domain.ErrInvalid)
	}
	var out domain.Campaign
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanCampaign(tx.QueryRowContext(ctx, `SELECT `+campaignCols+` FROM campaigns WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// ListCampaigns returns campaigns matching filter ordered by created_at DESC, id DESC.
func (s *Store) ListCampaigns(ctx context.Context, filter CampaignFilter) ([]domain.Campaign, error) {
	var where []string
	var args []any
	if filter.ExperimentID > 0 {
		where = append(where, `experiment_id = ?`)
		args = append(args, filter.ExperimentID)
	}
	if filter.Status != "" {
		if !filter.Status.Valid() {
			return nil, fmt.Errorf("%w: invalid campaign status %q", domain.ErrInvalid, filter.Status)
		}
		where = append(where, `status = ?`)
		args = append(args, string(filter.Status))
	}
	q := `SELECT ` + campaignCols + ` FROM campaigns`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY created_at DESC, id DESC`

	out := []domain.Campaign{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCampaign(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateCampaignStatus transitions a campaign's status and appends an event.
func (s *Store) UpdateCampaignStatus(ctx context.Context, id int64, status domain.CampaignStatus) error {
	if id <= 0 {
		return fmt.Errorf("%w: campaign id must be > 0", domain.ErrInvalid)
	}
	if !status.Valid() {
		return fmt.Errorf("%w: invalid campaign status %q", domain.ErrInvalid, status)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanCampaign(tx.QueryRowContext(ctx, `SELECT `+campaignCols+` FROM campaigns WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := domain.ValidateCampaignTransition(cur.Status, status); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidState, err)
		}
		now := s.now()
		var completedAt *time.Time
		if status.Terminal() {
			t := now
			completedAt = &t
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE campaigns SET status = ?, updated_at = ?, completed_at = COALESCE(?, completed_at) WHERE id = ?`,
			string(status), domain.FormatTime(now), nullTime(completedAt), id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "UpdateCampaignStatus expected 1 row updated")
		_, err = s.appendEventTx(ctx, tx, "campaign", &id, "campaign.status_changed", map[string]any{
			"from": string(cur.Status),
			"to":   string(status),
		})
		return err
	})
}

// ---- Queue Items ----

const queueCols = `id, campaign_id, experiment_id, priority, seed_base, seed_count, duration_sec,
	params_json, est_cpu_millis, est_mem_mb, est_duration_sec, status,
	lease_holder, lease_expires_at, not_before, created_at, updated_at, cycle, cycle_position`

func scanQueueItem(sc interface{ Scan(...any) error }) (domain.QueueItem, error) {
	var q domain.QueueItem
	var campaignID, seedBase, seedCount, durSec, cycle, cyclePos sql.NullInt64
	var params, status, created, updated string
	var leaseHolder, leaseExp, notBefore sql.NullString
	if err := sc.Scan(
		&q.ID, &campaignID, &q.ExperimentID, &q.Priority, &seedBase, &seedCount, &durSec,
		&params, &q.EstCPUMillis, &q.EstMemMB, &q.EstDurationSec, &status,
		&leaseHolder, &leaseExp, &notBefore, &created, &updated, &cycle, &cyclePos,
	); err != nil {
		return q, err
	}
	q.Cycle, q.CyclePosition = cycle.Int64, int(cyclePos.Int64)
	var err error
	q.CampaignID = scanOptionalInt64(campaignID)
	q.SeedBase = scanOptionalInt64(seedBase)
	q.SeedCount = scanOptionalInt64(seedCount)
	q.DurationSec = scanOptionalInt(durSec)
	q.ParamsJSON = json.RawMessage(params)
	if q.Status, err = domain.ParseQueueStatus(status); err != nil {
		return q, corrupt("queue_item", err)
	}
	q.LeaseHolder = leaseHolder.String
	if q.LeaseExpiresAt, err = scanOptionalTime(leaseExp); err != nil {
		return q, corrupt("queue_item", err)
	}
	if q.NotBefore, err = scanOptionalTime(notBefore); err != nil {
		return q, corrupt("queue_item", err)
	}
	if q.CreatedAt, err = domain.ParseTime(created); err != nil {
		return q, corrupt("queue_item", err)
	}
	if q.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return q, corrupt("queue_item", err)
	}
	if err := q.Validate(); err != nil || q.ID <= 0 {
		return q, corrupt("queue_item", errors.Join(err, errors.New("id")))
	}
	return q, nil
}

// QueueFilter filters ListQueueItems results.
type QueueFilter struct {
	Status       domain.QueueStatus
	Statuses     []domain.QueueStatus
	ExperimentID int64
	CampaignID   int64
	ReadyAt      *time.Time // if set, filters not_before IS NULL OR not_before <= ReadyAt
	Limit        int
}

// EnqueueItem inserts a new queued item and appends an event.
func (s *Store) EnqueueItem(ctx context.Context, item domain.QueueItem) (domain.QueueItem, error) {
	var result domain.QueueItem
	err := s.WriteQueue(ctx, func(w *QueueWriter) error {
		var err error
		result, err = w.EnqueueItem(ctx, item)
		return err
	})
	return result, err
}

func (w *QueueWriter) EnqueueItem(ctx context.Context, item domain.QueueItem) (domain.QueueItem, error) {
	if item.Status == "" {
		item.Status = domain.QueueQueued
	}
	if item.Status != domain.QueueQueued {
		return domain.QueueItem{}, fmt.Errorf("%w: new queue item must start in status queued, got %s", domain.ErrInvalid, item.Status)
	}
	if item.LeaseHolder != "" || item.LeaseExpiresAt != nil {
		return domain.QueueItem{}, fmt.Errorf("%w: new queued item must not have lease fields set", domain.ErrInvalid)
	}
	if len(item.ParamsJSON) == 0 {
		item.ParamsJSON = json.RawMessage(`{}`)
	}
	if err := item.Validate(); err != nil {
		return domain.QueueItem{}, err
	}

	var out domain.QueueItem
	now := w.store.now()
	ts := domain.FormatTime(now)
	res, err := w.tx.ExecContext(ctx, `
		INSERT INTO queue_items(
			campaign_id, experiment_id, priority, seed_base, seed_count, duration_sec,
			params_json, est_cpu_millis, est_mem_mb, est_duration_sec, status,
			lease_holder, lease_expires_at, not_before, created_at, updated_at,
			cycle, cycle_position
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', NULL, NULL, ?, ?, ?, ?, ?)`,
		nullInt64(item.CampaignID), item.ExperimentID, item.Priority,
		nullInt64(item.SeedBase), nullInt64(item.SeedCount), nullInt(item.DurationSec),
		normalizeJSONObject(item.ParamsJSON), item.EstCPUMillis, item.EstMemMB, item.EstDurationSec,
		nullTime(item.NotBefore), ts, ts,
		nullPositive(item.Cycle), nullPositive(int64(item.CyclePosition)),
	)
	if isForeignKeyErr(err) {
		return domain.QueueItem{}, ErrNotFound
	}
	if err != nil {
		return domain.QueueItem{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.QueueItem{}, err
	}
	out, err = scanQueueItem(w.tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
	if err != nil {
		return domain.QueueItem{}, err
	}
	domain.Assert(out.Status == domain.QueueQueued && out.LeaseHolder == "" && out.LeaseExpiresAt == nil,
		"Enqueued item must be queued with no lease")
	_, err = w.store.appendEventTx(ctx, w.tx, "queue_item", &id, "queue.enqueued", map[string]any{
		"experiment_id": out.ExperimentID,
		"priority":      out.Priority,
	})
	return out, err
}

// GetQueueItem returns a single queue item by ID.
func (s *Store) GetQueueItem(ctx context.Context, id int64) (domain.QueueItem, error) {
	if id <= 0 {
		return domain.QueueItem{}, fmt.Errorf("%w: queue item id must be > 0", domain.ErrInvalid)
	}
	var out domain.QueueItem
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// ListQueueItems lists queue items ordered by priority DESC, created_at ASC, id ASC.
func (s *Store) ListQueueItems(ctx context.Context, filter QueueFilter) ([]domain.QueueItem, error) {
	var where []string
	var args []any
	if filter.Status != "" {
		if !filter.Status.Valid() {
			return nil, fmt.Errorf("%w: invalid queue status %q", domain.ErrInvalid, filter.Status)
		}
		where = append(where, `status = ?`)
		args = append(args, string(filter.Status))
	}
	if len(filter.Statuses) > 0 {
		placeholders := make([]string, len(filter.Statuses))
		for i, st := range filter.Statuses {
			if !st.Valid() {
				return nil, fmt.Errorf("%w: invalid queue status %q", domain.ErrInvalid, st)
			}
			placeholders[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, `status IN (`+strings.Join(placeholders, ",")+`)`)
	}
	if filter.ExperimentID > 0 {
		where = append(where, `experiment_id = ?`)
		args = append(args, filter.ExperimentID)
	}
	if filter.CampaignID > 0 {
		where = append(where, `campaign_id = ?`)
		args = append(args, filter.CampaignID)
	}
	if filter.ReadyAt != nil {
		where = append(where, `(not_before IS NULL OR not_before <= ?)`)
		args = append(args, domain.FormatTime(*filter.ReadyAt))
	}

	q := `SELECT ` + queueCols + ` FROM queue_items`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY priority DESC, created_at ASC, id ASC`
	if filter.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, filter.Limit)
	}

	out := []domain.QueueItem{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			item, err := scanQueueItem(rows)
			if err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	return out, err
}

func validateLeaseArgs(id int64, holder string, ttl time.Duration) (string, error) {
	if id <= 0 {
		return "", fmt.Errorf("%w: queue item id must be > 0", domain.ErrInvalid)
	}
	h, err := domain.CleanLine("lease holder", holder, domain.MaxActorLen)
	if err != nil || h == "" {
		return "", fmt.Errorf("%w: lease holder is required", domain.ErrInvalid)
	}
	if ttl <= 0 {
		return "", fmt.Errorf("%w: lease ttl must be > 0", domain.ErrInvalid)
	}
	return h, nil
}

// LeaseQueueItem atomically acquires a lease on queue item id inside a
// BEGIN IMMEDIATE transaction. Live leases are never stolen (returns
// ErrLeaseConflict); an expired leased item is reclaimed atomically.
func (s *Store) LeaseQueueItem(ctx context.Context, id int64, holder string, ttl time.Duration) (domain.QueueItem, error) {
	return s.leaseQueueItem(ctx, id, holder, ttl, nil)
}

// AdmitQueueItem checks global capacity and leases the item in one transaction.
func (s *Store) AdmitQueueItem(ctx context.Context, id int64, holder string, ttl time.Duration, admission Admission) (domain.QueueItem, error) {
	return s.leaseQueueItem(ctx, id, holder, ttl, &admission)
}

func (s *Store) leaseQueueItem(ctx context.Context, id int64, holder string, ttl time.Duration, admission *Admission) (domain.QueueItem, error) {
	holder, err := validateLeaseArgs(id, holder, ttl)
	if err != nil {
		return domain.QueueItem{}, err
	}

	var out domain.QueueItem
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		now := s.now()
		if cur.NotBefore != nil && cur.NotBefore.After(now) {
			return fmt.Errorf("%w: queue item %d not eligible until %s", ErrInvalidState, id, domain.FormatTime(*cur.NotBefore))
		}

		var reclaimedFrom string
		switch cur.Status {
		case domain.QueueQueued:
			// eligible
		case domain.QueueLeased:
			if cur.LeaseLive(now) {
				return fmt.Errorf("%w: queue item %d is leased by %s until %s",
					ErrLeaseConflict, id, cur.LeaseHolder, domain.FormatTime(*cur.LeaseExpiresAt))
			}
			// Expired lease: atomic reclaim.
			reclaimedFrom = cur.LeaseHolder
		case domain.QueueRunning:
			if cur.LeaseLive(now) {
				return fmt.Errorf("%w: queue item %d is running under %s", ErrLeaseConflict, id, cur.LeaseHolder)
			}
			return fmt.Errorf("%w: queue item %d is in expired running state; release expired leases first", ErrInvalidState, id)
		default:
			return fmt.Errorf("%w: queue item %d is in terminal status %s", ErrInvalidState, id, cur.Status)
		}

		if admission != nil {
			var eligible bool
			if err := tx.QueryRowContext(ctx, `SELECT e.enabled AND (q.campaign_id IS NULL OR c.status = 'active'), e.exclusive
				FROM queue_items q JOIN experiments e ON e.id = q.experiment_id
				LEFT JOIN campaigns c ON c.id = q.campaign_id WHERE q.id = ?`, id).Scan(&eligible, &admission.Exclusive); err != nil {
				return err
			}
			if !eligible {
				return ErrInvalidState
			}
			admission.Cost = domain.Budget{CPUMillis: cur.EstCPUMillis, MemoryMB: cur.EstMemMB}
			if err := checkCapacity(ctx, tx, now, *admission); err != nil {
				return err
			}
		}

		expiresAt := now.Add(ttl)
		res, err := tx.ExecContext(ctx,
			`UPDATE queue_items SET status = 'leased', lease_holder = ?, lease_expires_at = ?, updated_at = ?,
				lease_exclusive = (SELECT exclusive FROM experiments WHERE id = queue_items.experiment_id) WHERE id = ?`,
			holder, domain.FormatTime(expiresAt), domain.FormatTime(now), id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "LeaseQueueItem expected 1 row updated")

		out, err = scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if err != nil {
			return err
		}
		domain.Assert(out.Status == domain.QueueLeased && out.LeaseHolder == holder && out.LeaseLive(now),
			"LeaseQueueItem postcondition: item must hold live lease for holder")

		payload := map[string]any{
			"holder":     holder,
			"expires_at": domain.FormatTime(expiresAt),
		}
		if reclaimedFrom != "" {
			payload["reclaimed_from"] = reclaimedFrom
		}
		_, err = s.appendEventTx(ctx, tx, "queue_item", &id, "queue.leased", payload)
		return err
	})
	return out, err
}

// RenewQueueLease extends an active lease held by holder on a leased or running item.
func (s *Store) RenewQueueLease(ctx context.Context, id int64, holder string, ttl time.Duration) (domain.QueueItem, error) {
	holder, err := validateLeaseArgs(id, holder, ttl)
	if err != nil {
		return domain.QueueItem{}, err
	}

	var out domain.QueueItem
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := s.now()
		if cur.Status != domain.QueueLeased && cur.Status != domain.QueueRunning {
			return fmt.Errorf("%w: queue item %d in status %s cannot be renewed", ErrInvalidState, id, cur.Status)
		}
		if cur.LeaseHolder != holder || !cur.LeaseLive(now) {
			return fmt.Errorf("%w: holder %q does not own a live lease on item %d", ErrLeaseConflict, holder, id)
		}

		expiresAt := now.Add(ttl)
		res, err := tx.ExecContext(ctx,
			`UPDATE queue_items SET lease_expires_at = ?, updated_at = ? WHERE id = ? AND lease_holder = ?`,
			domain.FormatTime(expiresAt), domain.FormatTime(now), id, holder,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "RenewQueueLease expected 1 row updated")

		out, err = scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if err != nil {
			return err
		}
		domain.Assert(out.LeaseLive(now) && out.LeaseHolder == holder, "RenewQueueLease postcondition")
		_, err = s.appendEventTx(ctx, tx, "queue_item", &id, "queue.lease_renewed", map[string]any{
			"holder":     holder,
			"expires_at": domain.FormatTime(expiresAt),
		})
		return err
	})
	return out, err
}

// MarkQueueRunning transitions a leased item to running iff holder owns the live lease.
func (s *Store) MarkQueueRunning(ctx context.Context, id int64, holder string) (domain.QueueItem, error) {
	if id <= 0 {
		return domain.QueueItem{}, fmt.Errorf("%w: queue item id must be > 0", domain.ErrInvalid)
	}
	holder, err := domain.CleanLine("lease holder", holder, domain.MaxActorLen)
	if err != nil || holder == "" {
		return domain.QueueItem{}, fmt.Errorf("%w: lease holder is required", domain.ErrInvalid)
	}

	var out domain.QueueItem
	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := s.now()
		if cur.Status != domain.QueueLeased {
			return fmt.Errorf("%w: queue item %d must be leased to start running, got %s", ErrInvalidState, id, cur.Status)
		}
		if cur.LeaseHolder != holder || !cur.LeaseLive(now) {
			return fmt.Errorf("%w: holder %q does not own a live lease on item %d", ErrLeaseConflict, holder, id)
		}

		res, err := tx.ExecContext(ctx,
			`UPDATE queue_items SET status = 'running', updated_at = ? WHERE id = ? AND status = 'leased' AND lease_holder = ?`,
			domain.FormatTime(now), id, holder,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "MarkQueueRunning expected 1 row updated")

		out, err = scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if err != nil {
			return err
		}
		domain.Assert(out.Status == domain.QueueRunning && out.LeaseHolder == holder, "MarkQueueRunning postcondition")
		_, err = s.appendEventTx(ctx, tx, "queue_item", &id, "queue.running", map[string]any{
			"holder": holder,
		})
		return err
	})
	return out, err
}

// CompleteQueueItem marks a leased or running queue item as done.
// If holder is non-empty, it must own the current live lease.
func (s *Store) CompleteQueueItem(ctx context.Context, id int64, holder string) error {
	if id <= 0 {
		return fmt.Errorf("%w: queue item id must be > 0", domain.ErrInvalid)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status != domain.QueueLeased && cur.Status != domain.QueueRunning {
			return fmt.Errorf("%w: queue item %d in status %s cannot be completed", ErrInvalidState, id, cur.Status)
		}
		now := s.now()
		if holder != "" && (cur.LeaseHolder != holder || !cur.LeaseLive(now)) {
			return fmt.Errorf("%w: queue item %d has no live lease for %q", ErrLeaseConflict, id, holder)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE queue_items SET status = 'done', lease_expires_at = NULL, updated_at = ? WHERE id = ?`,
			domain.FormatTime(now), id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "CompleteQueueItem expected 1 row updated")
		_, err = s.appendEventTx(ctx, tx, "queue_item", &id, "queue.completed", map[string]any{
			"from":   string(cur.Status),
			"holder": cur.LeaseHolder,
		})
		return err
	})
}

// CancelQueueItem transitions any non-terminal queue item to canceled.
func (s *Store) CancelQueueItem(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: queue item id must be > 0", domain.ErrInvalid)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanQueueItem(tx.QueryRowContext(ctx, `SELECT `+queueCols+` FROM queue_items WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status.Terminal() {
			return fmt.Errorf("%w: queue item %d is already %s", ErrInvalidState, id, cur.Status)
		}
		now := s.now()
		if cur.Status == domain.QueueRunning && cur.LeaseLive(now) {
			// Keep the worker's capacity reserved while its cancellation
			// is observed and the runner drains.
			_, err := tx.ExecContext(ctx, `INSERT INTO foreground_leases
				(holder, queue_item_id, experiment_id, cpu, mem, exclusive, expires_at)
				SELECT q.lease_holder, q.id, q.experiment_id, q.est_cpu_millis, q.est_mem_mb,
				       COALESCE(q.lease_exclusive, e.exclusive), q.lease_expires_at
				FROM queue_items q JOIN experiments e ON e.id = q.experiment_id WHERE q.id = ?`, id)
			if err != nil {
				return err
			}
		} else if cur.Status == domain.QueueRunning {
			if err := s.finishExpiredAttempts(ctx, tx, id, now); err != nil {
				return err
			}
		}

		res, err := tx.ExecContext(ctx,
			`UPDATE queue_items SET status = 'canceled', lease_holder = NULL, lease_expires_at = NULL, updated_at = ? WHERE id = ?`,
			domain.FormatTime(now), id,
		)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		domain.Assert(n == 1, "CancelQueueItem expected 1 row updated")
		_, err = s.appendEventTx(ctx, tx, "queue_item", &id, "queue.canceled", map[string]any{
			"from": string(cur.Status),
		})
		return err
	})
}

// ReleaseExpiredLeases returns all leased/running queue items whose
// leases have elapsed to the queue. Items from canceled campaigns become
// canceled, and interrupted attempts record an infrastructure error.
func (s *Store) ReleaseExpiredLeases(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC()
	nowStr := domain.FormatTime(now)

	var released int
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if err := s.expireCanceledAdmissions(ctx, tx, now); err != nil {
			return err
		}

		rows, err := tx.QueryContext(ctx,
			`SELECT q.id, q.status, q.lease_holder, COALESCE(c.status = 'canceled', 0) FROM queue_items q
			 LEFT JOIN campaigns c ON c.id = q.campaign_id
			 WHERE q.status IN ('leased','running') AND lease_expires_at IS NOT NULL AND q.lease_expires_at <= ?
			 ORDER BY q.id ASC`,
			nowStr,
		)
		if err != nil {
			return err
		}
		type expiredRow struct {
			id       int64
			status   string
			holder   string
			canceled bool
		}
		var expired []expiredRow
		for rows.Next() {
			var r expiredRow
			var holder sql.NullString
			if err := rows.Scan(&r.id, &r.status, &holder, &r.canceled); err != nil {
				rows.Close()
				return err
			}
			r.holder = holder.String
			expired = append(expired, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, r := range expired {
			if r.status == string(domain.QueueRunning) {
				if err := s.finishExpiredAttempts(ctx, tx, r.id, now); err != nil {
					return err
				}
			}
			status := domain.QueueQueued
			if r.canceled {
				status = domain.QueueCanceled
			}
			res, err := tx.ExecContext(ctx,
				`UPDATE queue_items SET status = ?, lease_holder = NULL, lease_expires_at = NULL, lease_exclusive = NULL, updated_at = ? WHERE id = ?`,
				status, nowStr, r.id,
			)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			domain.Assert(n == 1, "ReleaseExpiredLeases expected 1 row updated per expired item")
			id := r.id
			if _, err := s.appendEventTx(ctx, tx, "queue_item", &id, "queue.lease_expired", map[string]any{
				"from_status": r.status,
				"to_status":   status,
				"holder":      r.holder,
			}); err != nil {
				return err
			}
			released++
		}
		domain.Assert(released == len(expired), "ReleaseExpiredLeases count invariant")
		return nil
	})
	return released, err
}
