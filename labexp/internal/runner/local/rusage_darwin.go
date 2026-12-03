//go:build darwin

package local

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// macOS getrusage(2) reports ru_maxrss directly in bytes.
func normalizeMaxRSS(maxrss int64) int64 {
	if maxrss <= 0 {
		return 0
	}
	return maxrss
}

type procSampleResult struct {
	peakRSSBytes atomic.Int64
	oomKilled    atomic.Bool
}

// sampleProcessResources is a no-op on macOS where /proc is unavailable;
// PeakRSSBytes is populated from getrusage(2) upon process exit.
func sampleProcessResources(_ int, _ time.Duration, done <-chan struct{}, _ *procSampleResult) {
	<-done
}

func wrapWithSystemd(_ func(string) (string, error), argv []string, _, _ int) ([]string, bool, error) {
	return argv, false, fmt.Errorf("%w: systemd-run is only supported on Linux", runner.ErrSystemdUnavailable)
}
