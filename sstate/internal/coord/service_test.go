package coord_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/coordtest"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

var (
	ctx   = context.Background()
	opus  = domain.MustActor("opus")
	astra = domain.MustActor("astra")
	plan  = domain.MustSlug("p")
	c1    = domain.MustSlug("c1")
	c2    = domain.MustSlug("c2")
)

func setup(t *testing.T) (*coord.Service, *coordtest.MemStore, *coordtest.Clock) {
	t.Helper()
	store := coordtest.NewMemStore()
	clock := coordtest.NewClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	s := coord.New(store, clock)
	if _, err := s.CreatePlan(ctx, opus, plan, "Plan", "desc"); err != nil {
		t.Fatal(err)
	}
	side := "opus"
	if _, err := s.AddChunk(ctx, opus, plan, coord.ChunkSpec{Slug: c1, Title: "one", OwnerSide: &side}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddChunk(ctx, opus, plan, coord.ChunkSpec{Slug: c2, DependsOn: []domain.Slug{c1, c1}}); err != nil {
		t.Fatal(err)
	}
	return s, store, clock
}

func types(t *testing.T, s *coord.Service, chunk *domain.Slug) []domain.EventType {
	t.Helper()
	p := plan
	evs, err := s.Events(ctx, coord.EventQuery{Plan: &p, Chunk: chunk})
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.EventType
	for _, e := range evs {
		out = append(out, e.Event.Type)
	}
	return out
}

func eq(a, b []domain.EventType) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

func TestPlansAndChunks(t *testing.T) {
	s, _, _ := setup(t)
	if _, err := s.CreatePlan(ctx, astra, plan, "", ""); !errors.Is(err, coord.ErrExists) {
		t.Fatal("duplicate plan", err)
	}
	plans, err := s.Plans(ctx)
	if err != nil || len(plans) != 1 || plans[0].Title != "Plan" {
		t.Fatal(plans, err)
	}
	for _, tc := range []struct {
		spec coord.ChunkSpec
		want error
	}{
		{coord.ChunkSpec{Slug: c1}, coord.ErrExists},
		{coord.ChunkSpec{Slug: domain.MustSlug("c3"), DependsOn: []domain.Slug{domain.MustSlug("nope")}}, coord.ErrNotFound},
		{coord.ChunkSpec{Slug: domain.MustSlug("c3"), DependsOn: []domain.Slug{domain.MustSlug("c3")}}, domain.ErrInvalid},
		{coord.ChunkSpec{Slug: domain.MustSlug("c3"), Title: "a\nb"}, domain.ErrInvalid},
	} {
		if _, err := s.AddChunk(ctx, opus, plan, tc.spec); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.spec, err, tc.want)
		}
	}
	if _, err := s.AddChunk(ctx, opus, domain.MustSlug("other"), coord.ChunkSpec{Slug: c1}); !errors.Is(err, coord.ErrNotFound) {
		t.Fatal(err)
	}
	b, err := s.Board(ctx, plan)
	if err != nil || len(b.Chunks) != 2 {
		t.Fatal(b, err)
	}
	if b.Chunks[0].Chunk.Title != "one" || *b.Chunks[0].Chunk.OwnerSide != "opus" || b.Chunks[1].Chunk.Title != "c2" ||
		fmt.Sprint(b.Chunks[1].DependsOn) != "[c1]" || b.Chunks[1].Chunk.OwnerSide != nil {
		t.Fatalf("%+v", b.Chunks)
	}
	if !eq(types(t, s, nil), []domain.EventType{"plan-created", "chunk-added", "chunk-added"}) {
		t.Fatal(types(t, s, nil))
	}
}

