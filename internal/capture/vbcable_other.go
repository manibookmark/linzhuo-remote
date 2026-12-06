//go:build !windows && !darwin

package capture

import (
	"context"
	"errors"
)

// InstallVBCable is currently only supported on Windows hosts.
func InstallVBCable(context.Context) error {
	return errors.New("一键安装虚拟麦克风驱动目前仅支持 Windows 被控端")
}
