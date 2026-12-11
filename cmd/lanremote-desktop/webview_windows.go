//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"log"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const (
	wmMove            = 0x0003
	wmSize            = 0x0005
	wmActivate        = 0x0006
	wmEraseBkgnd      = 0x0014
	wmShowWindow      = 0x0018
	wmGetMinMaxInfo   = 0x0024
	wmDisplayChange   = 0x007E
	wmMoving          = 0x0216
	wmPowerBroadcast  = 0x0218
	wmDPIChanged      = 0x02E0
	wmQuit            = 0x0012
	wmDispatch        = wmApp + 2

	sizeRestored  = 0
	sizeMinimized = 1
	sizeMaximized = 2

	waInactive = 0

	pbtApmResumeSuspend   = 0x0007
	pbtApmResumeAutomatic = 0x0012

	rdwInvalidate  = 0x0001
	rdwErase       = 0x0004
	rdwAllChildren = 0x0080
	rdwUpdateNow   = 0x0100
	rdwFrame       = 0x0400

	wsThickFrame   = 0x00040000
	wsMaximizeBox  = 0x00010000
	wsClipChildren = 0x02000000
	wsClipSiblings = 0x04000000
	cwUseDefault   = 0x80000000
	smCxScreen     = 0
	smCyScreen     = 1
	smCxIcon       = 11
	smCyIcon       = 12
	gaRoot         = 2
)

