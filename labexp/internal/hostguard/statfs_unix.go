//go:build unix

package hostguard

import (
	"fmt"
	"math"
	"syscall"
)

func statfsAvailBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	if int64(st.Bsize) <= 0 {
		return 0, fmt.Errorf("%w: non-positive filesystem block size %d", ErrInvalidReading, st.Bsize)
	}
	bavail := uint64(st.Bavail)
	bsize := uint64(st.Bsize)
	if bavail > 0 && bavail > math.MaxUint64/bsize {
		return math.MaxUint64, nil
	}
	return bavail * bsize, nil
}
