package linuxdesktop

import (
	"context"
	"os"
	"testing"

	"github.com/godbus/dbus/v5"
)

// Fixture for TestPortalSession. Exercise the signal signatures and transfer
// data through real D-Bus Unix FDs in both directions, including exact MIME case.
func clipboardPortalFixture(t *testing.T, srv *dbus.Conn, path dbus.ObjectPath, export func(string, map[string]any)) func(*testing.T, context.Context, *PortalSession) {
	t.Helper()
	sample := "桌面🙂\n第二行"
	makeFile := func() *os.File {
		f, err := os.CreateTemp(t.TempDir(), "clipboard")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	fromHost, toHost := makeFile(), makeFile()
	if _, err := fromHost.WriteAt([]byte(sample), 0); err != nil {
		t.Fatal(err)
	}
	const format = "text/plain;charset=UTF-8"
	const serial = uint32(51)
	done := make(chan bool, 1)
	export(clipboardPortal, map[string]any{
		"RequestClipboard": func(p dbus.ObjectPath, opts options) *dbus.Error {
			if p != path {
				return dbus.MakeFailedError(os.ErrInvalid)
			}
			return nil
		},
		"SelectionRead": func(p dbus.ObjectPath, mime string) (dbus.UnixFD, *dbus.Error) {
			if p != path || mime != format {
				return 0, dbus.MakeFailedError(os.ErrInvalid)
			}
			return dbus.UnixFD(fromHost.Fd()), nil
		},
		"SetSelection": func(p dbus.ObjectPath, opts options) *dbus.Error {
			formats, _ := opts["mime_types"].Value().([]string)
			if p != path || preferredTextFormat(formats) == "" {
				return dbus.MakeFailedError(os.ErrInvalid)
			}
			return nil
		},
		"SelectionWrite": func(p dbus.ObjectPath, id uint32) (dbus.UnixFD, *dbus.Error) {
			if p != path || id != serial {
				return 0, dbus.MakeFailedError(os.ErrInvalid)
			}
			return dbus.UnixFD(toHost.Fd()), nil
		},
		"SelectionWriteDone": func(p dbus.ObjectPath, id uint32, success bool) *dbus.Error {
			done <- p == path && id == serial && success
			return nil
		},
	})
	return func(t *testing.T, ctx context.Context, s *PortalSession) {
		t.Helper()
		if s.ClipboardSeq() == 0 {
			t.Fatal("missed SelectionOwnerChanged before Start returned")
		}
		data, err := s.ReadClipboardText(ctx, 1024)
		if err != nil || string(data) != sample {
			t.Fatalf("SelectionRead = %q, %v", data, err)
		}
		const pasted = "Mac → Ubuntu\n"
		if err := s.WriteClipboardText(ctx, pasted); err != nil {
			t.Fatal(err)
		}
		if err := srv.Emit(portalPath, clipboardPortal+".SelectionTransfer", path, format, serial); err != nil {
			t.Fatal(err)
		}
		select {
		case success := <-done:
			if !success {
				t.Fatal("SelectionWriteDone reported failure")
			}
		case <-ctx.Done():
			t.Fatal("no SelectionWriteDone")
		}
		got := make([]byte, len(pasted))
		if _, err := toHost.ReadAt(got, 0); err != nil || string(got) != pasted {
			t.Fatalf("SelectionWrite = %q, %v", got, err)
		}
	}
}
