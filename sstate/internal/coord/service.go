package coord

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// Service implements the coordination use cases on top of a Store.
type Service struct {
	store Store
	clock Clock
}

func New(store Store, clock Clock) *Service {
	if store == nil || clock == nil {
		panic("coord: nil dependency")
	}
	return &Service{store: store, clock: clock}
}

func (s *Service) now() time.Time { return s.clock.Now().UTC() }

func (s *Service) check(ctx context.Context) {
	if s == nil || s.store == nil || ctx == nil {
		panic("coord: invalid service call")
	}
}

// ChunkView is a chunk with its dependency slugs and unreleased lease.
type ChunkView struct {
	Plan      domain.Slug
	Chunk     domain.Chunk
	DependsOn []domain.Slug
	Lease     *domain.Lease // unreleased lease, live or expired
}

// LeaseLive reports whether the chunk has a live lease at now.
func (v ChunkView) LeaseLive(now time.Time) bool { return v.Lease != nil && v.Lease.Live(now) }

// EventView is an event with its plan and chunk slugs resolved.
type EventView struct {
	Event domain.Event
	Plan  domain.Slug
	Chunk *domain.Slug
}

// ClaimResult describes a successful claim.
type ClaimResult struct {
	Outcome  domain.ClaimOutcome // acquired, taken-over or renewed
	Lease    domain.Lease
	Previous *domain.Lease // the closed expired lease on takeover
	Chunk    ChunkView
}

// Board is a plan's chunks with lease state at a point in time.
type Board struct {
	Plan        domain.Plan
	GeneratedAt time.Time
	Chunks      []ChunkView
}

type event struct {
	actor   domain.Actor
	plan    int64
	chunk   int64
	typ     domain.EventType
	payload map[string]any
}

func appendEvent(tx Tx, now time.Time, e event) error {
	_, err := appendEventGet(tx, now, e)
	return err
}

func appendEventGet(tx Tx, now time.Time, e event) (domain.Event, error) {
	var chunk *int64
	if e.chunk != 0 {
		id := e.chunk
		chunk = &id
	}
	ev := domain.Event{TS: now, Actor: e.actor, PlanID: e.plan, ChunkID: chunk, Type: e.typ, Payload: domain.Payload(e.payload)}
	if err := ev.Validate(); err != nil {
		panic("coord: built invalid event: " + err.Error())
	}
	stored, err := tx.AppendEvent(ev)
	if err != nil {
		return stored, err
	}
	if stored.ID <= 0 {
		return stored, errors.New("store returned an event without an id")
	}
	return stored, nil
}

func planBySlug(tx Tx, slug domain.Slug) (domain.Plan, error) {
	p, err := tx.PlanBySlug(slug)
	if errors.Is(err, ErrNotFound) {
		return p, fmt.Errorf("plan %s: %w", slug, ErrNotFound)
	}
	return p, err
}

func chunkBySlug(tx Tx, plan domain.Plan, slug domain.Slug) (domain.Chunk, error) {
	c, err := tx.ChunkBySlug(plan.ID, slug)
	if errors.Is(err, ErrNotFound) {
		return c, fmt.Errorf("chunk %s in plan %s: %w", slug, plan.Slug, ErrNotFound)
	}
	return c, err
}

// CreatePlan adds a plan and its plan-created event.
func (s *Service) CreatePlan(ctx context.Context, actor domain.Actor, slug domain.Slug, title, description string) (domain.Plan, error) {
	s.check(ctx)
	actor.AssertValid()
	slug.AssertValid()
	title, err := domain.CleanLine("title", title, domain.MaxTitleLen)
	if err != nil {
		return domain.Plan{}, err
	}
	if description, err = domain.CleanText("description", description, domain.MaxTextLen); err != nil {
		return domain.Plan{}, err
	}
	if title == "" {
		title = slug.String()
	}
	var out domain.Plan
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := tx.InsertPlan(domain.Plan{Slug: slug, Title: title, Description: description, CreatedAt: now})
		if errors.Is(err, ErrExists) {
			return fmt.Errorf("plan %s: %w", slug, ErrExists)
		}
		if err != nil {
			return err
		}
		out = p
		return appendEvent(tx, now, event{actor, p.ID, 0, domain.EventPlanCreated, map[string]any{"slug": slug.String(), "title": title}})
	})
	return out, err
}

