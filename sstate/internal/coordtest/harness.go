package coordtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// Clock is a manually advanced coord.Clock, safe for concurrent use.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

func NewClock(t time.Time) *Clock { return &Clock{t: t.UTC()} }

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// OpKind enumerates operations of the lease property/fuzz harness.
type OpKind uint8

const (
	OpClaim OpKind = iota
	OpHeartbeat
	OpRelease
	OpComplete
	OpBlock
	OpStart
	OpReview
	OpUnblock
	OpAdvance
	numOps
)

var opNames = [...]string{"claim", "heartbeat", "release", "complete", "block", "start", "review", "unblock", "advance"}

func (k OpKind) String() string {
	if int(k) < len(opNames) {
		return opNames[k]
	}
	return fmt.Sprintf("op(%d)", k)
}

// Op is one harness operation. Arg is the TTL (claim/heartbeat) or the
// clock advance, in seconds.
type Op struct {
	Kind  OpKind
	Actor int
	Chunk int
	Arg   int
}

func (o Op) String() string { return fmt.Sprintf("%s(a%d,c%d,%d)", o.Kind, o.Actor, o.Chunk, o.Arg) }

// DecodeOps turns arbitrary bytes into ops (4 bytes each); any input is valid.
func DecodeOps(data []byte, actors, chunks int) []Op {
	ops := make([]Op, 0, len(data)/4)
	for i := 0; i+3 < len(data); i += 4 {
		ops = append(ops, Op{Kind: OpKind(data[i] % byte(numOps)), Actor: int(data[i+1]) % actors, Chunk: int(data[i+2]) % chunks, Arg: int(data[i+3])})
	}
	return ops
}

// RandomOps generates n ops from r.
func RandomOps(r *rand.Rand, n, actors, chunks int) []Op {
	ops := make([]Op, n)
	for i := range ops {
		ops[i] = Op{Kind: OpKind(r.Intn(int(numOps))), Actor: r.Intn(actors), Chunk: r.Intn(chunks), Arg: r.Intn(256)}
	}
	return ops
}

func ttlOf(arg int) time.Duration     { return time.Duration(1+arg%120) * time.Second }
func advanceOf(arg int) time.Duration { return time.Duration(arg%200) * time.Second }

type modelChunk struct {
	holder  int // -1: no unreleased lease
	expires time.Time
	status  domain.Status
}

// Harness drives a Service over any Store and checks every result against a
// reference model plus the store-level invariants.
type Harness struct {
	Svc    *coord.Service
	Store  coord.Store
	Clock  *Clock
	Plan   domain.Slug
	Chunks []domain.Slug
	Actors []domain.Actor
	model  []modelChunk
	seen   []byte // JSON of the events observed at the last check
	nSeen  int
}

// NewHarness creates a plan with the given number of chunks and actors.
func NewHarness(ctx context.Context, store coord.Store, actors, chunks int) (*Harness, error) {
	clock := NewClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	h := &Harness{Svc: coord.New(store, clock), Store: store, Clock: clock, Plan: domain.MustSlug("prop")}
	admin := domain.MustActor("admin")
	if _, err := h.Svc.CreatePlan(ctx, admin, h.Plan, "", ""); err != nil {
		return nil, err
	}
	for i := 0; i < actors; i++ {
		h.Actors = append(h.Actors, domain.MustActor(fmt.Sprintf("agent-%d", i)))
	}
	for i := 0; i < chunks; i++ {
		s := domain.MustSlug(fmt.Sprintf("c%02d", i))
		if _, err := h.Svc.AddChunk(ctx, admin, h.Plan, coord.ChunkSpec{Slug: s}); err != nil {
			return nil, err
		}
		h.Chunks = append(h.Chunks, s)
		h.model = append(h.model, modelChunk{holder: -1, status: domain.StatusTodo})
	}
	return h, h.Check(ctx)
}

func errKind(err error) string {
	var held *coord.LeaseHeldError
	var nh *coord.NotHolderError
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &held):
		return "held"
	case errors.As(err, &nh):
		return "not-holder"
	case errors.Is(err, domain.ErrTransition):
		return "transition"
	default:
		return "other: " + err.Error()
	}
}

