//go:build !windows && !darwin && !linux

package capture

import (
	"context"
	"errors"
)

var ErrAudioDeviceChanged = errors.New("audio playback device changed")

func AudioAvailable() bool { return false }

func StreamAudio(context.Context, string, func([]byte) error) error {
	return errors.New("system audio capture is unavailable")
}