func (s *Service) Plans(ctx context.Context) ([]domain.Plan, error) {
	s.check(ctx)
	var out []domain.Plan
	err := s.store.View(ctx, func(tx Tx) error {
		var err error
		out, err = tx.Plans()
		return err
	})
	if out == nil {
		out = []domain.Plan{}
	}
	return out, err
}

// ChunkSpec describes a chunk to add.
type ChunkSpec struct {
	Slug      domain.Slug
	Title     string
	Detail    string
	OwnerSide *string
	DependsOn []domain.Slug
}

// AddChunk adds a todo chunk. Dependencies must already exist in the same
// plan, so chunk_deps added this way are acyclic by construction.
func (s *Service) AddChunk(ctx context.Context, actor domain.Actor, plan domain.Slug, spec ChunkSpec) (ChunkView, error) {
	s.check(ctx)
	actor.AssertValid()
	plan.AssertValid()
	spec.Slug.AssertValid()
	title, err := domain.CleanLine("title", spec.Title, domain.MaxTitleLen)
	if err != nil {
		return ChunkView{}, err
	}
	if title == "" {
		title = spec.Slug.String()
	}
	detail, err := domain.CleanText("detail", spec.Detail, domain.MaxTextLen)
	if err != nil {
		return ChunkView{}, err
	}
	var side *string
	if spec.OwnerSide != nil {
		v, err := domain.CleanLine("owner side", *spec.OwnerSide, domain.MaxSideLen)
		if err != nil {
			return ChunkView{}, err
		}
		if v != "" {
			side = &v
		}
	}
	var out ChunkView
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		var depIDs []int64
		var depSlugs []domain.Slug
		seen := map[int64]bool{}
		for _, d := range spec.DependsOn {
			d.AssertValid()
			if d == spec.Slug {
				return fmt.Errorf("%w: chunk %s cannot depend on itself", domain.ErrInvalid, d)
			}
			dc, err := chunkBySlug(tx, p, d)
			if err != nil {
				return fmt.Errorf("dependency: %w", err)
			}
			if !seen[dc.ID] {
				seen[dc.ID] = true
				depIDs = append(depIDs, dc.ID)
				depSlugs = append(depSlugs, d)
			}
		}
		c, err := tx.InsertChunk(domain.Chunk{PlanID: p.ID, Slug: spec.Slug, Title: title, Detail: detail, OwnerSide: side,
			Status: domain.StatusTodo, CreatedAt: now, UpdatedAt: now})
		if errors.Is(err, ErrExists) {
			return fmt.Errorf("chunk %s in plan %s: %w", spec.Slug, plan, ErrExists)
		}
		if err != nil {
			return err
		}
		for _, d := range depIDs {
			if err := tx.InsertDep(c.ID, d); err != nil {
				return err
			}
		}
		out = ChunkView{Plan: plan, Chunk: c, DependsOn: nonNilSlugs(depSlugs)}
		payload := map[string]any{"slug": c.Slug.String(), "title": title, "depends_on": slugStrings(depSlugs), "owner_side": side}
		return appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventChunkAdded, payload})
	})
	return out, err
}

func nonNilSlugs(s []domain.Slug) []domain.Slug {
	if s == nil {
		return []domain.Slug{}
	}
	return s
}

func slugStrings(s []domain.Slug) []string {
	out := make([]string, 0, len(s))
	for _, v := range s {
		out = append(out, v.String())
	}
	return out
}

