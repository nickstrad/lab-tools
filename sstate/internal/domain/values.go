// Package domain defines the pure values, entities and rules of sstate:
// actors, slugs, chunk statuses and their transition graph, lease liveness
// and claim decisions. Constructors validate external input and return
// errors; assertions guard programmer contracts on constructed values. The
// package performs no I/O.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func assert(ok bool, msg string) {
	if !ok {
		panic("domain invariant violated: " + msg)
	}
}

// Field length bounds. They keep rows and terminal output reasonable and
// make fuzzed input cheap to reject.
const (
	MaxActorLen  = 64
	MaxSlugLen   = 64
	MaxTitleLen  = 200
	MaxSideLen   = 64
	MaxScopeLen  = 1024
	MaxReasonLen = 1000
	MaxTextLen   = 64 * 1024 // detail, description, notes
)

// ErrInvalid marks validation failures of external input.
var ErrInvalid = errors.New("invalid input")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func isLowerAlnum(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }

// Actor identifies an agent (or person) acting on the coordination data,
// e.g. "opus", "astra", "sonnet-2". Any number of distinct actors may exist.
type Actor struct{ name string }

// NewActor validates an actor name: 1–64 characters, starting with a
// lowercase letter or digit, followed by lowercase letters, digits and
// . _ - @ : / . Uppercase is rejected (not folded) so one agent cannot
// appear under two spellings.
func NewActor(s string) (Actor, error) {
	if s == "" {
		return Actor{}, invalid("actor is required (--actor or SSTATE_ACTOR)")
	}
	if len(s) > MaxActorLen {
		return Actor{}, invalid("actor longer than %d bytes", MaxActorLen)
	}
	for i, r := range s {
		ok := isLowerAlnum(r) || i > 0 && strings.ContainsRune("._-@:/", r)
		if !ok {
			return Actor{}, invalid("actor %q: use lowercase letters, digits and . _ - @ : / (starting with a letter or digit)", s)
		}
	}
	a := Actor{s}
	a.AssertValid()
	return a, nil
}

// MustActor is for tests and constants; it panics on invalid input.
func MustActor(s string) Actor {
	a, err := NewActor(s)
	assert(err == nil, "MustActor: "+s)
	return a
}

func (a Actor) AssertValid()   { assert(a.name != "" && len(a.name) <= MaxActorLen, "actor") }
func (a Actor) String() string { return a.name }
func (a Actor) IsZero() bool   { return a.name == "" }

// Slug identifies a plan or chunk: 1–64 characters of lowercase letters,
// digits, '.', '_' and '-', starting with a letter or digit
// (e.g. "home-lab-platform", "c03-otel-collector").
type Slug struct{ s string }

func NewSlug(s string) (Slug, error) {
	if s == "" {
		return Slug{}, invalid("slug is required")
	}
	if len(s) > MaxSlugLen {
		return Slug{}, invalid("slug longer than %d bytes", MaxSlugLen)
	}
	for i, r := range s {
		if !(isLowerAlnum(r) || i > 0 && strings.ContainsRune("._-", r)) {
			return Slug{}, invalid("slug %q: use lowercase letters, digits, '.', '_' and '-', starting with a letter or digit", s)
		}
	}
	return Slug{s}, nil
}

func MustSlug(s string) Slug {
	v, err := NewSlug(s)
	assert(err == nil, "MustSlug: "+s)
	return v
}

func (s Slug) AssertValid()   { assert(s.s != "" && len(s.s) <= MaxSlugLen, "slug") }
func (s Slug) String() string { return s.s }
func (s Slug) IsZero() bool   { return s.s == "" }

// CleanText validates free text (titles, details, reasons, notes): valid
// UTF-8, no NUL bytes, at most max bytes. Leading/trailing whitespace is
// trimmed.
func CleanText(field, s string, max int) (string, error) {
	if !utf8.ValidString(s) {
		return "", invalid("%s is not valid UTF-8", field)
	}
	if strings.ContainsRune(s, 0) {
		return "", invalid("%s contains a NUL byte", field)
	}
	s = strings.TrimSpace(s)
	if len(s) > max {
		return "", invalid("%s longer than %d bytes", field, max)
	}
	return s, nil
}

// CleanLine is CleanText for single-line values (titles, sides, scopes,
// reasons): it also rejects line breaks so table output stays one row.
func CleanLine(field, s string, max int) (string, error) {
	s, err := CleanText(field, s, max)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(s, "\r\n") {
		return "", invalid("%s must be a single line", field)
	}
	return s, nil
}

// Status is a chunk's work state.
type Status string

