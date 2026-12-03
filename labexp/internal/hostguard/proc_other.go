//go:build !linux

package hostguard

import (
	"context"
	"fmt"
	"runtime"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

type unsupportedReader struct{}

func (unsupportedReader) Read(ctx context.Context) (Reading, error) {
	if err := ctx.Err(); err != nil {
		return Reading{}, err
	}
	return Reading{}, fmt.Errorf("%w: system procfs reader requires linux (running on %s/%s)", ErrUnsupportedPlatform, runtime.GOOS, runtime.GOARCH)
}

// NewSystemReader returns a Reader that fails explicitly with
// ErrUnsupportedPlatform on non-Linux hosts. Use New with an injectable Reader
// (or ProcFSReader with fake files) for cross-platform testing.
func NewSystemReader(diskPath string) (Reader, error) {
	if _, err := domain.CleanLine("disk_path", diskPath, domain.MaxPathLen); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLimits, err)
	}
	return unsupportedReader{}, nil
}
