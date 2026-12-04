//go:build !windows

package capture

import "syscall"

func configureLoopbackSocket(_, _ string, _ syscall.RawConn) error {
	return nil
}
