//go:build linux

package hostguard

import (
	"fmt"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// NewSystemReader returns the Linux procfs + statfs host pressure reader.
// When diskPath is empty, "/" is monitored.
func NewSystemReader(diskPath string) (Reader, error) {
	p, err := domain.CleanLine("disk_path", diskPath, domain.MaxPathLen)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLimits, err)
	}
	if strings.TrimSpace(p) == "" {
		p = "/"
	}
	return &ProcFSReader{
		LoadAvgPath: "/proc/loadavg",
		MemInfoPath: "/proc/meminfo",
		DiskPath:    p,
		StatFS:      statfsAvailBytes,
		Now:         time.Now,
	}, nil
}