func TestClaimLifecycle(t *testing.T) {
	s, _, clock := setup(t)
	req := coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: 10 * time.Minute, Scope: "/work/c1"}
	res, err := s.Claim(ctx, req)
	if err != nil || res.Outcome != domain.ClaimAcquire || res.Chunk.Chunk.Status != domain.StatusClaimed || res.Lease.Scope != "/work/c1" {
		t.Fatal(res, err)
	}
	// Contention: never steal a live lease; nothing is written.
	before := types(t, s, &c1)
	_, err = s.Claim(ctx, coord.ClaimRequest{Actor: astra, Plan: plan, Chunk: c1, TTL: time.Minute})
	var held *coord.LeaseHeldError
	if !errors.As(err, &held) || held.Holder != opus || !held.ExpiresAt.Equal(res.Lease.ExpiresAt) || !errors.Is(err, coord.ErrLease) {
		t.Fatal(err)
	}
	if coord.ErrorCode(err) != "lease_held" || !eq(before, types(t, s, &c1)) {
		t.Fatal("contention wrote events or wrong code")
	}
	// Re-claim by the live holder renews (idempotent), keeping the lease id.
	clock.Advance(time.Minute)
	again, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: 10 * time.Minute})
	if err != nil || again.Outcome != domain.ClaimRenew || again.Lease.ID != res.Lease.ID || !again.Lease.ExpiresAt.Equal(clock.Now().Add(10*time.Minute)) {
		t.Fatal(again, err)
	}
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: time.Minute, Scope: "/elsewhere"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("scope change on renew", err)
	}
	// Heartbeat by non-holder is refused.
	var nh *coord.NotHolderError
	if _, err := s.Heartbeat(ctx, astra, plan, c1, time.Minute); !errors.As(err, &nh) || nh.Holder != opus || nh.Expired {
		t.Fatal(err)
	}
	// Expiry: holder's heartbeat now fails with lease_expired; another actor takes over.
	clock.Advance(10 * time.Minute)
	if _, err := s.Heartbeat(ctx, opus, plan, c1, time.Minute); !errors.As(err, &nh) || !nh.Expired || coord.ErrorCode(err) != "lease_expired" {
		t.Fatal(err)
	}
	if _, err := s.Act(ctx, opus, plan, c1, domain.ActionStart, "", ""); !errors.As(err, &nh) || !nh.Expired {
		t.Fatal("expired holder acted", err)
	}
	take, err := s.Claim(ctx, coord.ClaimRequest{Actor: astra, Plan: plan, Chunk: c1, TTL: time.Minute})
	if err != nil || take.Outcome != domain.ClaimTakeover || take.Previous == nil || take.Previous.Holder != opus ||
		take.Previous.ReleaseReason != domain.ReleaseExpired || take.Lease.Holder != astra || take.Chunk.Chunk.Status != domain.StatusClaimed {
		t.Fatal(take, err)
	}
	want := []domain.EventType{"chunk-added", "lease-acquired", "status-changed", "heartbeat", "lease-expired", "lease-acquired", "lease-taken-over"}
	if got := types(t, s, &c1); !eq(got, want) {
		t.Fatalf("events %v", got)
	}
	// Old holder can no longer act; new holder can.
	if _, err := s.Release(ctx, opus, plan, c1, ""); !errors.As(err, &nh) || nh.Holder != astra {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(ctx, astra, plan, c1, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	v, err := s.Release(ctx, astra, plan, c1, "handing back")
	if err != nil || v.Chunk.Status != domain.StatusTodo || v.Lease != nil {
		t.Fatal(v, err)
	}
	// Self-takeover after own expiry records lease-expired but no lease-taken-over.
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c2, TTL: time.Second}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	if r, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c2, TTL: time.Second}); err != nil || r.Outcome != domain.ClaimTakeover {
		t.Fatal(r, err)
	}
	if got := types(t, s, &c2); !eq(got, []domain.EventType{"chunk-added", "lease-acquired", "status-changed", "lease-expired", "lease-acquired"}) {
		t.Fatal(got)
	}
	// Holder may release its own expired-but-unreleased lease.
	clock.Advance(time.Hour)
	if v, err := s.Release(ctx, opus, plan, c2, ""); err != nil || v.Lease != nil {
		t.Fatal(v, err)
	}
	if _, err := s.Release(ctx, opus, plan, c2, ""); !errors.As(err, &nh) || !nh.Holder.IsZero() {
		t.Fatal("double release", err)
	}
}