// loadViews builds chunk views for a plan inside a transaction.
func loadViews(tx Tx, p domain.Plan) ([]ChunkView, error) {
	chunks, err := tx.Chunks(p.ID)
	if err != nil {
		return nil, err
	}
	deps, err := tx.Deps(p.ID)
	if err != nil {
		return nil, err
	}
	leases, err := tx.Leases(p.ID, false)
	if err != nil {
		return nil, err
	}
	slugs := map[int64]domain.Slug{}
	for _, c := range chunks {
		slugs[c.ID] = c.Slug
	}
	byChunk := map[int64]domain.Lease{}
	for _, l := range leases {
		if _, dup := byChunk[l.ChunkID]; dup {
			return nil, errors.New("store invariant broken: two unreleased leases on one chunk")
		}
		byChunk[l.ChunkID] = l
	}
	views := make([]ChunkView, 0, len(chunks))
	for _, c := range chunks {
		v := ChunkView{Plan: p.Slug, Chunk: c, DependsOn: []domain.Slug{}}
		for _, d := range deps[c.ID] {
			if sl, ok := slugs[d]; ok {
				v.DependsOn = append(v.DependsOn, sl)
			}
		}
		if l, ok := byChunk[c.ID]; ok {
			l := l
			v.Lease = &l
		}
		views = append(views, v)
	}
	return views, nil
}

func (s *Service) Board(ctx context.Context, plan domain.Slug) (Board, error) {
	s.check(ctx)
	plan.AssertValid()
	var b Board
	err := s.store.View(ctx, func(tx Tx) error {
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		views, err := loadViews(tx, p)
		b = Board{Plan: p, GeneratedAt: s.now(), Chunks: views}
		return err
	})
	return b, err
}

// ChunkDetail is a chunk view plus its lease history and recent events.
type ChunkDetail struct {
	ChunkView
	Leases []domain.Lease
	Events []EventView
}

// ShowChunk returns one chunk with its full lease history and its newest
// eventLimit events (0 = all).
func (s *Service) ShowChunk(ctx context.Context, plan, chunk domain.Slug, eventLimit int) (ChunkDetail, error) {
	s.check(ctx)
	var d ChunkDetail
	err := s.store.View(ctx, func(tx Tx) error {
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		c, err := chunkBySlug(tx, p, chunk)
		if err != nil {
			return err
		}
		views, err := loadViews(tx, p)
		if err != nil {
			return err
		}
		for _, v := range views {
			if v.Chunk.ID == c.ID {
				d.ChunkView = v
			}
		}
		all, err := tx.Leases(p.ID, true)
		if err != nil {
			return err
		}
		d.Leases = []domain.Lease{}
		for _, l := range all {
			if l.ChunkID == c.ID {
				d.Leases = append(d.Leases, l)
			}
		}
		evs, err := tx.Events(EventFilter{PlanID: p.ID, ChunkID: c.ID, Limit: eventLimit})
		if err != nil {
			return err
		}
		d.Events = make([]EventView, 0, len(evs))
		for _, e := range evs {
			slug := c.Slug
			d.Events = append(d.Events, EventView{Event: e, Plan: p.Slug, Chunk: &slug})
		}
		return nil
	})
	return d, err
}

// ClaimRequest asks for a lease on a chunk. Scope, when non-empty, is the
// folder/path the lease covers; empty means unspecified.
type ClaimRequest struct {
	Actor domain.Actor
	Plan  domain.Slug
	Chunk domain.Slug
	TTL   time.Duration
	Scope string
}

