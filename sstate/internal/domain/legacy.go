package domain

import "time"

// LegacyPlan is a parsed pre-sstate coordination folder
// (chunks/<id>.md, claims/<id>, log.md). internal/legacy builds it; the
// coord service imports it.
type LegacyPlan struct {
	Slug        Slug
	Description string // log.md preamble, if any
	Chunks      []LegacyChunk
	Notes       []LegacyNote
	Warnings    []string
}

// LegacyChunk is one chunks/<id>.md file. Fields keep the legacy values
// verbatim (after unquoting); "-" means unset in the legacy format.
type LegacyChunk struct {
	Slug      Slug
	Title     string
	Side      string
	Owner     string // front matter owner, or the claim marker's first word
	Agent     string
	State     string // legacy state verbatim
	Status    Status // mapped status
	DependsOn []Slug
	Heartbeat string
	Branch    string
	Worktree  string
	Output    string
	BlockedOn string
	Claim     string // claims/<id> content, if present
	Body      string // text after the front matter
}

// LegacyNote is one log.md entry.
type LegacyNote struct {
	Actor    Actor  // from the heading; zero if it could not be parsed
	RawActor string // heading text the actor was derived from
	TS       string // original timestamp text
	Time     *time.Time
	Heading  string
	Body     string
}

// MapLegacyState maps a legacy chunk state to a Status: unclaimed→todo, the
// rest 1:1. ok is false for unknown states.
func MapLegacyState(s string) (Status, bool) {
	if s == "unclaimed" {
		return StatusTodo, true
	}
	st, err := ParseStatus(s)
	if err != nil || st == StatusTodo {
		return StatusTodo, st == StatusTodo
	}
	return st, true
}

// LegacyUnset reports whether a legacy field value means "no value".
func LegacyUnset(s string) bool { return s == "" || s == "-" }
