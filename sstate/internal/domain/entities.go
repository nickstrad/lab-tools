package domain

import (
	"encoding/json"
	"errors"
	"time"
)

// Plan is a body of chunked work (e.g. home-lab-platform).
type Plan struct {
	ID          int64
	Slug        Slug
	Title       string
	Description string
	CreatedAt   time.Time
}

// Validate checks a plan read from or written to a store. ID 0 means "not
// yet stored".
func (p Plan) Validate() error {
	if p.ID < 0 || p.Slug.IsZero() || p.CreatedAt.IsZero() {
		return errors.New("invalid plan record")
	}
	if _, err := CleanLine("title", p.Title, MaxTitleLen); err != nil {
		return err
	}
	if _, err := CleanText("description", p.Description, MaxTextLen); err != nil {
		return err
	}
	return nil
}

// Chunk is one unit of work in a plan. OwnerSide is the seat family it was
// planned for (nullable free text); BlockedOn is the reason while blocked.
type Chunk struct {
	ID        int64
	PlanID    int64
	Slug      Slug
	Title     string
	Detail    string
	OwnerSide *string
	Status    Status
	BlockedOn string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (c Chunk) Validate() error {
	if c.ID < 0 || c.PlanID <= 0 || c.Slug.IsZero() || !c.Status.Valid() || c.CreatedAt.IsZero() || c.UpdatedAt.Before(c.CreatedAt) {
		return errors.New("invalid chunk record")
	}
	if _, err := CleanLine("title", c.Title, MaxTitleLen); err != nil {
		return err
	}
	if _, err := CleanText("detail", c.Detail, MaxTextLen); err != nil {
		return err
	}
	if c.OwnerSide != nil {
		if _, err := CleanLine("owner side", *c.OwnerSide, MaxSideLen); err != nil {
			return err
		}
	}
	if _, err := CleanLine("blocked reason", c.BlockedOn, MaxReasonLen); err != nil {
		return err
	}
	return nil
}

// Release reasons recorded on closed leases.
const (
	ReleaseReleased  = "released"
	ReleaseExpired   = "expired"
	ReleaseCompleted = "completed"
)

func validReleaseReason(r string) bool {
	return r == ReleaseReleased || r == ReleaseExpired || r == ReleaseCompleted
}

// Lease grants its holder the right to modify a chunk's work (Scope names
// the folder/path it covers). A lease is unreleased while ReleasedAt is nil;
// it is live iff unreleased and ExpiresAt is after now. At most one
// unreleased lease exists per chunk.
type Lease struct {
	ID            int64
	ChunkID       int64
	Holder        Actor
	Scope         string
	AcquiredAt    time.Time
	HeartbeatAt   time.Time
	ExpiresAt     time.Time
	ReleasedAt    *time.Time
	ReleaseReason string
}

func (l Lease) Validate() error {
	if l.ID < 0 || l.ChunkID <= 0 || l.Holder.IsZero() || l.AcquiredAt.IsZero() ||
		l.HeartbeatAt.Before(l.AcquiredAt) || !l.ExpiresAt.After(l.HeartbeatAt) {
		return errors.New("invalid lease record")
	}
	if (l.ReleasedAt == nil) != (l.ReleaseReason == "") {
		return errors.New("invalid lease record: release time and reason must be set together")
	}
	if l.ReleasedAt != nil && (!validReleaseReason(l.ReleaseReason) || l.ReleasedAt.Before(l.AcquiredAt)) {
		return errors.New("invalid lease record: release")
	}
	if _, err := CleanLine("scope", l.Scope, MaxScopeLen); err != nil {
		return err
	}
	return nil
}

func (l Lease) Unreleased() bool           { return l.ReleasedAt == nil }
func (l Lease) Live(now time.Time) bool    { return l.ReleasedAt == nil && l.ExpiresAt.After(now) }
func (l Lease) Expired(now time.Time) bool { return l.ReleasedAt == nil && !l.ExpiresAt.After(now) }

// Close returns the lease released at now for reason.
func (l Lease) Close(now time.Time, reason string) Lease {
	assert(l.Unreleased() && validReleaseReason(reason), "close of released lease")
	if now.Before(l.AcquiredAt) {
		now = l.AcquiredAt
	}
	t := now.UTC()
	l.ReleasedAt = &t
	l.ReleaseReason = reason
	return l
}

// Renew returns the lease heartbeated at now with a new expiry.
func (l Lease) Renew(now time.Time, ttl time.Duration) Lease {
	assert(l.Unreleased() && ttl >= MinTTL, "renew")
	if now.Before(l.HeartbeatAt) {
		now = l.HeartbeatAt
	}
	l.HeartbeatAt = now.UTC()
	l.ExpiresAt = now.Add(ttl).UTC()
	return l
}

// ClaimOutcome is the decision for a claim given the chunk's unreleased
// lease (if any).
type ClaimOutcome string

const (
	ClaimAcquire    ClaimOutcome = "acquired"   // no unreleased lease
	ClaimTakeover   ClaimOutcome = "taken-over" // unreleased lease exists but expired
	ClaimRenew      ClaimOutcome = "renewed"    // the actor already holds the live lease
	ClaimContention ClaimOutcome = "contention" // someone else holds the live lease
)

// DecideClaim is the lease state machine for a claim. A live lease is never
// stolen; a live lease held by the claimer is renewed (idempotent claim);
// an expired one is closed and replaced.
func DecideClaim(current *Lease, actor Actor, now time.Time) ClaimOutcome {
	actor.AssertValid()
	switch {
	case current == nil:
		return ClaimAcquire
	case !current.Unreleased():
		panic("domain invariant violated: DecideClaim given a released lease")
	case !current.Live(now):
		return ClaimTakeover
	case current.Holder == actor:
		return ClaimRenew
	default:
		return ClaimContention
	}
}

// EventType names an event in the append-only log.
type EventType string

const (
	EventPlanCreated    EventType = "plan-created"
	EventChunkAdded     EventType = "chunk-added"
	EventLeaseAcquired  EventType = "lease-acquired"
	EventLeaseReleased  EventType = "lease-released"
	EventLeaseExpired   EventType = "lease-expired"
	EventLeaseTakenOver EventType = "lease-taken-over"
	EventHeartbeat      EventType = "heartbeat"
	EventStatusChanged  EventType = "status-changed"
	EventNote           EventType = "note"
	EventLegacyImported EventType = "legacy-imported"
)

var EventTypes = []EventType{EventPlanCreated, EventChunkAdded, EventLeaseAcquired, EventLeaseReleased,
	EventLeaseExpired, EventLeaseTakenOver, EventHeartbeat, EventStatusChanged, EventNote, EventLegacyImported}

func ParseEventType(s string) (EventType, error) {
	for _, t := range EventTypes {
		if string(t) == s {
			return t, nil
		}
	}
	return "", invalid("unknown event type %q", s)
}

// Event is one append-only log record. Payload is a JSON object.
type Event struct {
	ID      int64
	TS      time.Time
	Actor   Actor
	PlanID  int64
	ChunkID *int64
	Type    EventType
	Payload json.RawMessage
}

func (e Event) Validate() error {
	if e.ID < 0 || e.TS.IsZero() || e.Actor.IsZero() || e.PlanID <= 0 || (e.ChunkID != nil && *e.ChunkID <= 0) {
		return errors.New("invalid event record")
	}
	if _, err := ParseEventType(string(e.Type)); err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	if len(e.Payload) == 0 || json.Unmarshal(e.Payload, &obj) != nil || obj == nil {
		return errors.New("invalid event record: payload must be a JSON object")
	}
	return nil
}

// Payload encodes a JSON object payload. Values must be JSON-encodable.
func Payload(fields map[string]any) json.RawMessage {
	if fields == nil {
		fields = map[string]any{}
	}
	b, err := json.Marshal(fields)
	assert(err == nil, "payload encoding")
	return b
}