// Claim acquires the chunk's lease in one serialized transaction:
//   - no unreleased lease: insert one (lease-acquired);
//   - unreleased but expired: close it (lease-expired), insert the new one
//     (lease-acquired) and, if the holder changes, record lease-taken-over;
//   - live and held by the claimer: renew it (heartbeat, via=claim);
//   - live and held by someone else: *LeaseHeldError, nothing written.
//
// A todo chunk becomes claimed; other statuses are kept; done chunks cannot
// be claimed.
func (s *Service) Claim(ctx context.Context, req ClaimRequest) (ClaimResult, error) {
	s.check(ctx)
	req.Actor.AssertValid()
	req.Plan.AssertValid()
	req.Chunk.AssertValid()
	if _, err := domain.CheckTTL(req.TTL); err != nil {
		return ClaimResult{}, err
	}
	scope, err := domain.CleanLine("scope", req.Scope, domain.MaxScopeLen)
	if err != nil {
		return ClaimResult{}, err
	}
	var res ClaimResult
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, req.Plan)
		if err != nil {
			return err
		}
		c, err := chunkBySlug(tx, p, req.Chunk)
		if err != nil {
			return err
		}
		next, err := domain.Transition(c.Status, domain.ActionClaim)
		if err != nil {
			return err
		}
		cur, ok, err := tx.UnreleasedLease(c.ID)
		if err != nil {
			return err
		}
		var curp *domain.Lease
		if ok {
			curp = &cur
		}
		outcome := domain.DecideClaim(curp, req.Actor, now)
		res.Outcome = outcome
		switch outcome {
		case domain.ClaimContention:
			return &LeaseHeldError{Chunk: c.Slug, Holder: cur.Holder, ExpiresAt: cur.ExpiresAt}
		case domain.ClaimRenew:
			if scope != "" && scope != cur.Scope {
				return fmt.Errorf("%w: you already hold chunk %s with scope %q; release it to change scope", domain.ErrInvalid, c.Slug, cur.Scope)
			}
			l := cur.Renew(now, req.TTL)
			if err := tx.UpdateLease(l); err != nil {
				return err
			}
			res.Lease = l
			if err := appendEvent(tx, now, event{req.Actor, p.ID, c.ID, domain.EventHeartbeat,
				map[string]any{"lease_id": l.ID, "expires_at": domain.FormatTime(l.ExpiresAt), "via": "claim"}}); err != nil {
				return err
			}
		case domain.ClaimTakeover, domain.ClaimAcquire:
			if outcome == domain.ClaimTakeover {
				closed := cur.Close(now, domain.ReleaseExpired)
				if err := tx.UpdateLease(closed); err != nil {
					return err
				}
				res.Previous = &closed
				if err := appendEvent(tx, now, event{req.Actor, p.ID, c.ID, domain.EventLeaseExpired, map[string]any{
					"lease_id": cur.ID, "holder": cur.Holder.String(), "expired_at": domain.FormatTime(cur.ExpiresAt)}}); err != nil {
					return err
				}
			}
			l, err := tx.InsertLease(domain.Lease{ChunkID: c.ID, Holder: req.Actor, Scope: scope, AcquiredAt: now, HeartbeatAt: now, ExpiresAt: now.Add(req.TTL)})
			if errors.Is(err, ErrExists) {
				return errors.New("store invariant broken: unreleased lease appeared inside the claim transaction")
			}
			if err != nil {
				return err
			}
			res.Lease = l
			if err := appendEvent(tx, now, event{req.Actor, p.ID, c.ID, domain.EventLeaseAcquired, map[string]any{
				"lease_id": l.ID, "holder": req.Actor.String(), "scope": scope, "expires_at": domain.FormatTime(l.ExpiresAt), "ttl": req.TTL.String()}}); err != nil {
				return err
			}
			if outcome == domain.ClaimTakeover && cur.Holder != req.Actor {
				if err := appendEvent(tx, now, event{req.Actor, p.ID, c.ID, domain.EventLeaseTakenOver, map[string]any{
					"lease_id": l.ID, "previous_lease_id": cur.ID, "previous_holder": cur.Holder.String()}}); err != nil {
					return err
				}
			}
		default:
			panic("coord: unknown claim outcome")
		}
		if err := setStatus(tx, now, req.Actor, p, &c, next, domain.ActionClaim, "", ""); err != nil {
			return err
		}
		views, err := loadViews(tx, p)
		if err != nil {
			return err
		}
		res.Chunk = findView(views, c.ID)
		return nil
	})
	return res, err
}

func findView(views []ChunkView, id int64) ChunkView {
	for _, v := range views {
		if v.Chunk.ID == id {
			return v
		}
	}
	panic("coord: chunk view missing")
}

// setStatus updates the chunk status (if changed) and records status-changed.
func setStatus(tx Tx, now time.Time, actor domain.Actor, p domain.Plan, c *domain.Chunk, next domain.Status, action domain.Action, reason, message string) error {
	if next == c.Status {
		return nil
	}
	from := c.Status
	c.Status = next
	switch {
	case next == domain.StatusBlocked:
		c.BlockedOn = reason
	default:
		c.BlockedOn = ""
	}
	c.UpdatedAt = now
	if err := tx.UpdateChunk(*c); err != nil {
		return err
	}
	payload := map[string]any{"from": string(from), "to": string(next), "action": string(action)}
	if reason != "" {
		payload["reason"] = reason
	}
	if message != "" {
		payload["message"] = message
	}
	return appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventStatusChanged, payload})
}

