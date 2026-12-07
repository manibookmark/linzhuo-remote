package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"lanremote/internal/viewer"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	launchURL, _, stop, err := viewer.StartDesktop(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer stop()
	fmt.Printf("请在本机支持 WebRTC 和 H.264 的浏览器中打开：\n%s\n请保留此终端，按 Ctrl+C 可退出邻桌并停止共享。\n", launchURL)
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		page, err := openBrowser(ctx, launchURL)
		if err == nil {
			defer os.Remove(page)
		} else {
			fmt.Fprintln(os.Stderr, "无法自动打开浏览器，请手动打开上面的本机地址。")
		}
	}
	<-ctx.Done()
}

func openBrowser(ctx context.Context, launchURL string) (string, error) {
	// Only the private bootstrap page contains the local sharing key.
	page, err := os.CreateTemp("", "linzhuo-*.html")
	if err != nil {
		return "", err
	}
	name := page.Name()
	target := html.EscapeString(launchURL)
	_, err = fmt.Fprintf(page, `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=%s"><a href="%s">打开邻桌</a>`, target, target)
	closeErr := page.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	go func() {
		if err := openPageViaPortal(ctx, name); err == nil || ctx.Err() != nil {
			return
		}
		cmd := exec.Command("xdg-open", name)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Run(); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "无法自动打开浏览器，请手动打开终端显示的本机地址。")
		}
	}()
	return name, nil
}

func openPageViaPortal(ctx context.Context, name string) error {
	// A confined browser may have a private /tmp. OpenFile exports just this
	// document to the selected application via a read-only descriptor.
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	if !conn.SupportsUnixFDs() {
		return errors.New("desktop bus does not support Unix file descriptors")
	}
	const portal = "org.freedesktop.portal.Desktop"
	const response = "org.freedesktop.portal.Request.Response"
	notices := make(chan *dbus.Signal, 8)
	conn.Signal(notices)
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := conn.AddMatchSignalContext(callCtx, dbus.WithMatchSender(portal),
		dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")); err != nil {
		return err
	}
	var request dbus.ObjectPath
	desktop := conn.Object(portal, "/org/freedesktop/portal/desktop")
	options := map[string]dbus.Variant{"writable": dbus.MakeVariant(false)}
	if err := desktop.CallWithContext(callCtx, "org.freedesktop.portal.OpenURI.OpenFile", 0,
		"", dbus.UnixFD(file.Fd()), options).Store(&request); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case notice, ok := <-notices:
			if !ok {
				return errors.New("desktop portal disconnected")
			}
			if notice.Path != request || notice.Name != response {
				continue
			}
			if len(notice.Body) > 0 {
				switch notice.Body[0] {
				case uint32(0), uint32(1):
					// The URI opened or the user cancelled the app chooser.
					return nil
				}
			}
			return errors.New("desktop portal could not open the browser")
		}
	}
}