// Apply runs op and returns an error if the service result disagrees with
// the model. Expected domain errors (contention etc.) are not failures.
func (h *Harness) Apply(ctx context.Context, op Op) error {
	a, ci := op.Actor, op.Chunk
	if a < 0 || a >= len(h.Actors) || ci < 0 || ci >= len(h.Chunks) {
		return fmt.Errorf("op out of range: %v", op)
	}
	actor, chunk := h.Actors[a], h.Chunks[ci]
	m := &h.model[ci]
	now := h.Clock.Now()
	live := m.holder >= 0 && m.expires.After(now)
	want, got := "ok", ""
	switch op.Kind {
	case OpAdvance:
		h.Clock.Advance(advanceOf(op.Arg))
		return nil
	case OpClaim:
		ttl := ttlOf(op.Arg)
		res, err := h.Svc.Claim(ctx, coord.ClaimRequest{Actor: actor, Plan: h.Plan, Chunk: chunk, TTL: ttl})
		got = errKind(err)
		var wantOutcome domain.ClaimOutcome
		switch {
		case m.status == domain.StatusDone:
			want = "transition"
		case live && m.holder != a:
			want = "held"
		default:
			switch {
			case live:
				wantOutcome = domain.ClaimRenew
			case m.holder >= 0:
				wantOutcome = domain.ClaimTakeover
			default:
				wantOutcome = domain.ClaimAcquire
			}
			m.holder, m.expires = a, now.Add(ttl)
			if m.status == domain.StatusTodo {
				m.status = domain.StatusClaimed
			}
		}
		if err == nil && res.Outcome != wantOutcome {
			return fmt.Errorf("%v: outcome %s, model %s", op, res.Outcome, wantOutcome)
		}
	case OpHeartbeat:
		_, err := h.Svc.Heartbeat(ctx, actor, h.Plan, chunk, ttlOf(op.Arg))
		got = errKind(err)
		if live && m.holder == a {
			m.expires = now.Add(ttlOf(op.Arg))
		} else {
			want = "not-holder"
		}
	case OpRelease:
		_, err := h.Svc.Release(ctx, actor, h.Plan, chunk, "")
		got = errKind(err)
		if m.holder == a {
			m.holder = -1
			if next, err := domain.Transition(m.status, domain.ActionRelease); err == nil {
				m.status = next
			}
		} else {
			want = "not-holder"
		}
	case OpComplete, OpBlock, OpStart, OpReview, OpUnblock:
		action := map[OpKind]domain.Action{OpComplete: domain.ActionComplete, OpBlock: domain.ActionBlock,
			OpStart: domain.ActionStart, OpReview: domain.ActionReview, OpUnblock: domain.ActionUnblock}[op.Kind]
		reason := ""
		if action == domain.ActionBlock {
			reason = "waiting on agent-x"
		}
		_, err := h.Svc.Act(ctx, actor, h.Plan, chunk, action, reason, "")
		got = errKind(err)
		if !(live && m.holder == a) {
			want = "not-holder"
		} else if next, terr := domain.Transition(m.status, action); terr != nil {
			want = "transition"
		} else {
			m.status = next
			if action == domain.ActionComplete {
				m.holder = -1
			}
		}
	default:
		return fmt.Errorf("unknown op %v", op)
	}
	if got != want {
		return fmt.Errorf("%v at %s: got %s, model expects %s", op, now.Format(time.RFC3339), got, want)
	}
	return nil
}