// requireHolder returns the actor's live lease on c or a *NotHolderError.
func requireHolder(tx Tx, c domain.Chunk, actor domain.Actor, now time.Time) (domain.Lease, error) {
	l, ok, err := tx.UnreleasedLease(c.ID)
	if err != nil {
		return domain.Lease{}, err
	}
	if !ok {
		return l, &NotHolderError{Chunk: c.Slug, Actor: actor}
	}
	if l.Holder != actor {
		if l.Live(now) {
			return l, &NotHolderError{Chunk: c.Slug, Actor: actor, Holder: l.Holder, ExpiresAt: l.ExpiresAt}
		}
		return l, &NotHolderError{Chunk: c.Slug, Actor: actor}
	}
	if !l.Live(now) {
		return l, &NotHolderError{Chunk: c.Slug, Actor: actor, Holder: l.Holder, ExpiresAt: l.ExpiresAt, Expired: true}
	}
	return l, nil
}

// Heartbeat renews the actor's live lease for ttl from now.
func (s *Service) Heartbeat(ctx context.Context, actor domain.Actor, plan, chunk domain.Slug, ttl time.Duration) (domain.Lease, error) {
	s.check(ctx)
	actor.AssertValid()
	if _, err := domain.CheckTTL(ttl); err != nil {
		return domain.Lease{}, err
	}
	var out domain.Lease
	err := s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		c, err := chunkBySlug(tx, p, chunk)
		if err != nil {
			return err
		}
		l, err := requireHolder(tx, c, actor, now)
		if err != nil {
			return err
		}
		out = l.Renew(now, ttl)
		if err := tx.UpdateLease(out); err != nil {
			return err
		}
		return appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventHeartbeat,
			map[string]any{"lease_id": out.ID, "expires_at": domain.FormatTime(out.ExpiresAt)}})
	})
	return out, err
}

// Release frees the actor's unreleased lease early. The holder may release
// its own lease even after it expired (nobody has taken it over yet).
// claimed/in-progress chunks return to todo; blocked/review keep status.
func (s *Service) Release(ctx context.Context, actor domain.Actor, plan, chunk domain.Slug, message string) (ChunkView, error) {
	s.check(ctx)
	actor.AssertValid()
	message, err := domain.CleanText("message", message, domain.MaxReasonLen)
	if err != nil {
		return ChunkView{}, err
	}
	var out ChunkView
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		c, err := chunkBySlug(tx, p, chunk)
		if err != nil {
			return err
		}
		l, err := requireHolder(tx, c, actor, now)
		var nh *NotHolderError
		if errors.As(err, &nh) && nh.Expired {
			err = nil
		}
		if err != nil {
			return err
		}
		closed := l.Close(now, domain.ReleaseReleased)
		if err := tx.UpdateLease(closed); err != nil {
			return err
		}
		payload := map[string]any{"lease_id": l.ID, "reason": domain.ReleaseReleased, "expired": !l.Live(now)}
		if message != "" {
			payload["message"] = message
		}
		if err := appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventLeaseReleased, payload}); err != nil {
			return err
		}
		next, err := domain.Transition(c.Status, domain.ActionRelease)
		if err != nil {
			return err
		}
		if err := setStatus(tx, now, actor, p, &c, next, domain.ActionRelease, "", message); err != nil {
			return err
		}
		views, err := loadViews(tx, p)
		if err == nil {
			out = findView(views, c.ID)
		}
		return err
	})
	return out, err
}

