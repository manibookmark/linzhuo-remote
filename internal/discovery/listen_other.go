//go:build !windows

package discovery

import "syscall"

var listenControl func(string, string, syscall.RawConn) error
