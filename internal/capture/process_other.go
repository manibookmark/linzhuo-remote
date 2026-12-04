//go:build !windows

package capture

import "os/exec"

func configureFFmpegProcess(_ *exec.Cmd) {}
