//go:build darwin || linux || freebsd || openbsd || netbsd

package transfer

import "golang.org/x/sys/unix"

func availableDiskBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
