package domain

import "fmt"

// Rotation order policies (daemon flag --rotation-order).
const (
	RotationOrderRoundRobin = "round-robin"
	RotationOrderShuffle    = "shuffle"
)

// ParseRotationOrder validates a rotation order policy name.
func ParseRotationOrder(s string) (string, error) {
	switch s {
	case "", RotationOrderRoundRobin:
		return RotationOrderRoundRobin, nil
	case RotationOrderShuffle:
		return RotationOrderShuffle, nil
	}
	return "", invalid("rotation order %q must be %q or %q", s, RotationOrderRoundRobin, RotationOrderShuffle)
}

// RotationState is the persisted position of the cycle scheduler. It is
// written in the same transaction as every turn it issues, so a daemon
// restart resumes mid-cycle exactly where it stopped.
//
// Invariants (Validate): Cycle >= 1; Order has no duplicates; Weights has an
// entry in [1, MaxRotationWeight] for every Order entry; Issued[id] is in
// [0, Weights[id]]; Position equals the sum of Issued over the cycle.
type RotationState struct {
	// Cycle is the current cycle number, starting at 1 and never decreasing.
	Cycle int64 `json:"cycle"`
	// Mode is the order policy the current cycle's order was drawn with.
	Mode string `json:"mode"`
	// PolicySeed is the --rotation-seed in force (0 for round-robin).
	PolicySeed int64 `json:"policy_seed"`
	// CycleSeed is H(PolicySeed, Cycle), the PRNG seed of the shuffle (0 for round-robin).
	CycleSeed int64 `json:"cycle_seed"`
	// Order lists the experiment ids of the cycle's members in turn order.
	// Members that join mid-cycle are appended.
	Order []int64 `json:"order"`
	// Weights is the turns-per-cycle owed to each Order entry, snapshotted
	// when the member entered the cycle.
	Weights map[int64]int `json:"weights"`
	// Issued counts the turns already enqueued for each member this cycle.
	Issued map[int64]int `json:"issued"`
	// Position is the number of turns issued so far this cycle.
	Position int `json:"position"`
}

// Validate checks RotationState invariants.
func (s RotationState) Validate() error {
	if s.Cycle < 1 {
		return invalid("rotation.cycle must be >= 1, got %d", s.Cycle)
	}
	if _, err := ParseRotationOrder(s.Mode); err != nil {
		return err
	}
	seen := make(map[int64]bool, len(s.Order))
	total := 0
	for _, id := range s.Order {
		if id <= 0 || seen[id] {
			return invalid("rotation.order has invalid or duplicate experiment id %d", id)
		}
		seen[id] = true
		w := s.Weights[id]
		if w < 1 || w > MaxRotationWeight {
			return invalid("rotation weight for experiment %d is %d, want [1, %d]", id, w, MaxRotationWeight)
		}
		n := s.Issued[id]
		if n < 0 || n > w {
			return invalid("rotation issued for experiment %d is %d, want [0, %d]", id, n, w)
		}
		total += n
	}
	if total != s.Position {
		return invalid("rotation.position %d != sum of issued turns %d", s.Position, total)
	}
	return nil
}

// Clone returns a deep copy.
func (s RotationState) Clone() RotationState {
	out := s
	out.Order = append([]int64(nil), s.Order...)
	out.Weights = make(map[int64]int, len(s.Weights))
	for k, v := range s.Weights {
		out.Weights[k] = v
	}
	out.Issued = make(map[int64]int, len(s.Issued))
	for k, v := range s.Issued {
		out.Issued[k] = v
	}
	return out
}

func (s RotationState) String() string {
	return fmt.Sprintf("cycle %d (%s) position %d", s.Cycle, s.Mode, s.Position)
}
