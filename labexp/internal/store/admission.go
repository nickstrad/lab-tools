package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

var ErrCapacity = errors.New("scheduler capacity unavailable")

// Admission defines the limits and cost of a proposed execution.
type Admission struct {
	Budget    domain.Budget
	MaxRuns   int
	Cost      domain.Budget
	Exclusive bool
}

type ForegroundLease struct {
	Holder       string
	QueueItemID  *int64
	ExperimentID int64
	Cost         domain.Budget
	Exclusive    bool
}

func checkCapacity(ctx context.Context, tx *sql.Tx, now time.Time, candidate Admission) error {
	var count, cpu, mem int64
	var exclusive bool
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(cpu),0), COALESCE(SUM(mem),0), COALESCE(MAX(exclusive),0)
		FROM (
			SELECT cpu, mem, exclusive FROM foreground_leases WHERE expires_at > ?
			UNION ALL
			SELECT q.est_cpu_millis, q.est_mem_mb, COALESCE(q.lease_exclusive, e.exclusive) FROM queue_items q
			JOIN experiments e ON e.id = q.experiment_id
			WHERE q.status IN ('leased','running') AND q.lease_expires_at > ?
		)`, domain.FormatTime(now), domain.FormatTime(now)).Scan(&count, &cpu, &mem, &exclusive)
	if err != nil {
		return err
	}
	if count >= int64(candidate.MaxRuns) || exclusive || (candidate.Exclusive && count > 0) ||
		int64(candidate.Budget.CPUMillis)-cpu < int64(candidate.Cost.CPUMillis) ||
		int64(candidate.Budget.MemoryMB)-mem < int64(candidate.Cost.MemoryMB) {
		return ErrCapacity
	}
	return nil
}

// AcquireForegroundLease reserves capacity across all processes using this database.
func (s *Store) AcquireForegroundLease(ctx context.Context, holder string, expID int64, ttl time.Duration, admission Admission) error {
	holder, err := validateLeaseArgs(expID, holder, ttl)
	if err != nil {
		return err
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		if err := checkCapacity(ctx, tx, now, admission); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM foreground_leases WHERE queue_item_id IS NULL AND expires_at <= ?", domain.FormatTime(now)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO foreground_leases(holder, experiment_id, cpu, mem, exclusive, expires_at)
			VALUES (?,?,?,?,?,?)`, holder, expID, admission.Cost.CPUMillis, admission.Cost.MemoryMB, admission.Exclusive, domain.FormatTime(now.Add(ttl)))
		return err
	})
}

func (s *Store) RenewForegroundLease(ctx context.Context, holder string, ttl time.Duration) error {
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		result, err := tx.ExecContext(ctx, "UPDATE foreground_leases SET expires_at=? WHERE holder=? AND expires_at>?",
			domain.FormatTime(now.Add(ttl)), holder, domain.FormatTime(now))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return ErrLeaseConflict
		}
		return err
	})
}

func (s *Store) ReleaseForegroundLease(ctx context.Context, holder string) error {
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM foreground_leases WHERE holder=?", holder)
		return err
	})
}

// expireCanceledAdmissions reconciles cancellations whose workers left without
// releasing the capacity they held while shutting down.
func (s *Store) expireCanceledAdmissions(ctx context.Context, tx *sql.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `DELETE FROM foreground_leases WHERE queue_item_id IS NOT NULL AND expires_at <= ? RETURNING queue_item_id`,
		domain.FormatTime(now))
	if err != nil {
		return err
	}
	defer rows.Close()
	var items []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		items = append(items, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range items {
		if err := s.finishExpiredAttempts(ctx, tx, id, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListForegroundLeases(ctx context.Context) ([]ForegroundLease, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT holder, experiment_id, cpu, mem, exclusive, queue_item_id
		FROM foreground_leases WHERE expires_at > ?`, domain.FormatTime(s.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var leases []ForegroundLease
	for rows.Next() {
		var lease ForegroundLease
		if err := rows.Scan(&lease.Holder, &lease.ExperimentID, &lease.Cost.CPUMillis, &lease.Cost.MemoryMB, &lease.Exclusive, &lease.QueueItemID); err != nil {
			return nil, err
		}
		leases = append(leases, lease)
	}
	return leases, rows.Err()
}