// Act applies a holder-only status action (start, review, block, unblock,
// complete). block requires a reason. complete also releases the lease
// (reason "completed", with a lease-released event).
func (s *Service) Act(ctx context.Context, actor domain.Actor, plan, chunk domain.Slug, action domain.Action, reason, message string) (ChunkView, error) {
	s.check(ctx)
	actor.AssertValid()
	switch action {
	case domain.ActionStart, domain.ActionReview, domain.ActionBlock, domain.ActionUnblock, domain.ActionComplete:
	default:
		panic("coord: Act with unsupported action " + string(action))
	}
	reason, err := domain.CleanLine("reason", reason, domain.MaxReasonLen)
	if err != nil {
		return ChunkView{}, err
	}
	if action == domain.ActionBlock && reason == "" {
		return ChunkView{}, fmt.Errorf("%w: block requires --reason (what blocks it and who unblocks)", domain.ErrInvalid)
	}
	if action != domain.ActionBlock && reason != "" {
		return ChunkView{}, fmt.Errorf("%w: --reason applies only to block", domain.ErrInvalid)
	}
	if message, err = domain.CleanText("message", message, domain.MaxReasonLen); err != nil {
		return ChunkView{}, err
	}
	var out ChunkView
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		c, err := chunkBySlug(tx, p, chunk)
		if err != nil {
			return err
		}
		l, err := requireHolder(tx, c, actor, now)
		if err != nil {
			return err
		}
		next, err := domain.Transition(c.Status, action)
		if err != nil {
			return err
		}
		if err := setStatus(tx, now, actor, p, &c, next, action, reason, message); err != nil {
			return err
		}
		if action == domain.ActionComplete {
			closed := l.Close(now, domain.ReleaseCompleted)
			if err := tx.UpdateLease(closed); err != nil {
				return err
			}
			if err := appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventLeaseReleased,
				map[string]any{"lease_id": l.ID, "reason": domain.ReleaseCompleted}}); err != nil {
				return err
			}
		}
		views, err := loadViews(tx, p)
		if err == nil {
			out = findView(views, c.ID)
		}
		return err
	})
	return out, err
}

// Note appends a free-text note event to a plan, optionally about a chunk.
func (s *Service) Note(ctx context.Context, actor domain.Actor, plan domain.Slug, chunk *domain.Slug, text string) (EventView, error) {
	s.check(ctx)
	actor.AssertValid()
	text, err := domain.CleanText("note", text, domain.MaxTextLen)
	if err != nil {
		return EventView{}, err
	}
	if text == "" {
		return EventView{}, fmt.Errorf("%w: note text is required", domain.ErrInvalid)
	}
	var out EventView
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := planBySlug(tx, plan)
		if err != nil {
			return err
		}
		var chunkID int64
		if chunk != nil {
			c, err := chunkBySlug(tx, p, *chunk)
			if err != nil {
				return err
			}
			chunkID = c.ID
		}
		e, err := appendEventGet(tx, now, event{actor, p.ID, chunkID, domain.EventNote, map[string]any{"text": text}})
		out = EventView{Event: e, Plan: p.Slug, Chunk: chunk}
		return err
	})
	return out, err
}

// EventQuery filters events by slugs and actor/type/time.
type EventQuery struct {
	Plan    *domain.Slug
	Chunk   *domain.Slug // requires Plan
	Actor   string
	Type    domain.EventType
	Since   time.Time
	AfterID int64
	Limit   int
}

// Events returns matching events in ascending id order.
func (s *Service) Events(ctx context.Context, q EventQuery) ([]EventView, error) {
	s.check(ctx)
	if q.Chunk != nil && q.Plan == nil {
		return nil, fmt.Errorf("%w: --chunk requires --plan", domain.ErrInvalid)
	}
	if q.Limit < 0 {
		return nil, fmt.Errorf("%w: limit must not be negative", domain.ErrInvalid)
	}
	out := []EventView{}
	err := s.store.View(ctx, func(tx Tx) error {
		f := EventFilter{Actor: q.Actor, Type: q.Type, Since: q.Since, AfterID: q.AfterID, Limit: q.Limit}
		plans, err := tx.Plans()
		if err != nil {
			return err
		}
		planSlugs := map[int64]domain.Slug{}
		chunkSlugs := map[int64]domain.Slug{}
		for _, p := range plans {
			planSlugs[p.ID] = p.Slug
			if q.Plan != nil && p.Slug != *q.Plan {
				continue
			}
			cs, err := tx.Chunks(p.ID)
			if err != nil {
				return err
			}
			for _, c := range cs {
				chunkSlugs[c.ID] = c.Slug
			}
		}
		if q.Plan != nil {
			p, err := planBySlug(tx, *q.Plan)
			if err != nil {
				return err
			}
			f.PlanID = p.ID
			if q.Chunk != nil {
				c, err := chunkBySlug(tx, p, *q.Chunk)
				if err != nil {
					return err
				}
				f.ChunkID = c.ID
			}
		}
		evs, err := tx.Events(f)
		if err != nil {
			return err
		}
		for _, e := range evs {
			v := EventView{Event: e, Plan: planSlugs[e.PlanID]}
			if e.ChunkID != nil {
				if sl, ok := chunkSlugs[*e.ChunkID]; ok {
					sl := sl
					v.Chunk = &sl
				}
			}
			out = append(out, v)
		}
		return nil
	})
	return out, err
}

