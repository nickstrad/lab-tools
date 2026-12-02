// Package coord is the coordination use case: plans, chunks, leases and the
// append-only event log. It owns the Store interface and every business
// rule (lease liveness, takeover, holder checks, status transitions, event
// writing). Adapters implement Store; frontends call Service.
package coord

import (
	"context"
	"errors"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// Store runs transactions. Update must be atomic and serialized against all
// other writers of the same database (for SQLite: BEGIN IMMEDIATE), so the
// read-check-write inside fn cannot interleave with another claimer. View
// runs fn against a consistent snapshot; fn must not write.
type Store interface {
	Update(ctx context.Context, fn func(Tx) error) error
	View(ctx context.Context, fn func(Tx) error) error
}

// Tx is the set of primitive operations available inside a transaction.
// Implementations must validate rows they return, enforce the schema
// constraints (unique slugs, at most one unreleased lease per chunk,
// foreign keys) and never update or delete events.
type Tx interface {
	InsertPlan(domain.Plan) (domain.Plan, error) // ErrExists on duplicate slug
	PlanBySlug(domain.Slug) (domain.Plan, error) // ErrNotFound
	PlanByID(int64) (domain.Plan, error)
	Plans() ([]domain.Plan, error)

	InsertChunk(domain.Chunk) (domain.Chunk, error) // ErrExists on duplicate (plan, slug)
	ChunkBySlug(planID int64, slug domain.Slug) (domain.Chunk, error)
	Chunks(planID int64) ([]domain.Chunk, error) // ordered by id
	UpdateChunk(domain.Chunk) error              // status, blocked_on, updated_at
	InsertDep(chunkID, dependsOn int64) error
	Deps(planID int64) (map[int64][]int64, error) // chunk id -> dependency ids (ascending)

	UnreleasedLease(chunkID int64) (domain.Lease, bool, error)
	Leases(planID int64, includeReleased bool) ([]domain.Lease, error) // ordered by id
	InsertLease(domain.Lease) (domain.Lease, error)                    // ErrExists if an unreleased lease exists
	UpdateLease(domain.Lease) error                                    // only unreleased leases may change

	AppendEvent(domain.Event) (domain.Event, error)
	Events(EventFilter) ([]domain.Event, error) // ascending id
}

// EventFilter selects events. Zero values mean "no filter". Limit keeps the
// newest Limit matches (still returned in ascending id order).
type EventFilter struct {
	PlanID  int64
	ChunkID int64
	Actor   string
	Type    domain.EventType
	Since   time.Time
	AfterID int64
	Limit   int
}

// Store-level sentinel errors.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("already exists")
)

// Clock supplies the current time; tests inject a controllable one.
type Clock interface{ Now() time.Time }

// SystemClock is the wall clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now().UTC() }
