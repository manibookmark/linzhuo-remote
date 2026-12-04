package capture

import "syscall"

func configureLoopbackSocket(_, _ string, conn syscall.RawConn) error {
	// Winsock's SO_EXCLUSIVEADDRUSE prevents a later bind with SO_REUSEADDR.
	const exclusiveAddrUse = ^syscall.SO_REUSEADDR
	var socketErr error
	err := conn.Control(func(fd uintptr) {
		socketErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, exclusiveAddrUse, 1)
	})
	if err != nil {
		return err
	}
	return socketErr
}
