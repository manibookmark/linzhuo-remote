package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func desktopPortPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Linzhuo", "listen-port"), nil
}

func loadDesktopPort() uint16 {
	path, err := desktopPortPath()
	if err != nil {
		return DefaultPort
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultPort
	}
	port, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 16)
	if err != nil || port == 0 {
		return DefaultPort
	}
	return uint16(port)
}

func saveDesktopPort(port uint16) error {
	path, err := desktopPortPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".listen-port-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(strconv.Itoa(int(port)) + "\n")
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
