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

	var cgroupDir string
	var baselineOOM int64
	var haveBaseline bool

	probe := func() {
		if rss, ok := readProcVmHWM(pid); ok {
			updateAtomicMax(&out.peakRSSBytes, rss)
		}
		if cgroupDir == "" {
			if dir, ok := readProcCgroupV2Dir(pid); ok {
				cgroupDir = dir
				if count, ok := readCgroupOOMCount(cgroupDir); ok {
					baselineOOM = count
					haveBaseline = true
				}
			}
		} else if haveBaseline {
			if count, ok := readCgroupOOMCount(cgroupDir); ok && count > baselineOOM {
				out.oomKilled.Store(true)
			}
		}
	}

	probe()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			// Final best-effort cgroup check after exit.
			if cgroupDir != "" && haveBaseline {
				if count, ok := readCgroupOOMCount(cgroupDir); ok && count > baselineOOM {
					out.oomKilled.Store(true)
				}
			}
			return
		case <-ticker.C:
			probe()
		}
	}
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
