package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

func TestBrowserPortal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if os.Getenv("LINZHUO_TEST_PRIVATE_BUS") == "" {
		launcher, err := exec.LookPath("dbus-run-session")
		if err != nil {
			t.Skip("requires dbus-run-session")
		}
		cmd := exec.CommandContext(ctx, launcher, "--", os.Args[0], "-test.run=^TestBrowserPortal$", "-test.v")
		cmd.Env = append(cmd.Environ(), "LINZHUO_TEST_PRIVATE_BUS=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private bus: %v\n%s", err, output)
		}
		return
	}
	srv, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	const portal = "org.freedesktop.portal.Desktop"
	const request = dbus.ObjectPath("/org/freedesktop/portal/desktop/request/test")
	const content = "<title>browser test</title>"
	result := make(chan uint32, 1)
	opened := make(chan struct{}, 1)
	if err := srv.ExportMethodTable(map[string]any{
		"OpenFile": func(parent string, fd dbus.UnixFD, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			file := os.NewFile(uintptr(fd), "from-launcher")
			defer file.Close()
			flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFL, 0)
			data, readErr := io.ReadAll(file)
			if err != nil || readErr != nil || flags&unix.O_ACCMODE != unix.O_RDONLY ||
				string(data) != content || options["writable"].Value() != false {
				t.Error("portal did not receive the bootstrap page as a read-only FD")
			}
			opened <- struct{}{}
			if code := <-result; code != 99 {
				_ = srv.Emit(request, "org.freedesktop.portal.Request.Response", code, map[string]dbus.Variant{})
			}
			return request, nil
		},
	}, "/org/freedesktop/portal/desktop", "org.freedesktop.portal.OpenURI"); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.RequestName(portal, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(t.TempDir(), "launch.html")
	if err := os.WriteFile(page, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, code := range []uint32{0, 1, 2} {
		result <- code
		err := openPageViaPortal(ctx, page)
		if (err != nil) != (code == 2) {
			t.Fatalf("portal response %d: %v", code, err)
		}
		select {
		case <-opened:
		case <-ctx.Done():
			t.Fatal("no portal request")
		}
	}
	waiting, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	result <- 99 // The chooser stays open without a response.
	go func() { done <- openPageViaPortal(waiting, page) }()
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("no portal request")
	}
	stop()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("pending chooser should stop on exit")
		}
	case <-ctx.Done():
		t.Fatal("pending chooser blocked exit")
	}
}
