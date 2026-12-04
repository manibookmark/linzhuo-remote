package transfer

import "golang.org/x/sys/windows"

// Downloads returns the current user's Windows Downloads folder, including redirects.
func Downloads() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)
}