func TestStatusActions(t *testing.T) {
	s, _, _ := setup(t)
	var nh *coord.NotHolderError
	if _, err := s.Act(ctx, opus, plan, c1, domain.ActionStart, "", ""); !errors.As(err, &nh) {
		t.Fatal("act without lease", err)
	}
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		action domain.Action
		reason string
		want   domain.Status
		err    error
	}{
		{domain.ActionUnblock, "", "", domain.ErrTransition},
		{domain.ActionBlock, "", "", domain.ErrInvalid},
		{domain.ActionStart, "x", "", domain.ErrInvalid},
		{domain.ActionStart, "", domain.StatusInProgress, nil},
		{domain.ActionBlock, "sudo: Nick", domain.StatusBlocked, nil},
		{domain.ActionComplete, "", "", domain.ErrTransition},
		{domain.ActionUnblock, "", domain.StatusInProgress, nil},
		{domain.ActionReview, "", domain.StatusReview, nil},
		{domain.ActionStart, "", domain.StatusInProgress, nil},
		{domain.ActionReview, "", domain.StatusReview, nil},
		{domain.ActionComplete, "", domain.StatusDone, nil},
	}
	for i, st := range steps {
		v, err := s.Act(ctx, opus, plan, c1, st.action, st.reason, "msg")
		if st.err != nil {
			if !errors.Is(err, st.err) {
				t.Fatalf("step %d %s: %v, want %v", i, st.action, err, st.err)
			}
			continue
		}
		if err != nil || v.Chunk.Status != st.want {
			t.Fatalf("step %d %s: %v %v", i, st.action, v.Chunk.Status, err)
		}
		if st.want == domain.StatusBlocked && v.Chunk.BlockedOn != st.reason || st.want != domain.StatusBlocked && v.Chunk.BlockedOn != "" {
			t.Fatalf("blocked_on %q", v.Chunk.BlockedOn)
		}
	}
	d, err := s.ShowChunk(ctx, plan, c1, 0)
	if err != nil || d.Lease != nil || len(d.Leases) != 1 || d.Leases[0].ReleaseReason != domain.ReleaseCompleted {
		t.Fatal("complete must release the lease", d, err)
	}
	evs := types(t, s, &c1)
	if evs[len(evs)-2] != domain.EventStatusChanged || evs[len(evs)-1] != domain.EventLeaseReleased {
		t.Fatal(evs)
	}
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: astra, Plan: plan, Chunk: c1, TTL: time.Hour}); !errors.Is(err, domain.ErrTransition) {
		t.Fatal("claimed a done chunk", err)
	}
}

func TestNotesAndEventFilters(t *testing.T) {
	s, _, clock := setup(t)
	if _, err := s.Note(ctx, astra, plan, nil, "  "); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Note(ctx, astra, plan, &c2, "hello"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Hour)
	e, err := s.Note(ctx, opus, plan, nil, "later")
	if err != nil || e.Event.ID == 0 || e.Chunk != nil {
		t.Fatal(e, err)
	}
	p := plan
	for _, tc := range []struct {
		q    coord.EventQuery
		want int
	}{
		{coord.EventQuery{}, 5},
		{coord.EventQuery{Plan: &p, Actor: "astra"}, 1},
		{coord.EventQuery{Type: domain.EventNote}, 2},
		{coord.EventQuery{Plan: &p, Chunk: &c2}, 2},
		{coord.EventQuery{Since: clock.Now().Add(-time.Minute)}, 1},
		{coord.EventQuery{Limit: 2}, 2},
		{coord.EventQuery{AfterID: 4}, 1},
	} {
		evs, err := s.Events(ctx, tc.q)
		if err != nil || len(evs) != tc.want {
			t.Errorf("%+v: %d %v", tc.q, len(evs), err)
		}
	}
	last, _ := s.Events(ctx, coord.EventQuery{Limit: 2})
	if last[0].Event.ID >= last[1].Event.ID || last[1].Event.ID != 5 {
		t.Fatal("limit must keep the newest, ascending")
	}
	if _, err := s.Events(ctx, coord.EventQuery{Chunk: &c2}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestFailedTransactionLeavesNoTrace(t *testing.T) {
	s, store, _ := setup(t)
	store.FailAppend = func(e domain.Event) error {
		if e.Type == domain.EventStatusChanged {
			return errors.New("injected")
		}
		return nil
	}
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: time.Minute}); err == nil {
		t.Fatal("expected injected failure")
	}
	store.FailAppend = nil
	d, err := s.ShowChunk(ctx, plan, c1, 0)
	if err != nil || d.Lease != nil || len(d.Leases) != 0 || d.Chunk.Status != domain.StatusTodo || len(d.Events) != 1 {
		t.Fatal("partial claim persisted", d, err)
	}
}

