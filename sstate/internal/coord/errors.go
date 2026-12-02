package coord

import (
	"errors"
	"fmt"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// ErrLease is matched (errors.Is) by every lease-ownership failure:
// contention on claim, and acting without holding the live lease.
var ErrLease = errors.New("lease conflict")

// LeaseHeldError: a claim found another actor's live lease. Leases are never
// stolen; retry after ExpiresAt or ask the holder to release.
type LeaseHeldError struct {
	Chunk     domain.Slug
	Holder    domain.Actor
	ExpiresAt time.Time
}

func (e *LeaseHeldError) Error() string {
	return fmt.Sprintf("chunk %s is leased by %s until %s", e.Chunk, e.Holder, domain.FormatTime(e.ExpiresAt))
}
func (e *LeaseHeldError) Unwrap() error { return ErrLease }

// NotHolderError: a holder-only action by an actor without the chunk's live
// lease. Holder is zero when the chunk has no unreleased lease; Expired is
// true when the actor's own lease has lapsed (claim again to renew).
type NotHolderError struct {
	Chunk     domain.Slug
	Actor     domain.Actor
	Holder    domain.Actor
	ExpiresAt time.Time
	Expired   bool
}

func (e *NotHolderError) Error() string {
	switch {
	case e.Expired:
		return fmt.Sprintf("%s's lease on chunk %s expired at %s; claim it again", e.Actor, e.Chunk, domain.FormatTime(e.ExpiresAt))
	case e.Holder.IsZero():
		return fmt.Sprintf("%s does not hold a lease on chunk %s (no live lease; claim it first)", e.Actor, e.Chunk)
	default:
		return fmt.Sprintf("%s does not hold a lease on chunk %s (held by %s until %s)", e.Actor, e.Chunk, e.Holder, domain.FormatTime(e.ExpiresAt))
	}
}
func (e *NotHolderError) Unwrap() error { return ErrLease }

// ErrorCode classifies an error for machine-readable output.
func ErrorCode(err error) string {
	var held *LeaseHeldError
	var nh *NotHolderError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &held):
		return "lease_held"
	case errors.As(err, &nh) && nh.Expired:
		return "lease_expired"
	case errors.As(err, &nh):
		return "not_holder"
	case errors.Is(err, domain.ErrTransition):
		return "invalid_transition"
	case errors.Is(err, domain.ErrInvalid):
		return "invalid_input"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrExists):
		return "exists"
	default:
		return "runtime"
	}
}
