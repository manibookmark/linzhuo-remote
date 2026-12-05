package capture

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ffmpegJobOnce   sync.Once
	ffmpegJob       windows.Handle
	winmmDLL        = windows.NewLazySystemDLL("winmm.dll")
	timeBeginPeriod = winmmDLL.NewProc("timeBeginPeriod")
	timeEndPeriod   = winmmDLL.NewProc("timeEndPeriod")
)

func configureFFmpegProcess(cmd *exec.Cmd) {
	// Run screen capture and hardware encoding at HIGH_PRIORITY_CLASS so heavy
	// CPU/GPU apps on the host never starve remote desktop frame delivery.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.HIGH_PRIORITY_CLASS,
	}
}

// BoostAppPriority elevates the Linzhuo desktop process slightly above normal
// so WebRTC packet forwarding, audio, and input injection stay responsive when
// the host PC is under heavy CPU load.
func BoostAppPriority() {
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS)
}

// beginLowLatencyTimer switches the Windows multimedia timer from the default
// 15.6 ms tick to 1 ms while a capture session is active, eliminating hidden
// sleep jitter in packet pacing and audio loops.
func beginLowLatencyTimer() func() {
	if timeBeginPeriod.Find() != nil || timeEndPeriod.Find() != nil {
		return func() {}
	}
	ret, _, _ := timeBeginPeriod.Call(1)
	if ret != 0 {
		return func() {}
	}
	return func() {
		_, _, _ = timeEndPeriod.Call(1)
	}
}

// attachFFmpegProcess binds spawned FFmpeg processes to a Windows Job Object
// configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so child encoders can
// never survive as orphans if Linzhuo exits or is replaced during an update.
func attachFFmpegProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	ffmpegJobOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
				LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
			},
		}
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return
		}
		ffmpegJob = job
	})
	if ffmpegJob == 0 {
		return
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(proc)
	_ = windows.AssignProcessToJobObject(ffmpegJob, proc)
}