// Check verifies store invariants and agreement with the model:
//   - at most one unreleased (hence at most one live) lease per chunk;
//   - each lease row is matched by exactly one lease-acquired event;
//   - event ids strictly increase and earlier events never change;
//   - chunk status and lease holder match the model; done chunks hold no lease.
func (h *Harness) Check(ctx context.Context) error {
	return h.Store.View(ctx, func(tx coord.Tx) error {
		p, err := tx.PlanBySlug(h.Plan)
		if err != nil {
			return err
		}
		leases, err := tx.Leases(p.ID, true)
		if err != nil {
			return err
		}
		now := h.Clock.Now()
		unreleased, livePer := map[int64]int{}, map[int64]int{}
		leaseIDs := map[int64]bool{}
		for _, l := range leases {
			if err := l.Validate(); err != nil {
				return fmt.Errorf("lease %d: %w", l.ID, err)
			}
			leaseIDs[l.ID] = true
			if l.Unreleased() {
				unreleased[l.ChunkID]++
			}
			if l.Live(now) {
				livePer[l.ChunkID]++
			}
		}
		for c, n := range unreleased {
			if n > 1 || livePer[c] > 1 {
				return fmt.Errorf("chunk %d has %d unreleased / %d live leases", c, n, livePer[c])
			}
		}
		events, err := tx.Events(coord.EventFilter{})
		if err != nil {
			return err
		}
		acquired := map[int64]int{}
		var last int64
		for _, e := range events {
			if e.ID <= last {
				return fmt.Errorf("event ids not strictly increasing: %d after %d", e.ID, last)
			}
			last = e.ID
			if e.Type == domain.EventLeaseAcquired {
				var pl struct {
					LeaseID int64 `json:"lease_id"`
				}
				if err := json.Unmarshal(e.Payload, &pl); err != nil {
					return err
				}
				acquired[pl.LeaseID]++
			}
		}
		if len(acquired) != len(leaseIDs) {
			return fmt.Errorf("%d lease rows but %d distinct lease-acquired events", len(leaseIDs), len(acquired))
		}
		for id, n := range acquired {
			if n != 1 || !leaseIDs[id] {
				return fmt.Errorf("lease %d has %d lease-acquired events (row exists: %v)", id, n, leaseIDs[id])
			}
		}
		if len(events) < h.nSeen {
			return fmt.Errorf("event log shrank from %d to %d", h.nSeen, len(events))
		}
		enc, prefix := encodeEvents(events), encodeEvents(events[:h.nSeen])
		if h.seen != nil && !bytes.Equal(prefix, h.seen) {
			return errors.New("earlier events changed")
		}
		h.seen, h.nSeen = enc, len(events)
		for i, slug := range h.Chunks {
			c, err := tx.ChunkBySlug(p.ID, slug)
			if err != nil {
				return err
			}
			m := h.model[i]
			if c.Status != m.status {
				return fmt.Errorf("chunk %s status %s, model %s", slug, c.Status, m.status)
			}
			l, ok, err := tx.UnreleasedLease(c.ID)
			if err != nil {
				return err
			}
			if ok != (m.holder >= 0) || ok && (l.Holder != h.Actors[m.holder] || !l.ExpiresAt.Equal(m.expires)) {
				return fmt.Errorf("chunk %s lease %+v disagrees with model %+v", slug, l, m)
			}
			if c.Status == domain.StatusDone && ok {
				return fmt.Errorf("done chunk %s holds a lease", slug)
			}
		}
		return nil
	})
}

// Run applies ops, checking invariants after each one.
func (h *Harness) Run(ctx context.Context, ops []Op) error {
	for i, op := range ops {
		if err := h.Apply(ctx, op); err != nil {
			return fmt.Errorf("op %d: %w", i, err)
		}
		if err := h.Check(ctx); err != nil {
			return fmt.Errorf("after op %d %v: %w", i, op, err)
		}
	}
	return nil
}

func encodeEvents(events []domain.Event) []byte {
	var b bytes.Buffer
	for _, e := range events {
		chunk := int64(0)
		if e.ChunkID != nil {
			chunk = *e.ChunkID
		}
		fmt.Fprintf(&b, "%d|%s|%s|%d|%d|%s|%s\n", e.ID, domain.FormatTime(e.TS), e.Actor, e.PlanID, chunk, e.Type, e.Payload)
	}
	return b.Bytes()
}

// CheckLeaseInvariants checks model-free invariants across every plan in a
// store: at most one unreleased lease per chunk, strictly increasing event
// ids, and exactly one lease-acquired event per lease row.
func CheckLeaseInvariants(ctx context.Context, store coord.Store) error {
	return store.View(ctx, func(tx coord.Tx) error {
		plans, err := tx.Plans()
		if err != nil {
			return err
		}
		leaseIDs := map[int64]bool{}
		for _, p := range plans {
			leases, err := tx.Leases(p.ID, true)
			if err != nil {
				return err
			}
			unreleased := map[int64]int{}
			for _, l := range leases {
				if err := l.Validate(); err != nil {
					return err
				}
				leaseIDs[l.ID] = true
				if l.Unreleased() {
					if unreleased[l.ChunkID]++; unreleased[l.ChunkID] > 1 {
						return fmt.Errorf("chunk %d has two unreleased leases", l.ChunkID)
					}
				}
			}
		}
		events, err := tx.Events(coord.EventFilter{})
		if err != nil {
			return err
		}
		var last int64
		acquired := map[int64]int{}
		for _, e := range events {
			if e.ID <= last {
				return fmt.Errorf("event ids not increasing: %d after %d", e.ID, last)
			}
			last = e.ID
			if e.Type == domain.EventLeaseAcquired {
				var pl struct {
					LeaseID int64 `json:"lease_id"`
				}
				if err := json.Unmarshal(e.Payload, &pl); err != nil {
					return err
				}
				acquired[pl.LeaseID]++
			}
		}
		if len(acquired) != len(leaseIDs) {
			return fmt.Errorf("%d leases, %d acquired events", len(leaseIDs), len(acquired))
		}
		for id, n := range acquired {
			if n != 1 || !leaseIDs[id] {
				return fmt.Errorf("lease %d: %d acquired events", id, n)
			}
		}
		return nil
	})
}
