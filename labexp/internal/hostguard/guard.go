// Package hostguard implements a lightweight host pressure guardrail that
// prevents labexp from launching new runs when host CPU load, available RAM,
// or free disk headroom falls below conservative safety thresholds.
package hostguard

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Default conservative host headroom limits for nickstradlab.
const (
	DefaultMinFreeMemMB  int64   = 2560 // 2.5 GiB available RAM
	DefaultMinFreeDiskGB int64   = 20   // 20 GiB free disk
	DefaultMaxLoad1m     float64 = 8.0  // 1-minute load average cap
)

// Sentinel errors returned by hostguard constructors and checks.
var (
	ErrInvalidLimits       = errors.New("invalid hostguard limits")
	ErrInvalidReading      = errors.New("invalid hostguard reading")
	ErrUnsupportedPlatform = errors.New("unsupported hostguard platform")
)

// Limits defines the host headroom thresholds required to admit a new run.
type Limits struct {
	MinFreeMemMB  int64   `json:"min_free_mem_mb"`
	MinFreeDiskGB int64   `json:"min_free_disk_gb"`
	MaxLoad1m     float64 `json:"max_load_1m"`
}

// DefaultLimits returns the conservative default host pressure limits.
func DefaultLimits() Limits {
	return Limits{
		MinFreeMemMB:  DefaultMinFreeMemMB,
		MinFreeDiskGB: DefaultMinFreeDiskGB,
		MaxLoad1m:     DefaultMaxLoad1m,
	}
}

// Validate verifies that all threshold values are finite and non-negative.
func (l Limits) Validate() error {
	if l.MinFreeMemMB < 0 {
		return fmt.Errorf("%w: min_free_mem_mb must be >= 0, got %d", ErrInvalidLimits, l.MinFreeMemMB)
	}
	if l.MinFreeDiskGB < 0 {
		return fmt.Errorf("%w: min_free_disk_gb must be >= 0, got %d", ErrInvalidLimits, l.MinFreeDiskGB)
	}
	if l.MaxLoad1m < 0 || math.IsNaN(l.MaxLoad1m) || math.IsInf(l.MaxLoad1m, 0) {
		return fmt.Errorf("%w: max_load_1m must be finite and >= 0, got %v", ErrInvalidLimits, l.MaxLoad1m)
	}
	return nil
}

// Reading is a point-in-time snapshot of host CPU load, memory, and disk headroom.
type Reading struct {
	Load1m     float64   `json:"load_1m"`
	MemAvailMB int64     `json:"mem_avail_mb"`
	DiskFreeGB int64     `json:"disk_free_gb"`
	SampledAt  time.Time `json:"sampled_at"`
}

// Validate checks that a Reading contains finite, non-negative measurements.
func (r Reading) Validate() error {
	if r.Load1m < 0 || math.IsNaN(r.Load1m) || math.IsInf(r.Load1m, 0) {
		return fmt.Errorf("%w: load_1m must be finite and >= 0, got %v", ErrInvalidReading, r.Load1m)
	}
	if r.MemAvailMB < 0 {
		return fmt.Errorf("%w: mem_avail_mb must be >= 0, got %d", ErrInvalidReading, r.MemAvailMB)
	}
	if r.DiskFreeGB < 0 {
		return fmt.Errorf("%w: disk_free_gb must be >= 0, got %d", ErrInvalidReading, r.DiskFreeGB)
	}
	return nil
}

// Decision is the immutable result of evaluating a host Reading against Limits.
type Decision struct {
	Allowed bool     `json:"allowed"`
	Reasons []string `json:"reasons,omitempty"`
	Reading Reading  `json:"reading"`
}

// Clone returns a copy of d with a fresh Reasons slice.
func (d Decision) Clone() Decision {
	out := d
	if d.Reasons != nil {
		out.Reasons = make([]string, len(d.Reasons))
		copy(out.Reasons, d.Reasons)
	}
	return out
}

// Evaluate purely evaluates a Reading against Limits without I/O.
//
// Admission requires:
//   - Load1m <= limits.MaxLoad1m
//   - MemAvailMB >= limits.MinFreeMemMB
//   - DiskFreeGB >= limits.MinFreeDiskGB
//
// Invalid or non-finite measurements fail closed (Allowed=false).
func Evaluate(r Reading, limits Limits) Decision {
	var reasons []string

	if math.IsNaN(limits.MaxLoad1m) || math.IsInf(limits.MaxLoad1m, 0) || limits.MaxLoad1m < 0 {
		reasons = append(reasons, "invalid max_load_1m limit")
	}
	if limits.MinFreeMemMB < 0 {
		reasons = append(reasons, "invalid min_free_mem_mb limit")
	}
	if limits.MinFreeDiskGB < 0 {
		reasons = append(reasons, "invalid min_free_disk_gb limit")
	}

	if math.IsNaN(r.Load1m) || math.IsInf(r.Load1m, 0) || r.Load1m < 0 {
		reasons = append(reasons, fmt.Sprintf("invalid load_1m reading %v", r.Load1m))
	} else if r.Load1m > limits.MaxLoad1m {
		reasons = append(reasons, fmt.Sprintf("load_1m %.2f exceeds max %.2f", r.Load1m, limits.MaxLoad1m))
	}

	if r.MemAvailMB < 0 {
		reasons = append(reasons, fmt.Sprintf("invalid mem_avail_mb reading %d", r.MemAvailMB))
	} else if r.MemAvailMB < limits.MinFreeMemMB {
		reasons = append(reasons, fmt.Sprintf("mem_avail_mb %d below min %d", r.MemAvailMB, limits.MinFreeMemMB))
	}

	if r.DiskFreeGB < 0 {
		reasons = append(reasons, fmt.Sprintf("invalid disk_free_gb reading %d", r.DiskFreeGB))
	} else if r.DiskFreeGB < limits.MinFreeDiskGB {
		reasons = append(reasons, fmt.Sprintf("disk_free_gb %d below min %d", r.DiskFreeGB, limits.MinFreeDiskGB))
	}

	dec := Decision{
		Allowed: len(reasons) == 0,
		Reasons: reasons,
		Reading: r,
	}
	domain.Assert(dec.Allowed == (len(dec.Reasons) == 0), "Decision.Allowed must match empty Reasons")
	return dec
}

// Reader samples current host pressure readings.
type Reader interface {
	Read(ctx context.Context) (Reading, error)
}

// Guard checks host pressure readings against configured Limits.
type Guard struct {
	limits Limits
	reader Reader
}

// New constructs a Guard with the given Limits and injectable Reader.
func New(limits Limits, reader Reader) (*Guard, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if reader == nil {
		return nil, fmt.Errorf("%w: reader is required", ErrInvalidLimits)
	}
	return &Guard{
		limits: limits,
		reader: reader,
	}, nil
}

// NewSystemGuard constructs a Guard backed by the OS-default system reader
// monitoring diskPath (defaults to "/" when empty).
func NewSystemGuard(limits Limits, diskPath string) (*Guard, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	r, err := NewSystemReader(diskPath)
	if err != nil {
		return nil, err
	}
	return New(limits, r)
}

// Limits returns a copy of the configured Limits.
func (g *Guard) Limits() Limits {
	return g.limits
}

// Check samples the host via Reader and evaluates whether a new run may start.
func (g *Guard) Check(ctx context.Context) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	r, err := g.reader.Read(ctx)
	if err != nil {
		return Decision{}, fmt.Errorf("read host pressure: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Decision{
			Allowed: false,
			Reasons: []string{err.Error()},
			Reading: r,
		}, err
	}
	return Evaluate(r, g.limits), nil
}
