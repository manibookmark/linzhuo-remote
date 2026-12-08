package host

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// A marker names the public key proven in the request's TLS handshake.
// No network address, self-reported device name or owner invite is stored.
type rememberedDevices string

func validDeviceFingerprint(fingerprint string) bool {
	return len(fingerprint) == 2*sha256.Size && strings.Trim(fingerprint, "0123456789abcdef") == ""
}

func (dir rememberedDevices) contains(fingerprint string) bool {
	if dir == "" || !validDeviceFingerprint(fingerprint) {
		return false
	}
	info, err := os.Lstat(filepath.Join(string(dir), fingerprint))
	return err == nil && info.Mode().IsRegular()
}

func (dir rememberedDevices) add(fingerprint string) error {
	if dir == "" || !validDeviceFingerprint(fingerprint) {
		return errors.New("此请求没有可记住的设备身份，请选择仅允许本次")
	}
	if err := os.MkdirAll(string(dir), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(string(dir), fingerprint), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) && dir.contains(fingerprint) {
		return nil
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func (dir rememberedDevices) count() int {
	if dir == "" {
		return 0
	}
	entries, _ := os.ReadDir(string(dir))
	count := 0
	for _, entry := range entries {
		if entry.Type().IsRegular() && validDeviceFingerprint(entry.Name()) {
			count++
		}
	}
	return count
}

func (dir rememberedDevices) clear() error {
	if dir == "" {
		return errors.New("无法定位本机的设备授权记录")
	}
	// Atomically forget all markers across host processes. Remove only the
	// old directory; a simultaneous explicit approval may create a new one.
	old := string(dir) + ".revoked-" + rand.Text()
	if err := os.Rename(string(dir), old); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.RemoveAll(old)
}
