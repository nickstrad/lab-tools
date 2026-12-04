package domain

import "strings"

// NoteState is the triage state of a fingerprint.
type NoteState string

// Fingerprint note states.
const (
	NoteOpen     NoteState = "open"
	NoteTriaging NoteState = "triaging"
	NoteFixedIn  NoteState = "fixed-in" // ref names the commit or PR that fixed it
	NoteWontfix  NoteState = "wontfix"
	NoteDupOf    NoteState = "dup-of" // ref names the fingerprint it duplicates
)

// Valid reports whether s is a known NoteState.
func (s NoteState) Valid() bool {
	switch s {
	case NoteOpen, NoteTriaging, NoteFixedIn, NoteWontfix, NoteDupOf:
		return true
	}
	return false
}

// NeedsRef reports whether the state is meaningless without a ref.
func (s NoteState) NeedsRef() bool { return s == NoteFixedIn || s == NoteDupOf }

// FingerprintNote is a human or agent triage annotation on one fingerprint of
// one experiment. It never changes how runs are recorded or scheduled.
type FingerprintNote struct {
	ExperimentID int64     `json:"experiment_id"`
	Fingerprint  string    `json:"fingerprint"`
	State        NoteState `json:"state"`
	Ref          string    `json:"ref,omitempty"`
	Note         string    `json:"note,omitempty"`
	UpdatedAt    string    `json:"updated_at"`
	Actor        string    `json:"actor"`
}

// Validate checks FingerprintNote invariants.
func (n FingerprintNote) Validate() error {
	if n.ExperimentID <= 0 {
		return invalid("fingerprint_note.experiment_id must be > 0")
	}
	if strings.TrimSpace(n.Fingerprint) == "" {
		return invalid("fingerprint_note.fingerprint is required")
	}
	if _, err := CleanLine("fingerprint_note.fingerprint", n.Fingerprint, MaxLineLen); err != nil {
		return err
	}
	if !n.State.Valid() {
		return invalid("fingerprint_note.state %q must be open, triaging, fixed-in, wontfix or dup-of", n.State)
	}
	if n.State.NeedsRef() && strings.TrimSpace(n.Ref) == "" {
		return invalid("fingerprint_note.ref is required for state %q", n.State)
	}
	if _, err := CleanLine("fingerprint_note.ref", n.Ref, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanText("fingerprint_note.note", n.Note, MaxTextLen); err != nil {
		return err
	}
	return nil
}
