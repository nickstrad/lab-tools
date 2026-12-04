package domain

import (
	"time"
)

// QuarantineState is an experiment's position in the quarantine lifecycle.
// It is stored separately from Experiment.Enabled: Enabled means "the operator
// switched it on" and is never changed by the quarantine machinery, so
// re-applying a manifest cannot clear a quarantine.
type QuarantineState string

const (
	// QuarantineNone: the item runs normally.
	QuarantineNone QuarantineState = "none"
	// QuarantineQuarantined: no new queue items are created for the item.
	QuarantineQuarantined QuarantineState = "quarantined"
	// QuarantineProbation: the item is allowed exactly one turn; the next
	// terminal, non-canceled run decides the outcome (see ProbationVerdict).
	QuarantineProbation QuarantineState = "probation"
)

// Valid reports whether s is a known state. The zero value is not valid; use
// Normalized to treat it as QuarantineNone.
func (s QuarantineState) Valid() bool {
	switch s {
	case QuarantineNone, QuarantineQuarantined, QuarantineProbation:
		return true
	}
	return false
}

// Normalized maps the zero value to QuarantineNone.
func (s QuarantineState) Normalized() QuarantineState {
	if s == "" {
		return QuarantineNone
	}
	return s
}

// QuarantineReason says why an item was quarantined.
type QuarantineReason string

const (
	QuarantineReasonFingerprint QuarantineReason = "fingerprint"
	QuarantineReasonInfra       QuarantineReason = "infra"
	QuarantineReasonTimeout     QuarantineReason = "timeout"
	QuarantineReasonManual      QuarantineReason = "manual"
)

// Valid reports whether r is a known reason.
func (r QuarantineReason) Valid() bool {
	switch r {
	case QuarantineReasonFingerprint, QuarantineReasonInfra, QuarantineReasonTimeout, QuarantineReasonManual:
		return true
	}
	return false
}

// Quarantine timing policy.
const (
	// QuarantineStreakLength (K) is how many consecutive same-kind terminal
	// runs quarantine an item.
	QuarantineStreakLength = 3
	// QuarantineBaseCooloff is the cool-off after the first quarantine.
	QuarantineBaseCooloff = 6 * time.Hour
	// QuarantineMaxCooloff caps the doubling cool-off.
	QuarantineMaxCooloff = 48 * time.Hour
)

// Quarantine is the persisted quarantine record of one experiment.
type Quarantine struct {
	State       QuarantineState  `json:"state"`
	Reason      QuarantineReason `json:"reason,omitempty"`
	Fingerprint string           `json:"fingerprint,omitempty"`
	// Note is free text, set for manual quarantines.
	Note string `json:"note,omitempty"`
	// QuarantinedAt is when the current (re-)quarantine started.
	QuarantinedAt *time.Time `json:"quarantined_at,omitempty"`
	// SinceRunID is the newest run of the streak that caused the quarantine.
	SinceRunID int64 `json:"since_run_id,omitempty"`
	// FloorRunID is the evaluation boundary: only runs with id > FloorRunID
	// count toward the streak or the probation verdict ("since the last
	// transition").
	FloorRunID int64 `json:"floor_run_id,omitempty"`
	// ProbationDueAt is when the cool-off elapses (nil for manual).
	ProbationDueAt *time.Time `json:"probation_due_at,omitempty"`
	// Count is the number of consecutive quarantines of the same failure
	// (1 after the first trip). It resets on release, pass or a different
	// failure.
	Count int `json:"count"`
	// Commit is the code commit of the run that tripped the quarantine.
	Commit string `json:"commit,omitempty"`
}

// Active reports whether the item is in any non-none state.
func (q Quarantine) Active() bool {
	s := q.State.Normalized()
	return s == QuarantineQuarantined || s == QuarantineProbation
}

// Validate checks Quarantine invariants.
func (q Quarantine) Validate() error {
	switch s := q.State.Normalized(); s {
	case QuarantineNone:
		return nil
	case QuarantineQuarantined, QuarantineProbation:
		if !q.Reason.Valid() {
			return invalid("quarantine.reason %q is not valid in state %s", q.Reason, s)
		}
		if q.Reason == QuarantineReasonFingerprint && q.Fingerprint == "" {
			return invalid("quarantine.fingerprint is required for reason fingerprint")
		}
		if q.Count < 1 {
			return invalid("quarantine.count must be >= 1 in state %s", s)
		}
		if q.FloorRunID < 0 || q.SinceRunID < 0 {
			return invalid("quarantine run ids must be >= 0")
		}
		return nil
	default:
		return invalid("quarantine.state %q is not valid", q.State)
	}
}