// ImportResult summarizes a legacy import.
type ImportResult struct {
	Plan     domain.Plan
	Chunks   int
	Leases   int
	Notes    int
	Warnings []string
}

// ImportLegacy imports a parsed legacy folder in one transaction. A second
// import of the same plan slug is refused with ErrExists. Chunks with a
// legacy owner (or claim marker) and a non-done state get a fresh lease of
// ttl held by that owner; a todo chunk with such a claim becomes claimed.
// log.md entries become note events by their heading's actor (the importer
// if the heading has no valid actor), original timestamps in the payload.
func (s *Service) ImportLegacy(ctx context.Context, actor domain.Actor, lp domain.LegacyPlan, ttl time.Duration) (ImportResult, error) {
	s.check(ctx)
	actor.AssertValid()
	lp.Slug.AssertValid()
	if _, err := domain.CheckTTL(ttl); err != nil {
		return ImportResult{}, err
	}
	desc, err := domain.CleanText("description", lp.Description, domain.MaxTextLen)
	if err != nil {
		return ImportResult{}, err
	}
	res := ImportResult{Warnings: append([]string{}, lp.Warnings...)}
	err = s.store.Update(ctx, func(tx Tx) error {
		now := s.now()
		p, err := tx.InsertPlan(domain.Plan{Slug: lp.Slug, Title: lp.Slug.String(), Description: desc, CreatedAt: now})
		if errors.Is(err, ErrExists) {
			return fmt.Errorf("plan %s %w; refusing to import it again", lp.Slug, ErrExists)
		}
		if err != nil {
			return err
		}
		res.Plan = p
		if err := appendEvent(tx, now, event{actor, p.ID, 0, domain.EventPlanCreated, map[string]any{"slug": p.Slug.String(), "title": p.Title, "source": "legacy"}}); err != nil {
			return err
		}
		ids := map[domain.Slug]int64{}
		chunks := map[domain.Slug]domain.Chunk{}
		for _, lc := range lp.Chunks {
			lc.Slug.AssertValid()
			if _, dup := ids[lc.Slug]; dup {
				return fmt.Errorf("%w: duplicate legacy chunk %s", domain.ErrInvalid, lc.Slug)
			}
			c, err := importChunk(tx, now, actor, p, lc)
			if err != nil {
				return fmt.Errorf("legacy chunk %s: %w", lc.Slug, err)
			}
			ids[lc.Slug], chunks[lc.Slug] = c.ID, c
			res.Chunks++
		}
		for _, lc := range lp.Chunks {
			seen := map[int64]bool{}
			for _, d := range lc.DependsOn {
				did, ok := ids[d]
				switch {
				case !ok:
					res.Warnings = append(res.Warnings, fmt.Sprintf("chunk %s: dependency %s not found; skipped", lc.Slug, d))
				case did == ids[lc.Slug]:
					res.Warnings = append(res.Warnings, fmt.Sprintf("chunk %s: self-dependency skipped", lc.Slug))
				case !seen[did]:
					seen[did] = true
					if err := tx.InsertDep(ids[lc.Slug], did); err != nil {
						return err
					}
				}
			}
		}
		for _, lc := range lp.Chunks {
			holder := lc.Owner
			if domain.LegacyUnset(holder) || lc.Status == domain.StatusDone {
				continue
			}
			h, err := domain.NewActor(strings.ToLower(holder))
			if err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("chunk %s: legacy owner %q is not a valid actor; no lease created", lc.Slug, holder))
				continue
			}
			scope := ""
			if !domain.LegacyUnset(lc.Worktree) {
				if sc, err := domain.CleanLine("scope", lc.Worktree, domain.MaxScopeLen); err == nil {
					scope = sc
				}
			}
			c := chunks[lc.Slug]
			l, err := tx.InsertLease(domain.Lease{ChunkID: c.ID, Holder: h, Scope: scope, AcquiredAt: now, HeartbeatAt: now, ExpiresAt: now.Add(ttl)})
			if err != nil {
				return err
			}
			res.Leases++
			if err := appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventLeaseAcquired, map[string]any{
				"lease_id": l.ID, "holder": h.String(), "scope": scope, "expires_at": domain.FormatTime(l.ExpiresAt),
				"ttl": ttl.String(), "source": "legacy", "legacy_claim": lc.Claim}}); err != nil {
				return err
			}
			if next, err := domain.Transition(c.Status, domain.ActionClaim); err == nil {
				if err := setStatus(tx, now, actor, p, &c, next, domain.ActionClaim, "", "legacy claim"); err != nil {
					return err
				}
			}
		}
		for _, n := range lp.Notes {
			who := n.Actor
			payload := map[string]any{"text": n.Body, "heading": n.Heading, "legacy_ts": n.TS, "source": "legacy-log"}
			if who.IsZero() {
				who = actor
				payload["legacy_actor"] = n.RawActor
			}
			if body, err := domain.CleanText("note", n.Body, domain.MaxTextLen); err != nil {
				return fmt.Errorf("log entry %q: %w", n.Heading, err)
			} else {
				payload["text"] = body
			}
			if err := appendEvent(tx, now, event{who, p.ID, 0, domain.EventNote, payload}); err != nil {
				return err
			}
			res.Notes++
		}
		sort.Strings(res.Warnings)
		return appendEvent(tx, now, event{actor, p.ID, 0, domain.EventLegacyImported, map[string]any{
			"chunks": res.Chunks, "leases": res.Leases, "notes": res.Notes, "warnings": res.Warnings}})
	})
	if err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

