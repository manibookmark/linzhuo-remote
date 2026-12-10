//go:build !windows && !darwin && !linux && !freebsd && !openbsd && !netbsd

package transfer

import "errors"

func availableDiskBytes(string) (uint64, error) {
	return 0, errors.New("unsupported")
}
