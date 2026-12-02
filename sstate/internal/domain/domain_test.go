package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/quick"
	"time"
	"unicode/utf8"
)

func TestActorAndSlugValidation(t *testing.T) {
	for _, ok := range []string{"opus", "astra", "sonnet-2", "a", "codex@box:1/sub_agent.x", strings.Repeat("a", MaxActorLen)} {
		if _, err := NewActor(ok); err != nil {
			t.Errorf("actor %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " opus", "Opus", "-opus", "op us", "opus\n", "ópus", strings.Repeat("a", MaxActorLen+1), "a;rm", "a\x00"} {
		if _, err := NewActor(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("actor %q accepted", bad)
		}
	}
	for _, ok := range []string{"home-lab-platform", "c03-otel-collector", "c0", "v1.2_x"} {
		if _, err := NewSlug(ok); err != nil {
			t.Errorf("slug %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Home", "-x", "a/b", "a b", "../x", strings.Repeat("s", MaxSlugLen+1), "a@b"} {
		if _, err := NewSlug(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("slug %q accepted", bad)
		}
	}
}

func TestActorSlugProperties(t *testing.T) {
	if err := quick.Check(func(s string) bool {
		a, err := NewActor(s)
		if err != nil {
			return a.IsZero()
		}
		a.AssertValid()
		again, err2 := NewActor(a.String())
		return err2 == nil && again == a && a.String() == s && strings.ToLower(s) == s && !strings.ContainsAny(s, " \t\n")
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := quick.Check(func(s string) bool {
		v, err := NewSlug(s)
		if err != nil {
			return v.IsZero()
		}
		return v.String() == s && !strings.Contains(s, "/") && len(s) <= MaxSlugLen
	}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCleanText(t *testing.T) {
	if v, err := CleanText("x", "  hi\n", 10); err != nil || v != "hi" {
		t.Fatal(v, err)
	}
	for _, bad := range []string{"\xff", "a\x00b", strings.Repeat("x", 11)} {
		if _, err := CleanText("x", bad, 10); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := CleanLine("x", "a\nb", 10); err == nil {
		t.Fatal("multi-line accepted")
	}
}

// The full transition table: every (status, action) pair is listed, so any
// change to the graph must update this test deliberately.
func TestTransitionGraph(t *testing.T) {
	const X = Status("") // rejected
	want := map[Status]map[Action]Status{
		StatusTodo:       {ActionClaim: StatusClaimed, ActionStart: X, ActionReview: X, ActionBlock: X, ActionUnblock: X, ActionComplete: X, ActionRelease: StatusTodo},
		StatusClaimed:    {ActionClaim: StatusClaimed, ActionStart: StatusInProgress, ActionReview: StatusReview, ActionBlock: StatusBlocked, ActionUnblock: X, ActionComplete: StatusDone, ActionRelease: StatusTodo},
		StatusInProgress: {ActionClaim: StatusInProgress, ActionStart: X, ActionReview: StatusReview, ActionBlock: StatusBlocked, ActionUnblock: X, ActionComplete: StatusDone, ActionRelease: StatusTodo},
		StatusBlocked:    {ActionClaim: StatusBlocked, ActionStart: X, ActionReview: X, ActionBlock: X, ActionUnblock: StatusInProgress, ActionComplete: X, ActionRelease: StatusBlocked},
		StatusReview:     {ActionClaim: StatusReview, ActionStart: StatusInProgress, ActionReview: X, ActionBlock: StatusBlocked, ActionUnblock: X, ActionComplete: StatusDone, ActionRelease: StatusReview},
		StatusDone:       {ActionClaim: X, ActionStart: X, ActionReview: X, ActionBlock: X, ActionUnblock: X, ActionComplete: X, ActionRelease: X},
	}
	if len(want) != len(Statuses) {
		t.Fatal("table incomplete")
	}
	for _, from := range Statuses {
		if len(want[from]) != len(Actions) {
			t.Fatalf("table row %s incomplete", from)
		}
		for _, a := range Actions {
			got, err := Transition(from, a)
			exp := want[from][a]
			if exp == X {
				var te *TransitionError
				if !errors.As(err, &te) || !errors.Is(err, ErrTransition) || te.From != from || te.Action != a {
					t.Errorf("%s --%s--> %s, %v; want rejection", from, a, got, err)
				}
				continue
			}
			if err != nil || got != exp {
				t.Errorf("%s --%s--> %s, %v; want %s", from, a, got, err, exp)
			}
		}
	}
	if _, err := Transition("bogus", ActionClaim); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown status accepted")
	}
	if _, err := Transition(StatusTodo, "bogus"); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown action accepted")
	}
}

// Graph properties: done is reachable from todo, done is terminal, every
// result is a valid status.
func TestTransitionReachability(t *testing.T) {
	seen := map[Status]bool{StatusTodo: true}
	frontier := []Status{StatusTodo}
	for len(frontier) > 0 {
		s := frontier[0]
		frontier = frontier[1:]
		for _, a := range Actions {
			n, err := Transition(s, a)
			if err != nil {
				continue
			}
			if !n.Valid() {
				t.Fatalf("invalid status %q", n)
			}
			if !seen[n] {
				seen[n] = true
				frontier = append(frontier, n)
			}
		}
	}
	if len(seen) != len(Statuses) {
		t.Fatalf("unreachable statuses: %v", seen)
	}
}

func lease(holder string, now time.Time, ttl time.Duration) Lease {
	return Lease{ID: 1, ChunkID: 1, Holder: MustActor(holder), AcquiredAt: now, HeartbeatAt: now, ExpiresAt: now.Add(ttl)}
}

func TestLeaseStateMachine(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	opus, astra := MustActor("opus"), MustActor("astra")
	if DecideClaim(nil, opus, now) != ClaimAcquire {
		t.Fatal("free chunk")
	}
	l := lease("opus", now, time.Minute)
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		at    time.Duration
		actor Actor
		want  ClaimOutcome
	}{
		{0, opus, ClaimRenew}, {0, astra, ClaimContention},
		{time.Minute - time.Nanosecond, astra, ClaimContention},
		{time.Minute, astra, ClaimTakeover}, // expires_at is exclusive: not live at expiry
		{time.Minute, opus, ClaimTakeover},
		{time.Hour, astra, ClaimTakeover},
	}
	for _, c := range cases {
		if got := DecideClaim(&l, c.actor, now.Add(c.at)); got != c.want {
			t.Errorf("at +%s by %s: %s, want %s", c.at, c.actor, got, c.want)
		}
	}
	if !l.Live(now) || l.Live(now.Add(time.Minute)) || !l.Expired(now.Add(time.Minute)) || l.Expired(now) {
		t.Fatal("liveness boundary")
	}
	r := l.Renew(now.Add(30*time.Second), time.Minute)
	if !r.ExpiresAt.Equal(now.Add(90*time.Second)) || r.Validate() != nil {
		t.Fatal("renew", r)
	}
	// Renew never moves heartbeat backwards (clock skew between processes).
	if back := r.Renew(now, time.Minute); back.HeartbeatAt.Before(r.HeartbeatAt) {
		t.Fatal("heartbeat moved backwards")
	}
	c := l.Close(now.Add(time.Second), ReleaseReleased)
	if c.Unreleased() || c.Live(now) || c.Validate() != nil {
		t.Fatal("closed lease", c)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("DecideClaim on a released lease must assert")
			}
		}()
		DecideClaim(&c, opus, now)
	}()
	bad := []Lease{
		{}, func() Lease { x := l; x.ExpiresAt = x.HeartbeatAt; return x }(),
		func() Lease { x := l; x.ReleaseReason = "released"; return x }(),
		func() Lease { x := l; tm := now; x.ReleasedAt = &tm; x.ReleaseReason = "stolen"; return x }(),
		func() Lease { x := l; x.Scope = "a\nb"; return x }(),
	}
	for i, b := range bad {
		if b.Validate() == nil {
			t.Errorf("bad lease %d validated", i)
		}
	}
}

func TestEntitiesValidate(t *testing.T) {
	now := time.Now().UTC()
	p := Plan{Slug: MustSlug("p"), Title: "t", CreatedAt: now}
	if p.Validate() != nil || (Plan{}).Validate() == nil {
		t.Fatal("plan validation")
	}
	side := "astra"
	c := Chunk{PlanID: 1, Slug: MustSlug("c"), Title: "t", OwnerSide: &side, Status: StatusTodo, CreatedAt: now, UpdatedAt: now}
	if c.Validate() != nil {
		t.Fatal(c.Validate())
	}
	c2 := c
	c2.Status = "nope"
	c3 := c
	c3.UpdatedAt = now.Add(-time.Second)
	if c2.Validate() == nil || c3.Validate() == nil {
		t.Fatal("bad chunk validated")
	}
	e := Event{TS: now, Actor: MustActor("a"), PlanID: 1, Type: EventNote, Payload: Payload(map[string]any{"text": "x"})}
	if e.Validate() != nil {
		t.Fatal(e.Validate())
	}
	for _, payload := range []string{"", "[]", "null", "1", "{"} {
		e2 := e
		e2.Payload = json.RawMessage(payload)
		if e2.Validate() == nil {
			t.Errorf("payload %q validated", payload)
		}
	}
	e3 := e
	e3.Type = "bogus"
	if e3.Validate() == nil {
		t.Fatal("bad type validated")
	}
	if string(Payload(nil)) != "{}" {
		t.Fatal("nil payload")
	}
}

func TestTTLAndSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"15m": 15 * time.Minute, "1s": time.Second, "168h": MaxTTL, " 2h ": 2 * time.Hour} {
		if got, err := ParseTTL(in); err != nil || got != want {
			t.Errorf("ParseTTL(%q) = %s, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-1m", "999ms", "169h", "15", "abc"} {
		if _, err := ParseTTL(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseTTL(%q) accepted", bad)
		}
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if got, err := ParseSince("2h", now); err != nil || !got.Equal(now.Add(-2*time.Hour)) {
		t.Fatal(got, err)
	}
	if got, err := ParseSince("2026-12-01T10:00:00+02:00", now); err != nil || !got.Equal(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"", "-2h", "yesterday"} {
		if _, err := ParseSince(bad, now); err == nil {
			t.Errorf("ParseSince(%q) accepted", bad)
		}
	}
}

func TestTimeFormatSortsAndRoundTrips(t *testing.T) {
	if err := quick.Check(func(a, b int64) bool {
		ta, tb := time.Unix(0, a%(1<<62)).UTC(), time.Unix(0, b%(1<<62)).UTC()
		if ta.Year() < 1 || ta.Year() > 9999 || tb.Year() < 1 || tb.Year() > 9999 {
			return true
		}
		sa, sb := FormatTime(ta), FormatTime(tb)
		pa, err := ParseTime(sa)
		return err == nil && pa.Equal(ta) && (sa < sb) == ta.Before(tb) && len(sa) == len(TimeLayout)
	}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyStateMapping(t *testing.T) {
	for in, want := range map[string]Status{"unclaimed": StatusTodo, "claimed": StatusClaimed, "in-progress": StatusInProgress,
		"blocked": StatusBlocked, "review": StatusReview, "done": StatusDone, "todo": StatusTodo} {
		if got, ok := MapLegacyState(in); !ok || got != want {
			t.Errorf("%s -> %s %v", in, got, ok)
		}
	}
	if got, ok := MapLegacyState("weird"); ok || got != StatusTodo {
		t.Fatal("unknown legacy state")
	}
}

func FuzzParsers(f *testing.F) {
	for _, s := range []string{"opus", "15m", "2h", "home-lab-platform", "Opus", "", "\xff", "2026-12-01T00:00:00Z", "-1s", "9999999h"} {
		f.Add(s)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, s string) {
		if a, err := NewActor(s); err == nil {
			a.AssertValid()
			if a.String() != s || !utf8.ValidString(s) {
				t.Fatal("actor changed or invalid")
			}
		}
		if v, err := NewSlug(s); err == nil {
			v.AssertValid()
		}
		if d, err := ParseTTL(s); err == nil && (d < MinTTL || d > MaxTTL) {
			t.Fatal("ttl out of bounds", d)
		}
		if _, err := ParseSince(s, now); err == nil {
			_ = err
		}
		if v, err := CleanText("x", s, 100); err == nil && (len(v) > 100 || !utf8.ValidString(v) || strings.ContainsRune(v, 0)) {
			t.Fatal("clean text")
		}
		_, _ = ParseStatus(s)
		_, _ = ParseEventType(s)
		_, _ = MapLegacyState(s)
	})
}

func FuzzTransition(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6})
	f.Fuzz(func(t *testing.T, data []byte) {
		s := StatusTodo
		for _, b := range data {
			a := Actions[int(b)%len(Actions)]
			n, err := Transition(s, a)
			if err != nil {
				if !errors.Is(err, ErrTransition) {
					t.Fatal(err)
				}
				continue
			}
			if !n.Valid() || s == StatusDone {
				t.Fatalf("%s --%s--> %s", s, a, n)
			}
			s = n
		}
	})
}
