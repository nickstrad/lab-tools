package local

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// BuildSystemdRunArgs constructs the systemd-run --user --scope argv wrapper
// enforcing MemoryMax and CPUQuota cgroup v2 caps without invoking a shell.
func BuildSystemdRunArgs(systemdBin string, argv []string, maxMemoryMB, estCPUMillis int) []string {
	pct := (estCPUMillis + 9) / 10
	if pct < 1 {
		pct = 1
	}
	if maxMemoryMB < 1 {
		maxMemoryMB = 1
	}
	wrapped := make([]string, 0, 12+len(argv))
	wrapped = append(wrapped,
		systemdBin,
		"--user",
		"--scope",
		"--quiet",
		"-p", fmt.Sprintf("MemoryMax=%dM", maxMemoryMB),
		// Without this a host with swap swaps the process instead of OOM-killing
		// it, and maxMemoryMb stops being a limit.
		"-p", "MemorySwapMax=0",
		"-p", fmt.Sprintf("CPUQuota=%d%%", pct),
		"--",
	)
	wrapped = append(wrapped, argv...)
	return wrapped
}

// parseProcStatusVmHWM extracts VmHWM (peak resident set size) in bytes from
// Linux /proc/<pid>/status content.
func parseProcStatusVmHWM(data []byte) (int64, bool) {
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		after, ok := bytes.CutPrefix(line, []byte("VmHWM:"))
		if !ok {
			continue
		}
		fields := strings.Fields(string(after))
		if len(fields) == 0 {
			return 0, false
		}
		val, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || val < 0 {
			return 0, false
		}
		unit := "kB"
		if len(fields) >= 2 {
			unit = fields[1]
		}
		switch strings.ToLower(unit) {
		case "b":
			return val, true
		case "kb":
			return val * 1024, true
		case "mb":
			return val * 1024 * 1024, true
		case "gb":
			return val * 1024 * 1024 * 1024, true
		default:
			return val * 1024, true
		}
	}
	return 0, false
}

// parseCgroupV2Path extracts the unified cgroup v2 relative path from
// /proc/<pid>/cgroup content (line starting with "0::").
func parseCgroupV2Path(data []byte) (string, bool) {
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		s := strings.TrimSpace(string(line))
		after, ok := strings.CutPrefix(s, "0::")
		if !ok {
			continue
		}
		if after == "" || strings.Contains(after, "..") {
			return "", false
		}
		return after, true
	}
	return "", false
}

// parseCgroupMemoryEventsOOM extracts the cumulative OOM kill count from a
// cgroup v2 memory.events file.
func parseCgroupMemoryEventsOOM(data []byte) (int64, bool) {
	var total int64
	var found bool
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) != 2 {
			continue
		}
		if fields[0] != "oom_kill" && fields[0] != "oom_group_kill" {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || v < 0 {
			continue
		}
		total += v
		found = true
	}
	return total, found
}
