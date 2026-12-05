//go:build !windows

package capture

import "os/exec"

func configureFFmpegProcess(_ *exec.Cmd) {}

func attachFFmpegProcess(_ *exec.Cmd) {}

func BoostAppPriority() {}

func beginLowLatencyTimer() func() { return func() {} }
