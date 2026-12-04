//go:build !windows

package transfer

import (
	"os"
	"path/filepath"
)

func Downloads() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}
