// Package coordtest provides an in-memory coord.Store and reusable
// property checks that run against any Store implementation. It is used by
// tests only.
package coordtest

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

type memState struct {
	plans   []domain.Plan
	chunks  []domain.Chunk
	deps    [][2]int64
	leases  []domain.Lease
	events  []domain.Event
	nextIDs [4]int64 // plans, chunks, leases, events
}

func (s *memState) clone() *memState {
	c := &memState{nextIDs: s.nextIDs}
	c.plans = append([]domain.Plan(nil), s.plans...)
	c.chunks = make([]domain.Chunk, len(s.chunks))
	for i, ch := range s.chunks {
		if ch.OwnerSide != nil {
			v := *ch.OwnerSide
			ch.OwnerSide = &v
		}
		c.chunks[i] = ch
	}
	c.deps = append([][2]int64(nil), s.deps...)
	c.leases = make([]domain.Lease, len(s.leases))
	for i, l := range s.leases {
		c.leases[i] = copyLease(l)
	}
	c.events = make([]domain.Event, len(s.events))
	for i, e := range s.events {
		c.events[i] = copyEvent(e)
	}
	return c
}

func copyLease(l domain.Lease) domain.Lease {
	if l.ReleasedAt != nil {
		t := *l.ReleasedAt
		l.ReleasedAt = &t
	}
	return l
}

func copyEvent(e domain.Event) domain.Event {
	if e.ChunkID != nil {
		v := *e.ChunkID
		e.ChunkID = &v
	}
	e.Payload = append(json.RawMessage(nil), e.Payload...)
	return e
}

// MemStore is a coord.Store held in memory. Update runs on a copy and
// commits it only if fn succeeds, so failed transactions leave no trace.
// It enforces the same constraints as the SQLite schema.
type MemStore struct {
	mu    sync.Mutex
	state *memState
	// FailAppend, if set, makes AppendEvent fail (for rollback tests).
	FailAppend func(domain.Event) error
}

func NewMemStore() *MemStore { return &MemStore{state: &memState{}} }