var (
	registerClassExW = user32.NewProc("RegisterClassExW")
	createWindowExW  = user32.NewProc("CreateWindowExW")
	defWindowProcW   = user32.NewProc("DefWindowProcW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	getMessageW      = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessageW = user32.NewProc("DispatchMessageW")
	postQuitMessage  = user32.NewProc("PostQuitMessage")
	getAncestor      = user32.NewProc("GetAncestor")
	isDialogMessageW = user32.NewProc("IsDialogMessageW")
	updateWindow     = user32.NewProc("UpdateWindow")
	setFocus         = user32.NewProc("SetFocus")
	getClientRect    = user32.NewProc("GetClientRect")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
	setWindowTextW   = user32.NewProc("SetWindowTextW")
	adjustWindowRect = user32.NewProc("AdjustWindowRect")
	redrawWindow     = user32.NewProc("RedrawWindow")

	winWebViewMu       sync.RWMutex
	winWebViews        = map[uintptr]*winWebView{}
	processFailedMu    sync.RWMutex
	processFailedViews = map[uintptr]*winWebView{}
	winWndProcOnce     sync.Once
	winWndProcCB       uintptr
)

type winPoint struct{ x, y int32 }

type winMinMaxInfo struct {
	reserved     winPoint
	maxSize      winPoint
	maxPosition  winPoint
	minTrackSize winPoint
	maxTrackSize winPoint
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type winWndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type rpcRequest struct {
	ID     int               `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

// comProcessFailedHandler implements ICoreWebView2ProcessFailedEventHandler
// so GPU/render crashes are logged and automatically recovered instead of
// leaving the frameless Windows 11 window permanently black.
type comProcessFailedVtbl struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	invoke         uintptr
}

type comProcessFailedHandler struct {
	vtbl *comProcessFailedVtbl
	view *winWebView
}

var (
	iidIUnknown               = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidProcessFailedHandler   = windows.GUID{Data1: 0x79E0AEA4, Data2: 0x990B, Data3: 0x42D9, Data4: [8]byte{0xAA, 0x1D, 0x0F, 0xCC, 0x2E, 0x5B, 0xC7, 0xF1}}
	processFailedVtblOnce     sync.Once
	processFailedVtblInst     comProcessFailedVtbl
)

func registerProcessFailedView(ptr uintptr, w *winWebView) {
	processFailedMu.Lock()
	if w == nil {
		delete(processFailedViews, ptr)
	} else {
		processFailedViews[ptr] = w
	}
	processFailedMu.Unlock()
}

func getProcessFailedView(ptr uintptr) *winWebView {
	processFailedMu.RLock()
	w := processFailedViews[ptr]
	processFailedMu.RUnlock()
	return w
}

func initProcessFailedVtbl() *comProcessFailedVtbl {
	processFailedVtblOnce.Do(func() {
		processFailedVtblInst = comProcessFailedVtbl{
			queryInterface: windows.NewCallback(func(this, refiid, obj uintptr) uintptr {
				if obj == 0 {
					return 0x80004003 // E_POINTER
				}
				var out uintptr
				hr := uintptr(0x80004002) // E_NOINTERFACE
				if refiid != 0 {
					var got windows.GUID
					_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&got)), refiid, unsafe.Sizeof(got))
					if got == iidIUnknown || got == iidProcessFailedHandler {
						out = this
						hr = 0 // S_OK
					}
				}
				_, _, _ = copyNativeRect.Call(obj, uintptr(unsafe.Pointer(&out)), unsafe.Sizeof(out))
				return hr
			}),
			addRef: windows.NewCallback(func(this uintptr) uintptr {
				return 1
			}),
			release: windows.NewCallback(func(this uintptr) uintptr {
				return 1
			}),
			invoke: windows.NewCallback(func(this, sender, args uintptr) uintptr {
				if w := getProcessFailedView(this); w != nil {
					w.onProcessFailed(args)
				}
				return 0
			}),
		}
	})
	return &processFailedVtblInst
}

// winWebView wraps github.com/jchv/go-webview2/pkg/edge directly while
// implementing webview.WebView, giving us deterministic Win11 minimize/restore
// visibility & DirectComposition surface recovery plus ProcessFailed handling.
type winWebView struct {
	hwnd                 uintptr
	chromium             *edge.Chromium
	controller           *edge.ICoreWebView2Controller
	coreWebView          uintptr
	processFailedHandler *comProcessFailedHandler
	processFailedPtr     uintptr
	processFailedToken   int64
	autofocus            bool
	visible              bool
	minimized            bool
	restoreSeq           atomic.Uint64
	lastURL              string
	lastRecoverAt        time.Time
	minsz                winPoint
	maxsz                winPoint

	m         sync.Mutex
	bindings  map[string]any
	dispatchq []func()
}

func getWinWebView(hwnd uintptr) *winWebView {
	winWebViewMu.RLock()
	w := winWebViews[hwnd]
	winWebViewMu.RUnlock()
	return w
}

func setWinWebView(hwnd uintptr, w *winWebView) {
	winWebViewMu.Lock()
	if w == nil {
		delete(winWebViews, hwnd)
	} else {
		winWebViews[hwnd] = w
	}
	winWebViewMu.Unlock()
}

func notifyWindowRestored(hwnd uintptr) {
	if w := getWinWebView(hwnd); w != nil {
		w.minimized = false
		w.restoreWebViewSurface(true)
	}
}

func newWinWebView(opts webview.WebViewOptions) webview.WebView {
	w := &winWebView{
		autofocus: opts.AutoFocus,
		bindings:  map[string]any{},
	}

	chromium := edge.NewChromium()
	chromium.MessageCallback = w.msgcb
	chromium.DataPath = opts.DataPath
	chromium.SetPermission(edge.CoreWebView2PermissionKindClipboardRead, edge.CoreWebView2PermissionStateAllow)
	w.chromium = chromium

	if !w.createWindow(opts.WindowOptions) {
		return nil
	}
	settings, err := chromium.GetSettings()
	if err != nil {
		log.Printf("[webview2] GetSettings failed: %v", err)
		return nil
	}
	_ = settings.PutAreDefaultContextMenusEnabled(opts.Debug)
	_ = settings.PutAreDevToolsEnabled(opts.Debug)

	w.controller = chromium.GetController()
	w.visible = true
	w.registerProcessFailedHandler()
	w.applyWebViewBounds()
	return w
}

func (w *winWebView) createWindow(opts webview.WindowOptions) bool {
	hInstance, _, _ := getModuleHandle.Call(0)

	var icon uintptr
	if opts.IconId == 0 {
		icow, _, _ := getSystemMetrics.Call(smCxIcon)
		icoh, _, _ := getSystemMetrics.Call(smCyIcon)
		const idiApplication = 32512
		icon, _, _ = loadImageW.Call(hInstance, idiApplication, imageIcon, icow, icoh, 0)
	} else {
		icon, _, _ = loadImageW.Call(hInstance, uintptr(opts.IconId), imageIcon, 0, 0, lrDefaultSize|lrShared)
	}

	winWndProcOnce.Do(func() {
		winWndProcCB = windows.NewCallback(winWebViewWndProc)
	})

	className, _ := windows.UTF16PtrFromString("LinzhuoWebView")
	wc := winWndClassExW{
		cbSize:        uint32(unsafe.Sizeof(winWndClassExW{})),
		hInstance:     hInstance,
		lpszClassName: className,
		hIcon:         icon,
		hIconSm:       icon,
		lpfnWndProc:   winWndProcCB,
	}
	_, _, _ = registerClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	windowName, _ := windows.UTF16PtrFromString(opts.Title)
	windowWidth := opts.Width
	if windowWidth == 0 {
		windowWidth = 640
	}
	windowHeight := opts.Height
	if windowHeight == 0 {
		windowHeight = 480
	}

	var posX, posY uintptr
	if opts.Center {
		sw, _, _ := getSystemMetrics.Call(smCxScreen)
		sh, _, _ := getSystemMetrics.Call(smCyScreen)
		if sw > uintptr(windowWidth) {
			posX = (sw - uintptr(windowWidth)) / 2
		}
		if sh > uintptr(windowHeight) {
			posY = (sh - uintptr(windowHeight)) / 2
		}
	} else {
		posX = cwUseDefault
		posY = cwUseDefault
	}

	hwnd, _, _ := createWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		styleOverlappedWindow|wsClipChildren|wsClipSiblings,
		posX,
		posY,
		uintptr(windowWidth),
		uintptr(windowHeight),
		0,
		0,
		hInstance,
		0,
	)
	if hwnd == 0 {
		return false
	}
	w.hwnd = hwnd
	setWinWebView(hwnd, w)

	_, _, _ = showNativeWindow.Call(hwnd, swShow)
	_, _, _ = updateWindow.Call(hwnd)
	_, _, _ = setFocus.Call(hwnd)

	if !w.chromium.Embed(hwnd) {
		setWinWebView(hwnd, nil)
		_, _, _ = destroyWindow.Call(hwnd)
		return false
	}
	w.chromium.Resize()
	return true
}

// comVtblSlot reads function pointer slot `idx` from a COM object's vtable.
func comVtblSlot(comObj uintptr, idx uintptr) uintptr {
	if comObj == 0 {
		return 0
	}
	var vtbl uintptr
	_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&vtbl)), comObj, unsafe.Sizeof(vtbl))
	if vtbl == 0 {
		return 0
	}
	var slot uintptr
	_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&slot)), vtbl+idx*unsafe.Sizeof(uintptr(0)), unsafe.Sizeof(slot))
	return slot
}

// putControllerBounds calls ICoreWebView2Controller::put_Bounds (vtable slot 6)
// using the architecture-appropriate Win32 ABI for a 16-byte RECT parameter.
func putControllerBounds(controller *edge.ICoreWebView2Controller, rect windowRect) {
	if controller == nil {
		return
	}
	obj := uintptr(unsafe.Pointer(controller))
	fn := comVtblSlot(obj, 6)
	if fn == 0 {
		return
	}
	switch runtime.GOARCH {
	case "arm64":
		words := (*[2]uintptr)(unsafe.Pointer(&rect))
		_, _, _ = syscall.SyscallN(fn, obj, words[0], words[1])
	case "386":
		_, _, _ = syscall.SyscallN(fn, obj, uintptr(rect.left), uintptr(rect.top), uintptr(rect.right), uintptr(rect.bottom))
	default:
		// amd64 passes structs > 8 bytes by hidden pointer.
		_, _, _ = syscall.SyscallN(fn, obj, uintptr(unsafe.Pointer(&rect)))
	}
}

func (w *winWebView) registerProcessFailedHandler() {
	if w.controller == nil {
		return
	}
	// ICoreWebView2Controller::get_CoreWebView2 is vtable slot 25.
	ctrlPtr := uintptr(unsafe.Pointer(w.controller))
	getWV := comVtblSlot(ctrlPtr, 25)
	if getWV == 0 {
		return
	}
	var wvPtr uintptr
	hr, _, _ := syscall.SyscallN(getWV, ctrlPtr, uintptr(unsafe.Pointer(&wvPtr)))
	if int32(hr) < 0 || wvPtr == 0 {
		log.Printf("[webview2] get_CoreWebView2 failed hr=0x%08x", uint32(hr))
		return
	}
	w.coreWebView = wvPtr

	// ICoreWebView2::add_ProcessFailed is vtable slot 25.
	addPF := comVtblSlot(wvPtr, 25)
	if addPF == 0 {
		return
	}
	handler := &comProcessFailedHandler{
		vtbl: initProcessFailedVtbl(),
		view: w,
	}
	handlerPtr := uintptr(unsafe.Pointer(handler))
	registerProcessFailedView(handlerPtr, w)
	var token int64
	hr, _, _ = syscall.SyscallN(addPF, wvPtr, handlerPtr, uintptr(unsafe.Pointer(&token)))
	if int32(hr) < 0 {
		registerProcessFailedView(handlerPtr, nil)
		log.Printf("[webview2] add_ProcessFailed failed hr=0x%08x", uint32(hr))
		return
	}
	w.processFailedHandler = handler
	w.processFailedPtr = handlerPtr
	w.processFailedToken = token
}

func processFailedKindName(kind uint32) string {
	switch kind {
	case 0:
		return "BrowserProcessExited"
	case 1:
		return "RenderProcessExited"
	case 2:
		return "RenderProcessUnresponsive"
	case 3:
		return "FrameRenderProcessExited"
	case 4:
		return "UtilityProcessExited"
	case 5:
		return "SandboxHelperProcessExited"
	case 6:
		return "GpuProcessExited"
	case 7:
		return "PpapiPluginProcessExited"
	case 8:
		return "PpapiBrokerProcessExited"
	default:
		return "UnknownProcessExited"
	}
}

func (w *winWebView) onProcessFailed(args uintptr) {
	var kind uint32 = 9
	if args != 0 {
		// ICoreWebView2ProcessFailedEventArgs::get_ProcessFailedKind is slot 3.
		if fn := comVtblSlot(args, 3); fn != 0 {
			_, _, _ = syscall.SyscallN(fn, args, uintptr(unsafe.Pointer(&kind)))
		}
	}
	log.Printf("[webview2] ProcessFailed kind=%d (%s)", kind, processFailedKindName(kind))

	now := time.Now()
	if now.Sub(w.lastRecoverAt) < 3*time.Second {
		return
	}
	w.lastRecoverAt = now

	switch kind {
	case 6: // GpuProcessExited: re-bind DirectComposition surface after GPU respawn.
		go func() {
			time.Sleep(180 * time.Millisecond)
			w.Dispatch(func() {
				if !w.minimized && w.isWindowShown() {
					log.Printf("[webview2] GPU 进程重启后强制刷新合成表面")
					w.forceToggleSurface()
				}
			})
		}()
	case 1, 2, 3: // RenderProcessExited / Unresponsive / FrameRenderProcessExited
		w.Dispatch(func() {
			log.Printf("[webview2] 渲染进程异常，自动重新加载界面")
			w.reloadCoreWebView()
			if !w.minimized && w.isWindowShown() {
				w.restoreWebViewSurface(true)
			}
		})
	}
}

func (w *winWebView) reloadCoreWebView() {
	if w.coreWebView != 0 {
		// ICoreWebView2::Reload is vtable slot 31.
		if fn := comVtblSlot(w.coreWebView, 31); fn != 0 {
			hr, _, _ := syscall.SyscallN(fn, w.coreWebView)
			if int32(hr) >= 0 {
				return
			}
		}
	}
	if w.lastURL != "" && w.chromium != nil {
		w.chromium.Navigate(w.lastURL)
	}
}

func (w *winWebView) isWindowShown() bool {
	if w.hwnd == 0 {
		return false
	}
	vis, _, _ := isWindowVisible.Call(w.hwnd)
	ico, _, _ := isIconic.Call(w.hwnd)
	return vis != 0 && ico == 0
}

func (w *winWebView) setWebViewVisible(visible bool) {
	if w.controller == nil || w.visible == visible {
		return
	}
	_ = w.controller.PutIsVisible(visible)
	w.visible = visible
}

func (w *winWebView) applyWebViewBounds() {
	if w.controller == nil || w.hwnd == 0 {
		return
	}
	var rect windowRect
	if ok, _, _ := getClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		return
	}
	if rect.right-rect.left <= 0 || rect.bottom-rect.top <= 0 {
		return
	}
	putControllerBounds(w.controller, rect)
	_ = w.controller.NotifyParentWindowPositionChanged()
}

// restoreWebViewSurface brings a minimized/hidden/sleep-resumed frameless Win11
// WebView2 window back to a guaranteed live DirectComposition frame.
func (w *winWebView) restoreWebViewSurface(scheduleFollowUp bool) {
	if w.controller == nil || w.hwnd == 0 {
		return
	}
	if ico, _, _ := isIconic.Call(w.hwnd); ico == 0 {
		var rect windowRect
		if ok, _, _ := getClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rect))); ok != 0 &&
			rect.right-rect.left > 0 && rect.bottom-rect.top > 0 {
			_ = w.controller.PutIsVisible(true)
			w.visible = true
			putControllerBounds(w.controller, rect)
			_ = w.controller.NotifyParentWindowPositionChanged()
			_, _, _ = redrawWindow.Call(w.hwnd, 0, 0, rdwInvalidate|rdwAllChildren|rdwUpdateNow|rdwFrame)
		}
	}

	if !scheduleFollowUp {
		return
	}
	seq := w.restoreSeq.Add(1)
	go func() {
		// Pass 1 (20ms): let Win32 finish ShowWindow/WM_WINDOWPOSCHANGED, then
		// force a non-reentrant SWP_FRAMECHANGED so WM_NCCALCSIZE & DWM frame
		// settle cleanly on the restored monitor.
		time.Sleep(20 * time.Millisecond)
		if w.restoreSeq.Load() != seq {
			return
		}
		w.Dispatch(func() {
			if w.restoreSeq.Load() != seq || w.minimized || !w.isWindowShown() || w.controller == nil {
				return
			}
			_, _, _ = setWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0,
				swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate)
			_ = w.controller.PutIsVisible(true)
			w.visible = true
			w.applyWebViewBounds()
		})

		// Pass 2 (260ms): after Win11's ~220ms un-minimize animation completes,
		// shrink controller bounds by 1px and hold for ~48ms (3 VSyncs) so
		// Chromium's GPU compositor cannot coalesce the resize into a no-op and
		// must allocate/present a fresh DirectComposition swapchain frame.
		time.Sleep(240 * time.Millisecond)
		if w.restoreSeq.Load() != seq {
			return
		}
		w.Dispatch(func() {
			if w.restoreSeq.Load() != seq || w.minimized || !w.isWindowShown() || w.controller == nil {
				return
			}
			_, _, _ = setWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0,
				swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate)
			_ = w.controller.PutIsVisible(true)
			w.visible = true
			var rect windowRect
			if ok, _, _ := getClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rect))); ok != 0 &&
				rect.right-rect.left > 2 && rect.bottom-rect.top > 0 {
				nudged := rect
				nudged.right = rect.right - 1
				putControllerBounds(w.controller, nudged)
				_ = w.controller.NotifyParentWindowPositionChanged()
			}
			w.Eval("window.__linzhuoWindowRestored && window.__linzhuoWindowRestored()")
		})

		// Pass 3 (308ms): restore exact full client bounds and finalize redraw.
		time.Sleep(48 * time.Millisecond)
		if w.restoreSeq.Load() != seq {
			return
		}
		w.Dispatch(func() {
			if w.restoreSeq.Load() != seq || w.minimized || !w.isWindowShown() || w.controller == nil {
				return
			}
			var rect, wr windowRect
			if ok, _, _ := getClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rect))); ok != 0 &&
				rect.right-rect.left > 0 && rect.bottom-rect.top > 0 {
				putControllerBounds(w.controller, rect)
				_ = w.controller.NotifyParentWindowPositionChanged()
				_, _, _ = redrawWindow.Call(w.hwnd, 0, 0, rdwInvalidate|rdwAllChildren|rdwUpdateNow|rdwFrame)
				_, _, _ = getWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&wr)))
				log.Printf("[window] post-restore surface commit size=%dx%d zoomed=%v winRect=(%d,%d,%d,%d)",
					rect.right-rect.left, rect.bottom-rect.top, maximized(w.hwnd),
					wr.left, wr.top, wr.right, wr.bottom)
			}
		})
	}()
}

func (w *winWebView) forceToggleSurface() {
	if w.controller == nil {
		return
	}
	_ = w.controller.PutIsVisible(false)
	w.visible = false
	w.restoreWebViewSurface(true)
}

func (w *winWebView) flushDispatchQueue() {
	w.m.Lock()
	q := append([]func(){}, w.dispatchq...)
	w.dispatchq = w.dispatchq[:0]
	w.m.Unlock()
	for _, fn := range q {
		fn()
	}
}

func winWebViewWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	w := getWinWebView(hwnd)
	if w == nil {
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	}
	switch msg {
	case wmDispatch:
		w.flushDispatchQueue()
		return 0
	case wmMove, wmMoving:
		if w.chromium != nil && w.visible && !w.minimized {
			_ = w.chromium.NotifyParentWindowPositionChanged()
		}
		return 0
	case wmNCLButtonDown:
		_, _, _ = setFocus.Call(w.hwnd)
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	case wmEraseBkgnd:
		// WebView2 fills the entire client area; suppressing parent GDI erase
		// avoids painting blank/black pixels over DirectComposition children.
		if w.controller != nil && w.visible && !w.minimized {
			return 1
		}
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	case wmSize:
		if w.controller == nil {
			return 0
		}
		switch wp {
		case sizeMinimized:
			// Never shrink WebView2 bounds to 0x0 on minimize; hide controller
			// cleanly so DirectComposition does not lose its swapchain.
			w.minimized = true
			w.restoreSeq.Add(1)
			w.setWebViewVisible(false)
			log.Printf("[window] WM_SIZE minimized")
			return 0
		case sizeRestored, sizeMaximized:
			wasInactive := w.minimized || !w.visible
			w.minimized = false
			if wasInactive {
				var rect windowRect
				_, _, _ = getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
				log.Printf("[window] WM_SIZE restore kind=%d size=%dx%d", wp, rect.right-rect.left, rect.bottom-rect.top)
				w.restoreWebViewSurface(true)
			} else {
				w.applyWebViewBounds()
			}
			return 0
		}
		w.applyWebViewBounds()
		return 0
	case wmShowWindow:
		if w.controller != nil {
			if wp == 0 {
				w.restoreSeq.Add(1)
				w.setWebViewVisible(false)
				log.Printf("[window] WM_SHOWWINDOW hidden")
			} else if ico, _, _ := isIconic.Call(hwnd); ico == 0 {
				w.minimized = false
				log.Printf("[window] WM_SHOWWINDOW shown")
				w.restoreWebViewSurface(true)
			}
		}
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	case wmActivate:
		if (wp&0xffff) != waInactive && (wp>>16) == 0 {
			if w.isWindowShown() && (w.minimized || !w.visible) {
				w.minimized = false
				w.restoreWebViewSurface(true)
			}
			if w.autofocus && w.chromium != nil {
				w.chromium.Focus()
			}
		}
		return 0
	case wmPowerBroadcast:
		if (wp == pbtApmResumeSuspend || wp == pbtApmResumeAutomatic) && w.isWindowShown() {
			log.Printf("[window] power resume (0x%x), refreshing WebView2 surface", wp)
			w.restoreWebViewSurface(true)
		}
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	case wmDisplayChange, wmDPIChanged:
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		if w.isWindowShown() {
			w.restoreWebViewSurface(false)
		}
		return r
	case wmClose:
		_, _, _ = destroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		if w.coreWebView != 0 {
			if w.processFailedHandler != nil {
				// ICoreWebView2::remove_ProcessFailed is vtable slot 26.
				if rem := comVtblSlot(w.coreWebView, 26); rem != 0 {
					if unsafe.Sizeof(uintptr(0)) == 8 {
						_, _, _ = syscall.SyscallN(rem, w.coreWebView, uintptr(w.processFailedToken))
					} else {
						_, _, _ = syscall.SyscallN(rem, w.coreWebView, uintptr(uint32(w.processFailedToken)), uintptr(uint32(uint64(w.processFailedToken)>>32)))
					}
				}
				registerProcessFailedView(w.processFailedPtr, nil)
				w.processFailedHandler = nil
				w.processFailedPtr = 0
			}
			// IUnknown::Release is slot 2.
			if rel := comVtblSlot(w.coreWebView, 2); rel != 0 {
				_, _, _ = syscall.SyscallN(rel, w.coreWebView)
			}
			w.coreWebView = 0
		}
		if w.controller != nil {
			// ICoreWebView2Controller::Close is vtable slot 24.
			ctrlPtr := uintptr(unsafe.Pointer(w.controller))
			if cls := comVtblSlot(ctrlPtr, 24); cls != 0 {
				_, _, _ = syscall.SyscallN(cls, ctrlPtr)
			}
			w.controller = nil
		}
		setWinWebView(hwnd, nil)
		w.Terminate()
		return 0
	case wmGetMinMaxInfo:
		if lp != 0 && ((w.maxsz.x > 0 && w.maxsz.y > 0) || (w.minsz.x > 0 && w.minsz.y > 0)) {
			var mmi winMinMaxInfo
			_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&mmi)), lp, unsafe.Sizeof(mmi))
			if w.maxsz.x > 0 && w.maxsz.y > 0 {
				mmi.maxSize = w.maxsz
				mmi.maxTrackSize = w.maxsz
			}
			if w.minsz.x > 0 && w.minsz.y > 0 {
				mmi.minTrackSize = w.minsz
			}
			_, _, _ = copyNativeRect.Call(lp, uintptr(unsafe.Pointer(&mmi)), unsafe.Sizeof(mmi))
		}
		return 0
	default:
		r, _, _ := defWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	}
}

func jsonStringLit(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (w *winWebView) msgcb(msg string) {
	var d rpcRequest
	if err := json.Unmarshal([]byte(msg), &d); err != nil {
		log.Printf("invalid RPC message: %v", err)
		return
	}
	id := strconv.Itoa(d.ID)
	if res, err := w.callbinding(d); err != nil {
		w.Dispatch(func() {
			w.Eval("window._rpc[" + id + "].reject(" + jsonStringLit(err.Error()) + "); window._rpc[" + id + "] = undefined")
		})
	} else if b, err := json.Marshal(res); err != nil {
		w.Dispatch(func() {
			w.Eval("window._rpc[" + id + "].reject(" + jsonStringLit(err.Error()) + "); window._rpc[" + id + "] = undefined")
		})
	} else {
		w.Dispatch(func() {
			w.Eval("window._rpc[" + id + "].resolve(" + string(b) + "); window._rpc[" + id + "] = undefined")
		})
	}
}

func (w *winWebView) callbinding(d rpcRequest) (any, error) {
	w.m.Lock()
	f, ok := w.bindings[d.Method]
	w.m.Unlock()
	if !ok {
		return nil, nil
	}
	v := reflect.ValueOf(f)
	isVariadic := v.Type().IsVariadic()
	numIn := v.Type().NumIn()
	if (isVariadic && len(d.Params) < numIn-1) || (!isVariadic && len(d.Params) != numIn) {
		return nil, errors.New("function arguments mismatch")
	}
	args := make([]reflect.Value, 0, len(d.Params))
	for i := range d.Params {
		var arg reflect.Value
		if isVariadic && i >= numIn-1 {
			arg = reflect.New(v.Type().In(numIn - 1).Elem())
		} else {
			arg = reflect.New(v.Type().In(i))
		}
		if err := json.Unmarshal(d.Params[i], arg.Interface()); err != nil {
			return nil, err
		}
		args = append(args, arg.Elem())
	}
	errorType := reflect.TypeOf((*error)(nil)).Elem()
	res := v.Call(args)
	switch len(res) {
	case 0:
		return nil, nil
	case 1:
		if res[0].Type().Implements(errorType) {
			if res[0].Interface() != nil {
				return nil, res[0].Interface().(error)
			}
			return nil, nil
		}
		return res[0].Interface(), nil
	case 2:
		if !res[1].Type().Implements(errorType) {
			return nil, errors.New("second return value must be an error")
		}
		if res[1].Interface() == nil {
			return res[0].Interface(), nil
		}
		return res[0].Interface(), res[1].Interface().(error)
	default:
		return nil, errors.New("unexpected number of return values")
	}
}

func (w *winWebView) Run() {
	var msg winMsg
	for {
		r, _, _ := getMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 || msg.message == wmQuit {
			return
		}
		root, _, _ := getAncestor.Call(msg.hwnd, gaRoot)
		if dlg, _, _ := isDialogMessageW.Call(root, uintptr(unsafe.Pointer(&msg))); dlg != 0 {
			continue
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = dispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (w *winWebView) Terminate() {
	_, _, _ = postQuitMessage.Call(0)
}

func (w *winWebView) Dispatch(f func()) {
	w.m.Lock()
	w.dispatchq = append(w.dispatchq, f)
	w.m.Unlock()
	if w.hwnd != 0 {
		_, _, _ = postWindowMessage.Call(w.hwnd, wmDispatch, 0, 0)
	}
}

func (w *winWebView) Destroy() {
	if w.hwnd != 0 {
		_, _, _ = postWindowMessage.Call(w.hwnd, wmClose, 0, 0)
	}
}

func (w *winWebView) Window() unsafe.Pointer {
	var ptr unsafe.Pointer
	_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&w.hwnd)), unsafe.Sizeof(ptr))
	return ptr
}

func (w *winWebView) SetTitle(title string) {
	t, err := windows.UTF16FromString(title)
	if err != nil {
		t, _ = windows.UTF16FromString("")
	}
	_, _, _ = setWindowTextW.Call(w.hwnd, uintptr(unsafe.Pointer(&t[0])))
}

func (w *winWebView) SetSize(width int, height int, hints webview.Hint) {
	style, _, _ := getWindowStyle.Call(w.hwnd, windowStyleIndex)
	if hints == webview.HintFixed {
		style &^= (wsThickFrame | wsMaximizeBox)
	} else {
		style |= (wsThickFrame | wsMaximizeBox)
	}
	_, _, _ = setWindowStyle.Call(w.hwnd, windowStyleIndex, style)

	switch hints {
	case webview.HintMax:
		w.maxsz = winPoint{x: int32(width), y: int32(height)}
	case webview.HintMin:
		w.minsz = winPoint{x: int32(width), y: int32(height)}
	default:
		r := windowRect{right: int32(width), bottom: int32(height)}
		_, _, _ = adjustWindowRect.Call(uintptr(unsafe.Pointer(&r)), styleOverlappedWindow, 0)
		_, _, _ = setWindowPos.Call(
			w.hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top),
			swpNoZOrder|swpNoActivate|swpNoMove|swpFrameChanged,
		)
		w.applyWebViewBounds()
	}
}

func (w *winWebView) Navigate(url string) {
	w.lastURL = url
	w.chromium.Navigate(url)
}

func (w *winWebView) SetHtml(html string) {
	w.chromium.NavigateToString(html)
}

func (w *winWebView) Init(js string) {
	w.chromium.Init(js)
}

func (w *winWebView) Eval(js string) {
	w.chromium.Eval(js)
}

func (w *winWebView) Bind(name string, f any) error {
	v := reflect.ValueOf(f)
	if v.Kind() != reflect.Func {
		return errors.New("only functions can be bound")
	}
	if v.Type().NumOut() > 2 {
		return errors.New("function may only return a value or a value+error")
	}
	w.m.Lock()
	w.bindings[name] = f
	w.m.Unlock()

	w.Init("(function() { var name = " + jsonStringLit(name) + ";" + `
		var RPC = window._rpc = (window._rpc || {nextSeq: 1});
		window[name] = function() {
		  var seq = RPC.nextSeq++;
		  var promise = new Promise(function(resolve, reject) {
			RPC[seq] = {
			  resolve: resolve,
			  reject: reject,
			};
		  });
		  window.external.invoke(JSON.stringify({
			id: seq,
			method: name,
			params: Array.prototype.slice.call(arguments),
		  }));
		  return promise;
		}
	})()`)
	return nil
}