const (
	StatusTodo       Status = "todo"
	StatusClaimed    Status = "claimed"
	StatusInProgress Status = "in-progress"
	StatusBlocked    Status = "blocked"
	StatusReview     Status = "review"
	StatusDone       Status = "done"
)

// Statuses lists every status in board order.
var Statuses = []Status{StatusTodo, StatusClaimed, StatusInProgress, StatusBlocked, StatusReview, StatusDone}

func ParseStatus(s string) (Status, error) {
	for _, v := range Statuses {
		if string(v) == s {
			return v, nil
		}
	}
	return "", invalid("unknown status %q", s)
}

func (s Status) Valid() bool {
	_, err := ParseStatus(string(s))
	return err == nil
}

// Action is something an actor does to a chunk that may change its status.
type Action string

const (
	ActionClaim    Action = "claim"
	ActionStart    Action = "start"
	ActionReview   Action = "review"
	ActionBlock    Action = "block"
	ActionUnblock  Action = "unblock"
	ActionComplete Action = "complete"
	ActionRelease  Action = "release"
)

// Actions lists every action.
var Actions = []Action{ActionClaim, ActionStart, ActionReview, ActionBlock, ActionUnblock, ActionComplete, ActionRelease}

// ErrTransition marks an action not allowed from the chunk's current status.
var ErrTransition = errors.New("invalid status transition")

// TransitionError names the rejected action and status.
type TransitionError struct {
	From   Status
	Action Action
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("cannot %s a chunk in status %s", e.Action, e.From)
}
func (e *TransitionError) Unwrap() error { return ErrTransition }

// Transition is the chunk status graph. Every action except claim requires
// the actor to hold the chunk's live lease (enforced by the service).
//
//	todo        --claim-->    claimed
//	claimed     --start-->    in-progress
//	review      --start-->    in-progress   (rework)
//	claimed, in-progress            --review-->   review
//	claimed, in-progress, review    --block-->    blocked
//	blocked     --unblock-->  in-progress
//	claimed, in-progress, review    --complete--> done
//	claimed, in-progress  --release-->  todo
//	todo, blocked, review --release-->  unchanged (the state outlives the holder)
//	any non-done --claim--> unchanged when not todo (takeover keeps progress)
//	done is terminal.
func Transition(from Status, action Action) (Status, error) {
	if !from.Valid() {
		return "", invalid("unknown status %q", from)
	}
	reject := func() (Status, error) { return "", &TransitionError{from, action} }
	if from == StatusDone {
		return reject()
	}
	switch action {
	case ActionClaim:
		if from == StatusTodo {
			return StatusClaimed, nil
		}
		return from, nil
	case ActionStart:
		if from == StatusClaimed || from == StatusReview {
			return StatusInProgress, nil
		}
	case ActionReview:
		if from == StatusClaimed || from == StatusInProgress {
			return StatusReview, nil
		}
	case ActionBlock:
		if from == StatusClaimed || from == StatusInProgress || from == StatusReview {
			return StatusBlocked, nil
		}
	case ActionUnblock:
		if from == StatusBlocked {
			return StatusInProgress, nil
		}
	case ActionComplete:
		if from == StatusClaimed || from == StatusInProgress || from == StatusReview {
			return StatusDone, nil
		}
	case ActionRelease:
		if from == StatusClaimed || from == StatusInProgress {
			return StatusTodo, nil
		}
		return from, nil
	default:
		return "", invalid("unknown action %q", action)
	}
	return reject()
}

// Lease TTL bounds and default.
const (
	DefaultTTL       = 15 * time.Minute
	DefaultImportTTL = 24 * time.Hour
	MinTTL           = 1 * time.Second
	MaxTTL           = 7 * 24 * time.Hour
)

// ParseTTL parses a Go duration ("15m", "1h30m") within [MinTTL, MaxTTL].
func ParseTTL(s string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, invalid("ttl %q: use a duration such as 15m or 2h", s)
	}
	return CheckTTL(d)
}

func CheckTTL(d time.Duration) (time.Duration, error) {
	if d < MinTTL || d > MaxTTL {
		return 0, invalid("ttl %s outside %s–%s", d, MinTTL, MaxTTL)
	}
	return d, nil
}

// ParseSince accepts an RFC 3339 timestamp or a positive duration meaning
// "that long before now".
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 || d > 100*365*24*time.Hour {
		return time.Time{}, invalid("since %q: use an RFC 3339 time or a duration such as 2h", s)
	}
	return now.Add(-d).UTC(), nil
}

// TimeLayout is the storage format: UTC, fixed-width nanoseconds, so stored
// strings sort in time order.
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(TimeLayout, s)
	if err != nil {
		return time.Time{}, invalid("stored time %q", s)
	}
	return t.UTC(), nil
}
