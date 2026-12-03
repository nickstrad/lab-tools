// Package domain defines pure, validated value types, specs, entities, state
// transition rules, seed-range arithmetic, and resource/budget math for labexp.
// It performs no I/O and imports only the Go standard library.
//
// Validation of external input returns explicit errors wrapping ErrInvalid,
// ErrOverflow, or ErrTransition. Internal programmer contracts, preconditions,
// postconditions, and invariants are guarded by Assert / Assertf.
package domain

import "fmt"

// Assert panics if cond is false. Use Assert for programmer contracts,
// internal preconditions, postconditions, and data-structure invariants—never
// for validating untrusted external input.
func Assert(cond bool, msg string) {
	if !cond {
		panic("labexp invariant violated: " + msg)
	}
}

// Assertf panics with a formatted message if cond is false.
func Assertf(cond bool, format string, args ...any) {
	if !cond {
		panic("labexp invariant violated: " + fmt.Sprintf(format, args...))
	}
}
