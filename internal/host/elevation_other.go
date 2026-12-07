//go:build !windows

package host

import "os"

func elevatedDesktop() bool {
	return os.Geteuid() == 0
}
