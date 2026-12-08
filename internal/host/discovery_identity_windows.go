package host

// DPAPI uses the current user's credentials. Windows does not enforce POSIX
// permission bits on files.
func protectDiscoverySeed(raw []byte, protect bool) ([]byte, error) {
	return serviceDPAPI(raw, protect)
}
