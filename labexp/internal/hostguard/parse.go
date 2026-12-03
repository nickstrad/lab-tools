package hostguard

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	maxProcFileBytes int64  = 64 * 1024
	bytesPerGiB      uint64 = 1024 * 1024 * 1024
)

// ParseLoadAvg parses the 1-minute load average from Linux /proc/loadavg content.
func ParseLoadAvg(data []byte) (float64, error) {
	if int64(len(data)) > maxProcFileBytes {
		return 0, fmt.Errorf("%w: loadavg input exceeds %d bytes", ErrInvalidReading, maxProcFileBytes)
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, fmt.Errorf("%w: empty loadavg input", ErrInvalidReading)
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, fmt.Errorf("%w: parse loadavg %q: %v", ErrInvalidReading, fields[0], err)
	}
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%w: loadavg %v must be finite and >= 0", ErrInvalidReading, v)
	}
	return v, nil
}

// ParseMemAvailableMB parses MemAvailable (in MiB, floored conservatively from
// KiB) from Linux /proc/meminfo content.
func ParseMemAvailableMB(data []byte) (int64, error) {
	if int64(len(data)) > maxProcFileBytes {
		return 0, fmt.Errorf("%w: meminfo input exceeds %d bytes", ErrInvalidReading, maxProcFileBytes)
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "MemAvailable:"))
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, fmt.Errorf("%w: malformed MemAvailable line", ErrInvalidReading)
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || kb < 0 {
			return 0, fmt.Errorf("%w: invalid MemAvailable value %q", ErrInvalidReading, fields[0])
		}
		if len(fields) >= 2 && fields[1] != "kB" {
			return 0, fmt.Errorf("%w: unexpected MemAvailable unit %q (expected kB)", ErrInvalidReading, fields[1])
		}
		return kb / 1024, nil
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("%w: scan meminfo: %v", ErrInvalidReading, err)
	}
	return 0, fmt.Errorf("%w: MemAvailable not found in meminfo", ErrInvalidReading)
}

// ProcFSReader reads host pressure metrics from configurable procfs file paths
// and a statfs callback. It is OS-independent so unit tests can inject fake
// proc files on any platform.
type ProcFSReader struct {
	LoadAvgPath string
	MemInfoPath string
	DiskPath    string
	StatFS      func(path string) (availBytes uint64, err error)
	Now         func() time.Time
}

// Read samples load average, available memory, and free disk space.
func (r *ProcFSReader) Read(ctx context.Context) (Reading, error) {
	if err := ctx.Err(); err != nil {
		return Reading{}, err
	}
	if r.LoadAvgPath == "" || r.MemInfoPath == "" || r.DiskPath == "" || r.StatFS == nil {
		return Reading{}, fmt.Errorf("%w: incomplete ProcFSReader configuration", ErrInvalidLimits)
	}

	loadData, err := readBoundedFile(r.LoadAvgPath, maxProcFileBytes)
	if err != nil {
		return Reading{}, fmt.Errorf("read %s: %w", r.LoadAvgPath, err)
	}
	load1m, err := ParseLoadAvg(loadData)
	if err != nil {
		return Reading{}, err
	}

	if err := ctx.Err(); err != nil {
		return Reading{}, err
	}

	memData, err := readBoundedFile(r.MemInfoPath, maxProcFileBytes)
	if err != nil {
		return Reading{}, fmt.Errorf("read %s: %w", r.MemInfoPath, err)
	}
	memAvailMB, err := ParseMemAvailableMB(memData)
	if err != nil {
		return Reading{}, err
	}

	if err := ctx.Err(); err != nil {
		return Reading{}, err
	}

	availBytes, err := r.StatFS(r.DiskPath)
	if err != nil {
		return Reading{}, fmt.Errorf("statfs %s: %w", r.DiskPath, err)
	}
	diskGB := availBytes / bytesPerGiB
	if diskGB > math.MaxInt64 {
		diskGB = math.MaxInt64
	}

	nowFn := r.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return Reading{
		Load1m:     load1m,
		MemAvailMB: memAvailMB,
		DiskFreeGB: int64(diskGB),
		SampledAt:  nowFn().UTC(),
	}, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidReading, path, maxBytes)
	}
	return data, nil
}
