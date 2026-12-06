//go:build !darwin

package capture

import (
	"context"
	"errors"
)

func sckVideoSupported() bool { return false }

func streamSCKVideo(context.Context, Config, encoderSettings, func([]byte) error) (bool, error) {
	return false, errors.New("ScreenCaptureKit is only available on macOS")
}
