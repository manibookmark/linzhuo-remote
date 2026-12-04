package discovery

import "syscall"

func listenControl(_ string, _ string, raw syscall.RawConn) error {
	var optionErr error
	err := raw.Control(func(fd uintptr) {
		// Winsock defines SO_EXCLUSIVEADDRUSE as the complement of SO_REUSEADDR.
		optionErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, ^syscall.SO_REUSEADDR, 1)
	})
	if err != nil {
		return err
	}
	return optionErr
}