func TestImportLegacy(t *testing.T) {
	store := coordtest.NewMemStore()
	clock := coordtest.NewClock(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	s := coord.New(store, clock)
	ts := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
	lp := domain.LegacyPlan{Slug: domain.MustSlug("hlp"), Description: "log header", Chunks: []domain.LegacyChunk{
		{Slug: domain.MustSlug("a"), Title: "A", Side: "astra", Owner: "astra", State: "in-progress", Status: domain.StatusInProgress, Worktree: "/w/a", Branch: "astra/a"},
		{Slug: domain.MustSlug("b"), Side: "-", Owner: "-", State: "unclaimed", Status: domain.StatusTodo, DependsOn: []domain.Slug{domain.MustSlug("a"), domain.MustSlug("zz"), domain.MustSlug("b")}},
		{Slug: domain.MustSlug("c"), Owner: "opus", Claim: "opus 2026-12-01T00:00:00Z", State: "unclaimed", Status: domain.StatusTodo},
		{Slug: domain.MustSlug("d"), Owner: "opus", State: "done", Status: domain.StatusDone},
		{Slug: domain.MustSlug("e"), Owner: "Bad Owner!", State: "blocked", Status: domain.StatusBlocked, BlockedOn: "-"},
	}, Notes: []domain.LegacyNote{
		{Actor: opus, TS: "2026-12-01T01:02:03Z", Time: &ts, Heading: "### ... opus — init", Body: "hello"},
		{RawActor: "???", TS: "x", Heading: "## x", Body: "anon"},
	}, Warnings: []string{"parser warning"}}
	res, err := s.ImportLegacy(ctx, astra, lp, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if res.Chunks != 5 || res.Leases != 2 || res.Notes != 2 || len(res.Warnings) != 4 {
		t.Fatalf("%+v", res)
	}
	b, _ := s.Board(ctx, lp.Slug)
	got := map[string]coord.ChunkView{}
	for _, v := range b.Chunks {
		got[v.Chunk.Slug.String()] = v
	}
	if a := got["a"]; a.Lease == nil || a.Lease.Holder != astra || a.Lease.Scope != "/w/a" || a.Chunk.Status != domain.StatusInProgress || *a.Chunk.OwnerSide != "astra" {
		t.Fatalf("a: %+v", a)
	}
	if c := got["c"]; c.Lease == nil || c.Lease.Holder != opus || c.Chunk.Status != domain.StatusClaimed {
		t.Fatalf("c: %+v", c)
	}
	if got["d"].Lease != nil || got["e"].Lease != nil || got["e"].Chunk.BlockedOn == "" || got["b"].Chunk.OwnerSide != nil || fmt.Sprint(got["b"].DependsOn) != "[a]" {
		t.Fatalf("%+v", got)
	}
	p := lp.Slug
	notes, _ := s.Events(ctx, coord.EventQuery{Plan: &p, Type: domain.EventNote})
	if len(notes) != 2 || notes[0].Event.Actor != opus || notes[1].Event.Actor != astra {
		t.Fatal(notes)
	}
	var payload map[string]any
	json.Unmarshal(notes[0].Event.Payload, &payload)
	if payload["legacy_ts"] != "2026-12-01T01:02:03Z" || payload["text"] != "hello" {
		t.Fatal(payload)
	}
	if _, err := s.ImportLegacy(ctx, astra, lp, time.Hour); !errors.Is(err, coord.ErrExists) {
		t.Fatal("second import", err)
	}
	// Each imported lease is matched by exactly one lease-acquired event.
	acq, _ := s.Events(ctx, coord.EventQuery{Plan: &p, Type: domain.EventLeaseAcquired})
	if len(acq) != 2 {
		t.Fatal(acq)
	}
}

func TestProgrammerContracts(t *testing.T) {
	s, _, _ := setup(t)
	for i, f := range []func(){
		func() { coord.New(nil, coordtest.NewClock(time.Now())) },
		func() { coord.New(coordtest.NewMemStore(), nil) },
		func() { s.Claim(ctx, coord.ClaimRequest{Plan: plan, Chunk: c1, TTL: time.Minute}) },
		func() { s.Act(ctx, opus, plan, c1, domain.ActionClaim, "", "") },
		func() { s.Board(nil, plan) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("case %d: expected assertion", i)
				}
			}()
			f()
		}()
	}
	if _, err := s.Claim(ctx, coord.ClaimRequest{Actor: opus, Plan: plan, Chunk: c1, TTL: 0}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("ttl 0 accepted")
	}
}

