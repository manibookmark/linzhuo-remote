//go:build windows

package main

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	webview "github.com/jchv/go-webview2"
)

func TestEnsureWebViewBrowserArgs(t *testing.T) {
	t.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--lang=zh-CN")
	ensureWebViewBrowserArgs()
	got := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	for _, want := range []string{
		"--lang=zh-CN",
		"--use-fake-ui-for-media-stream",
		"--disable-features=CalculateNativeWinOcclusion",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing flag %q in %q", want, got)
		}
	}
	// Calling twice must be idempotent.
	ensureWebViewBrowserArgs()
	if again := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); again != got {
		t.Fatalf("duplicate flags appended: %q vs %q", again, got)
	}
}

func TestProcessFailedKindName(t *testing.T) {
	if got := processFailedKindName(6); got != "GpuProcessExited" {
		t.Fatalf("kind 6 = %q, want GpuProcessExited", got)
	}
	if got := processFailedKindName(1); got != "RenderProcessExited" {
		t.Fatalf("kind 1 = %q, want RenderProcessExited", got)
	}
}

func TestMaximizedClientRect(t *testing.T) {
	// Secondary monitor to the right (1920..3840) with visible taskbar
	monRight := windowRect{left: 1920, top: 0, right: 3840, bottom: 1080}
	workRight := windowRect{left: 1920, top: 0, right: 3840, bottom: 1040}
	proposedRight := windowRect{left: 1912, top: -8, right: 3848, bottom: 1048}
	got, ok := maximizedClientRect(proposedRight, workRight, monRight, -1)
	if !ok || got != workRight {
		t.Fatalf("secondary monitor: got=(%+v, %v), want=(%+v, true)", got, ok, workRight)
	}

	// Secondary monitor to the left (negative coordinates) without taskbar (work == monitor)
	monLeft := windowRect{left: -2560, top: 0, right: 0, bottom: 1440}
	proposedLeft := windowRect{left: -2571, top: -11, right: 11, bottom: 1451}
	got, ok = maximizedClientRect(proposedLeft, monLeft, monLeft, -1)
	wantLeft := windowRect{left: -2560, top: 0, right: 0, bottom: 1439}
	if !ok || got != wantLeft {
		t.Fatalf("taskbar-less monitor: got=(%+v, %v), want=(%+v, true)", got, ok, wantLeft)
	}

	// Auto-hide taskbar on left edge -> inset left by 1px
	monPrimary := windowRect{left: 0, top: 0, right: 1920, bottom: 1080}
	proposedPrimary := windowRect{left: -8, top: -8, right: 1928, bottom: 1088}
	got, ok = maximizedClientRect(proposedPrimary, monPrimary, monPrimary, abeLeft)
	wantPrimary := windowRect{left: 1, top: 0, right: 1920, bottom: 1080}
	if !ok || got != wantPrimary {
		t.Fatalf("auto-hide left taskbar: got=(%+v, %v), want=(%+v, true)", got, ok, wantPrimary)
	}

	// Non-maximized restoration rect must not be clamped
	restoredNormal := windowRect{left: 100, top: 100, right: 1000, bottom: 700}
	if _, ok := maximizedClientRect(restoredNormal, workRight, monRight, -1); ok {
		t.Fatal("normal restored rect should not be clamped as maximized")
	}
}

