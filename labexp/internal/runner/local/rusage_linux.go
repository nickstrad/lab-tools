//go:build linux

package local

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// Linux getrusage(2) reports ru_maxrss in kibibytes (KiB).
func normalizeMaxRSS(maxrss int64) int64 {
	if maxrss <= 0 {
		return 0
	}
	return maxrss * 1024
}

type procSampleResult struct {
	peakRSSBytes atomic.Int64
	oomKilled    atomic.Bool
}

func sampleProcessResources(pid int, interval time.Duration, done <-chan struct{}, out *procSampleResult) {
	if pid <= 0 {
		return
	}
	if interval <= 0 {
		interval = defaultSampleInterval
	}

	// The child's own cgroup is the only evidence of an OOM kill. A child still
	// sharing labexp's cgroup (no systemd scope) gives none: that counter also
	// counts every other process in it.
	selfDir, _ := readProcCgroupV2Dir(os.Getpid())
	var cgroupDir string
	var baselineOOM int64

	checkOOM := func() {
		if cgroupDir == "" {
			return
		}
		if count, ok := readCgroupOOMCount(cgroupDir); ok && count > baselineOOM {
			out.oomKilled.Store(true)
		}
	}
	probe := func() {
		if rss, ok := readProcVmHWM(pid); ok {
			updateAtomicMax(&out.peakRSSBytes, rss)
		}
		if cgroupDir == "" {
			if dir, ok := readProcCgroupV2Dir(pid); ok && dir != selfDir {
				cgroupDir = dir
				baselineOOM = 0 // systemd-run scopes are born with a zero counter
				if !isTransientScope(dir) {
					if count, ok := readCgroupOOMCount(dir); ok {
						baselineOOM = count
					}
				}
			}
		}
		checkOOM()
	}

	probe()

	// The cgroup counter is polled faster than /proc: systemd removes the scope
	// soon after the killed process exits, and the counter must be read first.
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	fast := time.NewTicker(cgroupPollInterval)
	defer fast.Stop()
	for {
		select {
		case <-done:
			checkOOM() // final best-effort check after exit
			return
		case <-fast.C:
			checkOOM()
		case <-ticker.C:
			probe()
		}
	}
}

// cgroupPollInterval is how often the child's memory.events is read.
const cgroupPollInterval = 10 * time.Millisecond

// isTransientScope reports whether dir is a systemd-run scope ("run-<id>.scope").
func isTransientScope(dir string) bool {
	base := filepath.Base(dir)
	return strings.HasPrefix(base, "run-") && strings.HasSuffix(base, ".scope")
}

func updateAtomicMax(dst *atomic.Int64, val int64) {
	for {
		cur := dst.Load()
		if val <= cur {
			return
		}
		if dst.CompareAndSwap(cur, val) {
			return
		}
	}
}

func readProcVmHWM(pid int) (int64, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, false
	}
	return parseProcStatusVmHWM(data)
}

func readProcCgroupV2Dir(pid int) (string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return "", false
	}
	rel, ok := parseCgroupV2Path(data)
	if !ok {
		return "", false
	}
	full := filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(rel, "/"))
	return full, true
}

func readCgroupOOMCount(cgroupDir string) (int64, bool) {
	data, err := os.ReadFile(filepath.Join(cgroupDir, "memory.events"))
	if err != nil {
		return 0, false
	}
	return parseCgroupMemoryEventsOOM(data)
}

func wrapWithSystemd(lookPath func(string) (string, error), argv []string, maxMemoryMB, estCPUMillis int) ([]string, bool, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin, err := lookPath("systemd-run")
	if err != nil || bin == "" {
		return argv, false, fmt.Errorf("%w: %v", runner.ErrSystemdUnavailable, err)
	}
	return BuildSystemdRunArgs(bin, argv, maxMemoryMB, estCPUMillis), true, nil
}