// QuarantineCooloff returns the cool-off after the count-th consecutive
// quarantine: 6h, 12h, 24h, then capped at 48h.
func QuarantineCooloff(count int) time.Duration {
	d := QuarantineBaseCooloff
	for i := 1; i < count && d < QuarantineMaxCooloff; i++ {
		d *= 2
	}
	return min(d, QuarantineMaxCooloff)
}

// QuarantineVerdict is the result of EvaluateQuarantineTrip.
type QuarantineVerdict struct {
	Reason      QuarantineReason
	Fingerprint string // set for QuarantineReasonFingerprint
	NewestRunID int64
	RunIDs      []int64 // the K runs that form the streak, newest first
}

// runKind classifies a terminal run for streak purposes.
// ok is false when the run does not extend any streak (passed, or failed
// without a fingerprint).
func runKind(r Run) (reason QuarantineReason, fingerprint string, ok bool) {
	switch r.Status {
	case RunFailed:
		if r.FailureFingerprint == "" {
			return "", "", false
		}
		return QuarantineReasonFingerprint, r.FailureFingerprint, true
	case RunInfraError:
		return QuarantineReasonInfra, "", true
	case RunIncomplete:
		return QuarantineReasonTimeout, "", true
	}
	return "", "", false
}

// EvaluateQuarantineTrip is the pure quarantine trip rule. runs must be one
// item's runs ordered newest first, already restricted to the runs since the
// item's last transition. It looks at the last k terminal runs and trips when
//
//   - all are failed with the same non-empty fingerprint (reason fingerprint),
//   - all are infra_error, whatever their fingerprints (reason infra), or
//   - all are incomplete (reason timeout).
//
// Runs that are not terminal (still running) and canceled runs are skipped:
// they neither count nor break a streak. A passed run, a failed run without a
// fingerprint, or a change of kind inside the window breaks it.
func EvaluateQuarantineTrip(runs []Run, k int) (QuarantineVerdict, bool) {
	if k <= 0 {
		return QuarantineVerdict{}, false
	}
	var v QuarantineVerdict
	for _, r := range runs {
		if !r.Status.Terminal() || r.Status == RunCanceled {
			continue
		}
		reason, fp, ok := runKind(r)
		if !ok {
			return QuarantineVerdict{}, false
		}
		if len(v.RunIDs) == 0 {
			v.Reason, v.Fingerprint, v.NewestRunID = reason, fp, r.ID
		} else if reason != v.Reason || fp != v.Fingerprint {
			return QuarantineVerdict{}, false
		}
		v.RunIDs = append(v.RunIDs, r.ID)
		if len(v.RunIDs) == k {
			Assert(v.Reason.Valid() && len(v.RunIDs) == k, "quarantine verdict postcondition")
			return v, true
		}
	}
	return QuarantineVerdict{}, false
}

// ProbationOutcome is the decision for a probation run.
type ProbationOutcome string

const (
	// ProbationPending: the run is not a verdict (not terminal, or canceled).
	ProbationPending ProbationOutcome = "pending"
	// ProbationPassed: the item returns to rotation.
	ProbationPassed ProbationOutcome = "passed"
	// ProbationRequarantine: the same failure came back.
	ProbationRequarantine ProbationOutcome = "requarantine"
	// ProbationFreshStreak: a different failure; the item returns to rotation
	// and the run counts as the first run of a new streak.
	ProbationFreshStreak ProbationOutcome = "fresh_streak"
)

// ProbationVerdict decides what one probation run means for an item that was
// quarantined with (reason, fingerprint).
func ProbationVerdict(reason QuarantineReason, fingerprint string, r Run) ProbationOutcome {
	if !r.Status.Terminal() || r.Status == RunCanceled {
		return ProbationPending
	}
	if r.Status == RunPassed {
		return ProbationPassed
	}
	rr, fp, ok := runKind(r)
	if ok && rr == reason && fp == fingerprint {
		return ProbationRequarantine
	}
	return ProbationFreshStreak
}
