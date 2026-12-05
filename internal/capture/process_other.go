//go:build !windows

package capture

import (
	"context"
	"io"
	"os/exec"
)

func configureFFmpegProcess(_ *exec.Cmd) {}

func attachFFmpegProcess(_ *exec.Cmd) {}

func BoostAppPriority() {}

func IsRunningAsSystem() bool { return false }

func ActiveInputDesktop() string { return "" }

func beginLowLatencyTimer() func() { return func() {} }

func startFFmpegProcess(ctx context.Context, bin string, args []string, _ string, stderr io.Writer) (func() error, error) {
	cmd := ffmpegCommand(ctx, bin, args...)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}