func importChunk(tx Tx, now time.Time, actor domain.Actor, p domain.Plan, lc domain.LegacyChunk) (domain.Chunk, error) {
	title, err := domain.CleanLine("title", lc.Title, domain.MaxTitleLen)
	if err != nil {
		return domain.Chunk{}, err
	}
	if title == "" {
		title = lc.Slug.String()
	}
	detail, err := domain.CleanText("detail", lc.Body, domain.MaxTextLen)
	if err != nil {
		return domain.Chunk{}, err
	}
	var side *string
	if !domain.LegacyUnset(lc.Side) {
		v, err := domain.CleanLine("side", lc.Side, domain.MaxSideLen)
		if err != nil {
			return domain.Chunk{}, err
		}
		side = &v
	}
	blocked := ""
	if lc.Status == domain.StatusBlocked {
		if blocked, err = domain.CleanLine("blocked_on", lc.BlockedOn, domain.MaxReasonLen); err != nil {
			return domain.Chunk{}, err
		}
		if domain.LegacyUnset(blocked) {
			blocked = "unspecified (legacy import)"
		}
	}
	c, err := tx.InsertChunk(domain.Chunk{PlanID: p.ID, Slug: lc.Slug, Title: title, Detail: detail, OwnerSide: side,
		Status: lc.Status, BlockedOn: blocked, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return c, err
	}
	legacy := map[string]any{"state": lc.State, "owner": lc.Owner, "agent": lc.Agent, "heartbeat": lc.Heartbeat,
		"branch": lc.Branch, "worktree": lc.Worktree, "output": lc.Output, "blocked_on": lc.BlockedOn, "claim": lc.Claim,
		"depends_on": slugStrings(lc.DependsOn)}
	payload := map[string]any{"slug": c.Slug.String(), "title": title, "owner_side": side, "status": string(c.Status),
		"source": "legacy", "legacy": legacy}
	return c, appendEvent(tx, now, event{actor, p.ID, c.ID, domain.EventChunkAdded, payload})
}
