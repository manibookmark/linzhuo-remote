package linuxdesktop

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// Exercise the actual D-Bus wire formats and Unix FD transfer on a private
// bus. These tests never open a real desktop picker or send real input.
func TestPortalSession(t *testing.T) {
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("requires dbus-daemon")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, daemon, "--session", "--nofork", "--print-address=1",
		"--address=unix:path="+filepath.Join(t.TempDir(), "bus"))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		t.Fatal("private D-Bus daemon did not start", scanner.Err())
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", scanner.Text())
	srv, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	const session = dbus.ObjectPath("/org/freedesktop/portal/desktop/session/test")
	verdict := make(chan uint32, 1)
	started := make(chan struct{}, 1)
	optsOK := make(chan bool, 2)
	export := func(iface string, methods map[string]any) {
		t.Helper()
		if err := srv.ExportMethodTable(methods, portalPath, iface); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(opts options, status uint32, data options) (dbus.ObjectPath, *dbus.Error) {
		handle := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + opts["handle_token"].Value().(string))
		if err := srv.Emit(handle, requestResponse, status, data); err != nil {
			return "/", dbus.MakeFailedError(err)
		}
		return handle, nil
	}
	type stream struct {
		Node  uint32
		Props options
	}
	size := struct{ W, H int32 }{1920, 1080}
	results := options{"devices": dbus.MakeVariant(keyboardAndPointer), "streams": dbus.MakeVariant([]stream{
		{42, options{"size": dbus.MakeVariant(size), "pipewire-serial": dbus.MakeVariant(uint64(123))}},
	})}
	input := make(chan bool, 1)
	export("org.freedesktop.DBus.Properties", map[string]any{"Get": func(iface, prop string) (dbus.Variant, *dbus.Error) {
		return dbus.MakeVariant(uint32(3)), nil
	}})
	export(remoteDesktop, map[string]any{
		"CreateSession": func(opts options) (dbus.ObjectPath, *dbus.Error) {
			return reply(opts, 0, options{"session_handle": dbus.MakeVariant(string(session))})
		},
		"SelectDevices": func(path dbus.ObjectPath, opts options) (dbus.ObjectPath, *dbus.Error) {
			optsOK <- path == session && opts["types"].Value() == keyboardAndPointer
			return reply(opts, 0, options{})
		},
		"Start": func(path dbus.ObjectPath, parent string, opts options) (dbus.ObjectPath, *dbus.Error) {
			started <- struct{}{}
			select {
			case code := <-verdict:
				return reply(opts, code, results)
			case <-ctx.Done():
				return "/", dbus.MakeFailedError(ctx.Err())
			}
		},
		"NotifyPointerMotionAbsolute": func(path dbus.ObjectPath, opts options, node uint32, x, y float64) *dbus.Error {
			input <- path == session && node == 42 && x == 10.0 && y == 20.0
			return nil
		},
	})
	fd, err := os.CreateTemp(t.TempDir(), "pipewire-test")
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	if _, err := fd.WriteAt([]byte("test remote"), 0); err != nil {
		t.Fatal(err)
	}
	export(screenCast, map[string]any{
		"SelectSources": func(path dbus.ObjectPath, opts options) (dbus.ObjectPath, *dbus.Error) {
			optsOK <- path == session && opts["types"].Value() == uint32(1) && opts["multiple"].Value() == false
			return reply(opts, 0, options{})
		},
		"OpenPipeWireRemote": func(path dbus.ObjectPath, opts options) (dbus.UnixFD, *dbus.Error) { return dbus.UnixFD(fd.Fd()), nil },
	})
	if _, err := srv.RequestName(portalName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		verdict uint32
	}{{"approved", 0}, {"denied", 1}} {
		if !t.Run(tc.name, func(t *testing.T) {
			verdict <- tc.verdict
			s, err := OpenPortal(ctx)
			if tc.verdict != 0 && (s != nil || err == nil) {
				t.Fatal("accepted denied session")
			}
			if tc.verdict == 0 && err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("picker did not start")
			}
			if !<-optsOK || !<-optsOK {
				t.Fatal("incorrect permission request")
			}
			if s == nil {
				return
			}
			defer s.Close()
			if s.Width != 1920 || s.Height != 1080 || s.Serial != 123 {
				t.Fatalf("invalid stream geometry or serial: %dx%d #%d", s.Width, s.Height, s.Serial)
			}
			remote, err := s.OpenPipeWireRemote(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Close()
			data, err := io.ReadAll(remote)
			if err != nil || string(data) != "test remote" {
				t.Fatal("failed to transfer remote FD", err)
			}
			if err := s.MoveNormalized(ctx, 10.0/1919, 20.0/1079); err != nil || !<-input {
				t.Fatal("failed to send absolute pointer position", err)
			}
			if err := srv.Emit(session, sessionClosed, options{}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-s.Done():
			case <-ctx.Done():
				t.Fatal("portal revocation did not close session")
			}
		}) {
			return
		}
	}
	t.Run("cancel picker", func(t *testing.T) {
		openCtx, stop := context.WithCancel(ctx)
		defer stop()
		done := make(chan error, 1)
		go func() { _, err := OpenPortal(openCtx); done <- err }()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("picker did not start")
		}
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel picker: %v", err)
		}
		verdict <- 1
	})
}
