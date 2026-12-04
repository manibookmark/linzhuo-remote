package main

import (
	"errors"
	"log"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Single-instance coordination.
//
// A second launch (desktop shortcut, Start menu, autostart after an update)
// must never fail silently. When Linzhuo already runs on the same Windows
// desktop, the new process asks it to restore its window from the tray and
// exits. When the running instance lives on a desktop the user cannot see
// (for example it was started by an installer from a background service or
// automation shell), a launch from the user's own desktop asks it to quit and
// takes over, instead of colliding with its WebView2 profile and LAN ports.

const (
	instanceMutexName = `Local\Linzhuo-Desktop-Instance`
	handoverEventName = `Local\Linzhuo-Desktop-Handover`
	userDesktopName   = "Default"
	waitObject0       = 0
	waitAbandoned     = 0x80
	waitTimeout       = 0x102
	asfwAny           = ^uint32(0)
)

var (
	getThreadDesktop         = user32.NewProc("GetThreadDesktop")
	getUserObjectInformation = user32.NewProc("GetUserObjectInformationW")
	allowSetForeground       = user32.NewProc("AllowSetForegroundWindow")
)

type instanceGuard struct {
	mutex     windows.Handle
	activate  windows.Handle
	activated windows.Handle
	handover  windows.Handle
	desktop   string
}

func currentDesktopName() string {
	desk, _, _ := getThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if desk == 0 {
		return ""
	}
	var buffer [256]uint16
	var needed uint32
	const uoiName = 2
	ok, _, _ := getUserObjectInformation.Call(desk, uoiName, uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer[:])
}

func eventName(prefix, desktop string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\\' || r == '/' || r < 32 {
			return '_'
		}
		return r
	}, desktop)
	return `Local\Linzhuo-Desktop-` + prefix + "-" + clean
}

func createEvent(name string) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateEvent(nil, 0, 0, ptr)
	if handle == 0 {
		return 0, err
	}
	return handle, nil
}

func openEvent(name string) windows.Handle {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	handle, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE|windows.SYNCHRONIZE, false, ptr)
	if err != nil {
		return 0
	}
	return handle
}

// errAlreadyRunning means another instance took over the request; exit quietly.
var errAlreadyRunning = errors.New("already running")

// acquireInstance returns a guard when this process should run as the primary
// instance, or errAlreadyRunning after the existing instance was activated.
func acquireInstance() (*instanceGuard, error) {
	desktop := currentDesktopName()
	namePtr, _ := windows.UTF16PtrFromString(instanceMutexName)
	mutex, err := windows.CreateMutex(nil, false, namePtr)
	if mutex == 0 {
		// Cannot coordinate; run anyway rather than refusing to start.
		log.Printf("单实例锁创建失败: %v", err)
		return &instanceGuard{desktop: desktop}, nil
	}
	guard := &instanceGuard{mutex: mutex, desktop: desktop}
	event, _ := windows.WaitForSingleObject(mutex, 0)
	if event == waitObject0 || event == waitAbandoned {
		guard.createEvents()
		return guard, nil
	}

	// Another instance owns the lock.
	_, _, _ = allowSetForeground.Call(uintptr(asfwAny))
	if activate := openEvent(eventName("Activate", desktop)); activate != 0 {
		activated := openEvent(eventName("Activated", desktop))
		_ = windows.SetEvent(activate)
		_ = windows.CloseHandle(activate)
		if activated != 0 {
			result, _ := windows.WaitForSingleObject(activated, 8000)
			_ = windows.CloseHandle(activated)
			if result == waitObject0 {
				_ = windows.CloseHandle(mutex)
				return nil, errAlreadyRunning
			}
		}
		_ = windows.CloseHandle(mutex)
		return nil, errors.New("邻桌已在运行但窗口没有响应。请在任务管理器中结束 Linzhuo.exe 后重新打开。")
	}

	// The running instance is on a different desktop the user cannot see.
	if desktop != userDesktopName {
		_ = windows.CloseHandle(mutex)
		return nil, errAlreadyRunning
	}
	log.Printf("检测到在不可见桌面运行的旧实例，请求其退出后接管")
	if handover := openEvent(handoverEventName); handover != 0 {
		_ = windows.SetEvent(handover)
		_ = windows.CloseHandle(handover)
	}
	result, _ := windows.WaitForSingleObject(mutex, 12000)
	if result == waitObject0 || result == waitAbandoned {
		guard.createEvents()
		return guard, nil
	}
	_ = windows.CloseHandle(mutex)
	return nil, errors.New("邻桌已在后台运行但无法切换到当前桌面。请在任务管理器中结束 Linzhuo.exe 后重新打开。")
}

func (g *instanceGuard) createEvents() {
	g.activate, _ = createEvent(eventName("Activate", g.desktop))
	g.activated, _ = createEvent(eventName("Activated", g.desktop))
	g.handover, _ = createEvent(handoverEventName)
}

// watch services activation and handover requests until stop is closed.
// restore and quit are invoked from this goroutine; they must be thread-safe.
func (g *instanceGuard) watch(stop <-chan struct{}, restore, quit func()) {
	if g == nil || g.activate == 0 || g.handover == 0 {
		return
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	go func() {
		<-stop
		_ = windows.SetEvent(stopEvent)
	}()
	go func() {
		defer windows.CloseHandle(stopEvent)
		handles := []windows.Handle{stopEvent, g.activate, g.handover}
		for {
			index, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			if err != nil {
				return
			}
			switch index {
			case waitObject0:
				return
			case waitObject0 + 1:
				restore()
				if g.activated != 0 {
					_ = windows.SetEvent(g.activated)
				}
			case waitObject0 + 2:
				if g.desktop != userDesktopName {
					log.Printf("用户在可见桌面重新打开邻桌，本实例退出")
					quit()
					return
				}
			}
		}
	}()
}

func (g *instanceGuard) release() {
	if g == nil {
		return
	}
	for _, h := range []windows.Handle{g.activate, g.activated, g.handover} {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}
	if g.mutex != 0 {
		_ = windows.ReleaseMutex(g.mutex)
		_ = windows.CloseHandle(g.mutex)
	}
}
