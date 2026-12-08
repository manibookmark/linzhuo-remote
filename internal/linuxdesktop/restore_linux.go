package linuxdesktop

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"unicode/utf8"
)

func portalRestorePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "Linzhuo", "portal-restore-token")
}

// A portal token can be consumed only once. Claim it before SelectDevices so
// two instances cannot submit the same token or erase one another's replacement.
func takePortalRestoreToken(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return ""
	}
	claimed := path + "." + rand.Text()
	if err := os.Rename(path, claimed); err != nil {
		return ""
	}
	defer os.Remove(claimed)
	token, err := os.ReadFile(claimed)
	if err != nil || !utf8.Valid(token) || bytes.IndexByte(token, 0) >= 0 {
		return ""
	}
	return string(token)
}

// Persistence is optional. A working session must remain usable when the
// user's config directory is read-only.
func savePortalRestoreToken(path, token string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".portal-restore-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(token)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
