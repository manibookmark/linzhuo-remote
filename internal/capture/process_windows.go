package capture

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureFFmpegProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
