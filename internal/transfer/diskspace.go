package transfer

import (
	"errors"
	"fmt"
	"math"
)

// MinDiskHeadroomBytes reserves 512 MiB of free space on the staging volume so
// streaming large clipboard files cannot exhaust the system drive.
const MinDiskHeadroomBytes uint64 = 512 << 20

// ErrInsufficientSpace reports that the target staging volume lacks enough free
// space for the requested file plus MinDiskHeadroomBytes.
var ErrInsufficientSpace = errors.New("磁盘剩余空间不足")

// EnsureFreeSpace verifies that dir's filesystem has at least
// neededBytes + MinDiskHeadroomBytes available to the current user.
func EnsureFreeSpace(dir string, neededBytes int64) error {
	if neededBytes <= 0 {
		return nil
	}
	free, err := availableDiskBytes(dir)
	if err != nil {
		// Do not fail transfers on filesystems where free-space probing is unsupported.
		return nil
	}
	need := uint64(neededBytes)
	if need > math.MaxUint64-MinDiskHeadroomBytes {
		return fmt.Errorf("%w，无法暂存该文件（请清理磁盘空间后重试）", ErrInsufficientSpace)
	}
	required := need + MinDiskHeadroomBytes
	if free < required {
		return fmt.Errorf("%w（可用 %s，需至少 %s，含 512 MiB 预留空间）", ErrInsufficientSpace, formatByteSize(free), formatByteSize(required))
	}
	return nil
}

func formatByteSize(b uint64) string {
	const (
		mib = 1 << 20
		gib = 1 << 30
	)
	if b >= gib {
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gib))
	}
	return fmt.Sprintf("%.0f MiB", float64(b)/float64(mib))
}
