package host

import "golang.org/x/sys/windows"

func elevatedDesktop() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
