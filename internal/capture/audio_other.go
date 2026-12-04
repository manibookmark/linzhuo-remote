//go:build !windows

package capture

import (
	"context"
	"errors"
)

func AudioAvailable() bool { return false }

func StreamAudio(context.Context, string, func([]byte) error) error {
	return errors.New("system audio capture is unavailable")
}