func TestWinWebViewLifecycle(t *testing.T) {
	if os.Getenv("LINZHUO_LIVE_WEBVIEW_TEST") != "1" {
		t.Skip("set LINZHUO_LIVE_WEBVIEW_TEST=1 to run live Win11 WebView2 lifecycle smoke test")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ensureWebViewBrowserArgs()
	wv := newWinWebView(webview.WebViewOptions{
		DataPath: t.TempDir(),
		WindowOptions: webview.WindowOptions{
			Title:  "Linzhuo Win11 WebView2 Smoke",
			Width:  640,
			Height: 480,
		},
	})
	if wv == nil {
		t.Fatal("newWinWebView returned nil")
	}
	w, ok := wv.(*winWebView)
	if !ok {
		t.Fatalf("unexpected type %T", wv)
	}
	hwnd := w.hwnd
	if hwnd == 0 || uintptr(w.Window()) != hwnd {
		t.Fatalf("hwnd mismatch: hwnd=0x%x Window()=0x%x", hwnd, uintptr(w.Window()))
	}
	if w.controller == nil || w.coreWebView == 0 || w.processFailedHandler == nil {
		t.Fatalf("WebView2 COM hooks incomplete: controller=%v coreWebView=0x%x handler=%v",
			w.controller != nil, w.coreWebView, w.processFailedHandler != nil)
	}
	if st, _, _ := getWindowStyle.Call(hwnd, windowStyleIndex); (st & wsClipChildren) == 0 {
		t.Fatalf("expected WS_CLIPCHILDREN on main HWND style=0x%x", st)
	}
	if err := installWindowFrame(wv); err != nil {
		t.Fatalf("installWindowFrame failed: %v", err)
	}
	defer removeTrayIcon(hwnd)

	wv.SetHtml("<html><body style='background:#182030;color:#fff'>ok</body></html>")

	errCh := make(chan string, 1)
	fail := func(msg string) {
		select {
		case errCh <- msg:
		default:
		}
		w.Destroy()
	}

	go func() {
		runOnUI := func(fn func()) {
			done := make(chan struct{})
			w.Dispatch(func() {
				defer close(done)
				fn()
			})
			<-done
		}

		// 1. Maximize
		runOnUI(func() {
			const swMaximize = 3
			_, _, _ = showNativeWindow.Call(hwnd, swMaximize)
		})
		time.Sleep(250 * time.Millisecond)

		var maxW, maxH int32
		runOnUI(func() {
			if !maximized(hwnd) {
				fail("window did not enter maximized state")
				return
			}
			b, err := w.controller.GetBounds()
			if err != nil || b == nil {
				fail("GetBounds failed when maximized")
				return
			}
			maxW = b.Right - b.Left
			maxH = b.Bottom - b.Top
			if maxW <= 0 || maxH <= 0 || !w.visible {
				fail("invalid bounds or visibility when maximized")
			}
		})

		// 2. Minimize to taskbar
		runOnUI(func() {
			const swMinimize = 6
			_, _, _ = showNativeWindow.Call(hwnd, swMinimize)
		})
		time.Sleep(250 * time.Millisecond)

		runOnUI(func() {
			if !w.minimized || w.visible {
				fail("expected minimized=true and visible=false after SW_MINIMIZE")
				return
			}
			b, err := w.controller.GetBounds()
			if err != nil || b == nil {
				fail("GetBounds failed while minimized")
				return
			}
			if b.Right-b.Left <= 0 || b.Bottom-b.Top <= 0 {
				fail("WebView2 bounds collapsed to 0x0 on minimize")
			}
		})

		// 3. Restore back from taskbar (wait for all 3 async DComp recovery passes to finish)
		runOnUI(func() {
			_, _, _ = showNativeWindow.Call(hwnd, swRestore)
		})
		time.Sleep(500 * time.Millisecond)

		runOnUI(func() {
			if w.minimized || !w.visible {
				fail("expected minimized=false and visible=true after SW_RESTORE")
				return
			}
			b, err := w.controller.GetBounds()
			if err != nil || b == nil {
				fail("GetBounds failed after restore")
				return
			}
			if b.Right-b.Left != maxW || b.Bottom-b.Top != maxH {
				fail("restored bounds did not match maximized bounds")
			}
		})

		w.Destroy()
	}()

	wv.Run()

	select {
	case msg := <-errCh:
		t.Fatal(msg)
	default:
	}
	if getWinWebView(hwnd) != nil || w.coreWebView != 0 || w.processFailedHandler != nil {
		t.Fatalf("WebView2 cleanup incomplete after Destroy: map=%v core=0x%x handler=%v",
			getWinWebView(hwnd) != nil, w.coreWebView, w.processFailedHandler != nil)
	}
}