// Property: random op sequences across many actors and chunks agree with the
// reference model and keep every invariant (see coordtest.Harness.Check).
func TestLeasePropertiesMemStore(t *testing.T) {
	for seed := int64(1); seed <= 200; seed++ {
		h, err := coordtest.NewHarness(ctx, coordtest.NewMemStore(), 2+int(seed%7), 1+int(seed%5))
		if err != nil {
			t.Fatal(err)
		}
		r := rand.New(rand.NewSource(seed))
		if err := h.Run(ctx, coordtest.RandomOps(r, 300, len(h.Actors), len(h.Chunks))); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
}

func TestConcurrentClaimsMemStore(t *testing.T) {
	s, _, _ := setup(t)
	const n = 32
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Claim(ctx, coord.ClaimRequest{Actor: domain.MustActor(fmt.Sprintf("agent-%d", i)), Plan: plan, Chunk: c1, TTL: time.Minute})
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		var held *coord.LeaseHeldError
		switch {
		case err == nil:
			wins++
		case !errors.As(err, &held):
			t.Fatal(err)
		}
	}
	p := plan
	acq, _ := s.Events(ctx, coord.EventQuery{Plan: &p, Type: domain.EventLeaseAcquired})
	if wins != 1 || len(acq) != 1 {
		t.Fatalf("wins=%d acquired=%d", wins, len(acq))
	}
}

func FuzzLeaseOps(f *testing.F) {
	f.Add([]byte{0, 0, 0, 10, 0, 1, 0, 10, 8, 0, 0, 200, 0, 1, 0, 5, 3, 1, 0, 0})
	f.Add([]byte{0, 0, 0, 1, 5, 0, 0, 0, 4, 0, 0, 0, 7, 0, 0, 0, 6, 0, 0, 0, 3, 0, 0, 0, 0, 1, 0, 0})
	f.Add([]byte{0, 2, 1, 255, 1, 2, 1, 3, 8, 0, 0, 199, 1, 2, 1, 3, 2, 2, 1, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4*400 {
			data = data[:4*400]
		}
		h, err := coordtest.NewHarness(ctx, coordtest.NewMemStore(), 4, 3)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Run(ctx, coordtest.DecodeOps(data, 4, 3)); err != nil {
			t.Fatal(err)
		}
	})
}
