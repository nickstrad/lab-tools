package domain

import (
	"regexp"
	"strings"
)

// FailureClass says how a non-passing run ended. The empty class means the
// run has none (passed, canceled, running, or a legacy row). A fingerprint is
// only comparable within a class: the class is part of what is hashed.
//
// Run status stays unchanged by the class, except that infra/* classes are
// recorded with the infra_error status and timeout-hard with incomplete.
type FailureClass string

// Failure classes (plan section 5.2).
const (
	ClassNone        FailureClass = ""
	ClassTest        FailureClass = "test"         // assertion or test failure
	ClassPanic       FailureClass = "panic"        // Go panic in a test
	ClassCrash       FailureClass = "crash"        // runtime fatal, signal, or a SIGKILL labexp did not send
	ClassExit        FailureClass = "exit"         // test binary ended without a terminal event (os.Exit)
	ClassTimeout     FailureClass = "timeout"      // go test -timeout panic
	ClassTimeoutHard FailureClass = "timeout-hard" // labexp's own timeoutSec kill
	ClassOOM         FailureClass = "oom"          // cgroup memory.events oom_kill only
)

// InfraClassPrefix starts every infra failure class ("infra/build").
const InfraClassPrefix = "infra/"

var infraReasonRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// InfraClass returns the infra/<reason> class. reason must match
// [a-z][a-z0-9_-]{0,31}; a bad reason is a programmer error.
func InfraClass(reason string) FailureClass {
	Assertf(infraReasonRe.MatchString(reason), "invalid infra failure reason %q", reason)
	return FailureClass(InfraClassPrefix + reason)
}

// IsInfra reports whether c is an infra/<reason> class.
func (c FailureClass) IsInfra() bool {
	return strings.HasPrefix(string(c), InfraClassPrefix)
}

// Valid reports whether c is a known non-empty class.
func (c FailureClass) Valid() bool {
	switch c {
	case ClassTest, ClassPanic, ClassCrash, ClassExit, ClassTimeout, ClassTimeoutHard, ClassOOM:
		return true
	}
	if c.IsInfra() {
		return infraReasonRe.MatchString(string(c)[len(InfraClassPrefix):])
	}
	return false
}

// Validate accepts the empty class and every valid class.
func (c FailureClass) Validate() error {
	if c == ClassNone || c.Valid() {
		return nil
	}
	return invalid("unknown failure class %q", string(c))
}

// ParseFailureClass validates s as a FailureClass; "" is accepted.
func ParseFailureClass(s string) (FailureClass, error) {
	c := FailureClass(s)
	return c, c.Validate()
}

// MaxFailedSeeds bounds the failing seeds recorded for one run.
const MaxFailedSeeds = 256

// FailedSeed is one failing seed found in a run's output.
type FailedSeed struct {
	Seed      int64  `json:"seed"`
	Test      string `json:"test,omitempty"`
	ReplayCmd string `json:"replay_cmd,omitempty"` // raw harness REPLAY: command, without the marker
	Pin       string `json:"pin,omitempty"`        // raw harness PIN: command, without the marker
}

// Validate checks FailedSeed invariants.
func (f FailedSeed) Validate() error {
	if f.Seed < 0 {
		return invalid("failed_seed.seed must be >= 0")
	}
	if _, err := CleanLine("failed_seed.test", f.Test, MaxLineLen); err != nil {
		return err
	}
	if _, err := CleanLine("failed_seed.replay_cmd", f.ReplayCmd, MaxTextLen); err != nil {
		return err
	}
	if _, err := CleanLine("failed_seed.pin", f.Pin, MaxTextLen); err != nil {
		return err
	}
	return nil
}