func (m *MemStore) Update(ctx context.Context, fn func(coord.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	work := m.state.clone()
	if err := fn(&memTx{s: work, store: m}); err != nil {
		return err
	}
	m.state = work
	return nil
}

func (m *MemStore) View(ctx context.Context, fn func(coord.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	snap := m.state.clone()
	m.mu.Unlock()
	return fn(&memTx{s: snap, readOnly: true, store: m})
}

type memTx struct {
	s        *memState
	readOnly bool
	store    *MemStore
}

var errReadOnly = errors.New("memstore: write in View")

func (t *memTx) w() error {
	if t.readOnly {
		return errReadOnly
	}
	return nil
}

func (t *memTx) InsertPlan(p domain.Plan) (domain.Plan, error) {
	if err := t.w(); err != nil {
		return p, err
	}
	if err := p.Validate(); err != nil || p.ID != 0 {
		return p, errors.Join(errors.New("memstore: invalid plan"), err)
	}
	for _, q := range t.s.plans {
		if q.Slug == p.Slug {
			return p, coord.ErrExists
		}
	}
	t.s.nextIDs[0]++
	p.ID = t.s.nextIDs[0]
	t.s.plans = append(t.s.plans, p)
	return p, nil
}

func (t *memTx) PlanBySlug(s domain.Slug) (domain.Plan, error) {
	for _, p := range t.s.plans {
		if p.Slug == s {
			return p, nil
		}
	}
	return domain.Plan{}, coord.ErrNotFound
}

func (t *memTx) PlanByID(id int64) (domain.Plan, error) {
	for _, p := range t.s.plans {
		if p.ID == id {
			return p, nil
		}
	}
	return domain.Plan{}, coord.ErrNotFound
}

func (t *memTx) Plans() ([]domain.Plan, error) {
	return append([]domain.Plan{}, t.s.plans...), nil
}

func (t *memTx) InsertChunk(c domain.Chunk) (domain.Chunk, error) {
	if err := t.w(); err != nil {
		return c, err
	}
	if err := c.Validate(); err != nil || c.ID != 0 {
		return c, errors.Join(errors.New("memstore: invalid chunk"), err)
	}
	if _, err := t.PlanByID(c.PlanID); err != nil {
		return c, errors.New("memstore: foreign key: plan")
	}
	for _, d := range t.s.chunks {
		if d.PlanID == c.PlanID && d.Slug == c.Slug {
			return c, coord.ErrExists
		}
	}
	t.s.nextIDs[1]++
	c.ID = t.s.nextIDs[1]
	t.s.chunks = append(t.s.chunks, c)
	return c, nil
}

func (t *memTx) ChunkBySlug(plan int64, s domain.Slug) (domain.Chunk, error) {
	for _, c := range t.s.chunks {
		if c.PlanID == plan && c.Slug == s {
			return c, nil
		}
	}
	return domain.Chunk{}, coord.ErrNotFound
}

func (t *memTx) chunk(id int64) (int, bool) {
	for i, c := range t.s.chunks {
		if c.ID == id {
			return i, true
		}
	}
	return 0, false
}

func (t *memTx) Chunks(plan int64) ([]domain.Chunk, error) {
	out := []domain.Chunk{}
	for _, c := range t.s.chunks {
		if c.PlanID == plan {
			out = append(out, c)
		}
	}
	return out, nil
}

func (t *memTx) UpdateChunk(c domain.Chunk) error {
	if err := t.w(); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	i, ok := t.chunk(c.ID)
	if !ok {
		return coord.ErrNotFound
	}
	cur := &t.s.chunks[i]
	cur.Status, cur.BlockedOn, cur.UpdatedAt = c.Status, c.BlockedOn, c.UpdatedAt
	return nil
}

func (t *memTx) InsertDep(a, b int64) error {
	if err := t.w(); err != nil {
		return err
	}
	if _, ok := t.chunk(a); !ok || a == b {
		return errors.New("memstore: invalid dependency")
	}
	if _, ok := t.chunk(b); !ok {
		return errors.New("memstore: invalid dependency")
	}
	for _, d := range t.s.deps {
		if d == [2]int64{a, b} {
			return coord.ErrExists
		}
	}
	t.s.deps = append(t.s.deps, [2]int64{a, b})
	return nil
}

func (t *memTx) Deps(plan int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	for _, d := range t.s.deps {
		if i, ok := t.chunk(d[0]); ok && t.s.chunks[i].PlanID == plan {
			out[d[0]] = append(out[d[0]], d[1])
		}
	}
	for k := range out {
		sort.Slice(out[k], func(i, j int) bool { return out[k][i] < out[k][j] })
	}
	return out, nil
}

func (t *memTx) UnreleasedLease(chunk int64) (domain.Lease, bool, error) {
	for _, l := range t.s.leases {
		if l.ChunkID == chunk && l.Unreleased() {
			return copyLease(l), true, nil
		}
	}
	return domain.Lease{}, false, nil
}

func (t *memTx) Leases(plan int64, includeReleased bool) ([]domain.Lease, error) {
	out := []domain.Lease{}
	for _, l := range t.s.leases {
		i, ok := t.chunk(l.ChunkID)
		if ok && t.s.chunks[i].PlanID == plan && (includeReleased || l.Unreleased()) {
			out = append(out, copyLease(l))
		}
	}
	return out, nil
}

func (t *memTx) InsertLease(l domain.Lease) (domain.Lease, error) {
	if err := t.w(); err != nil {
		return l, err
	}
	if err := l.Validate(); err != nil || l.ID != 0 || !l.Unreleased() {
		return l, errors.Join(errors.New("memstore: invalid lease"), err)
	}
	if _, ok := t.chunk(l.ChunkID); !ok {
		return l, errors.New("memstore: foreign key: chunk")
	}
	if _, ok, _ := t.UnreleasedLease(l.ChunkID); ok {
		return l, coord.ErrExists
	}
	t.s.nextIDs[2]++
	l.ID = t.s.nextIDs[2]
	t.s.leases = append(t.s.leases, copyLease(l))
	return l, nil
}

func (t *memTx) UpdateLease(l domain.Lease) error {
	if err := t.w(); err != nil {
		return err
	}
	if err := l.Validate(); err != nil {
		return err
	}
	for i, cur := range t.s.leases {
		if cur.ID != l.ID {
			continue
		}
		if !cur.Unreleased() || cur.ChunkID != l.ChunkID || cur.Holder != l.Holder || !cur.AcquiredAt.Equal(l.AcquiredAt) {
			return errors.New("memstore: lease update not allowed")
		}
		t.s.leases[i] = copyLease(l)
		return nil
	}
	return coord.ErrNotFound
}

func (t *memTx) AppendEvent(e domain.Event) (domain.Event, error) {
	if err := t.w(); err != nil {
		return e, err
	}
	if err := e.Validate(); err != nil || e.ID != 0 {
		return e, errors.Join(errors.New("memstore: invalid event"), err)
	}
	if t.store.FailAppend != nil {
		if err := t.store.FailAppend(e); err != nil {
			return e, err
		}
	}
	if _, err := t.PlanByID(e.PlanID); err != nil {
		return e, errors.New("memstore: foreign key: plan")
	}
	if e.ChunkID != nil {
		if _, ok := t.chunk(*e.ChunkID); !ok {
			return e, errors.New("memstore: foreign key: chunk")
		}
	}
	t.s.nextIDs[3]++
	e.ID = t.s.nextIDs[3]
	e.TS = e.TS.UTC().Truncate(time.Nanosecond)
	t.s.events = append(t.s.events, copyEvent(e))
	return copyEvent(e), nil
}

func (t *memTx) Events(f coord.EventFilter) ([]domain.Event, error) {
	out := []domain.Event{}
	for _, e := range t.s.events {
		if f.PlanID != 0 && e.PlanID != f.PlanID ||
			f.ChunkID != 0 && (e.ChunkID == nil || *e.ChunkID != f.ChunkID) ||
			f.Actor != "" && e.Actor.String() != f.Actor ||
			f.Type != "" && e.Type != f.Type ||
			!f.Since.IsZero() && e.TS.Before(f.Since) ||
			e.ID <= f.AfterID {
			continue
		}
		out = append(out, copyEvent(e))
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[len(out)-f.Limit:]
	}
	return out, nil
}
