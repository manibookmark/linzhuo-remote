package linuxdesktop

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const clipboardPortal = "org.freedesktop.portal.Clipboard"

var clipboardTextFormats = []string{"text/plain;charset=utf-8", "text/plain", "UTF8_STRING"}

type portalClipboard struct {
	enabled bool // immutable once the session is opened
	mu      sync.Mutex
	seq     uint64
	mime    string
	own     bool
	text    string
}

func (s *PortalSession) requestClipboard(ctx context.Context) bool {
	if s.conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(s.owner), dbus.WithMatchObjectPath(portalPath),
		dbus.WithMatchInterface(clipboardPortal)) != nil {
		return false
	}
	return s.desktop.CallWithContext(ctx, clipboardPortal+".RequestClipboard", 0, s.path, options{}).Err == nil
}

func preferredTextFormat(formats []string) string {
	for _, preferred := range clipboardTextFormats {
		for _, format := range formats {
			if strings.EqualFold(format, preferred) {
				return format // SelectionRead needs the owner's exact spelling.
			}
		}
	}
	return ""
}

func (s *PortalSession) handleClipboardSignal(sig *dbus.Signal) {
	if sig.Sender != s.owner || sig.Path != portalPath || len(sig.Body) < 2 || sig.Body[0] != s.path {
		return
	}
	cb := &s.clipboard
	switch sig.Name {
	case clipboardPortal + ".SelectionOwnerChanged":
		props, ok := sig.Body[1].(options)
		if !ok {
			return
		}
		formats, _ := props["mime_types"].Value().([]string)
		own, _ := props["session_is_owner"].Value().(bool)
		cb.mu.Lock()
		// SetSelection already accounts for the session's own write.
		if !own || !cb.own {
			cb.seq++
		}
		cb.mime = preferredTextFormat(formats)
		cb.own = own
		cb.mu.Unlock()
	case clipboardPortal + ".SelectionTransfer":
		if !cb.enabled || len(sig.Body) != 3 {
			return
		}
		format, ok := sig.Body[1].(string)
		serial, serialOK := sig.Body[2].(uint32)
		if !ok || !serialOK {
			return
		}
		cb.mu.Lock()
		text := cb.text
		cb.mu.Unlock()
		go s.transferClipboard(serial, format, text)
	}
}

func (s *PortalSession) ClipboardEnabled() bool {
	return s.clipboard.enabled && s.conn.Context().Err() == nil
}

func (s *PortalSession) ClipboardSeq() uint64 {
	s.clipboard.mu.Lock()
	defer s.clipboard.mu.Unlock()
	return s.clipboard.seq
}

func (s *PortalSession) ReadClipboardText(ctx context.Context, maxBytes int) ([]byte, error) {
	if !s.ClipboardEnabled() {
		return nil, errors.New("系统未授权此共享会话读取剪贴板")
	}
	cb := &s.clipboard
	cb.mu.Lock()
	format, own, text := cb.mime, cb.own, cb.text
	cb.mu.Unlock()
	if own {
		return []byte(text), nil
	}
	if format == "" {
		return nil, nil
	}
	file, err := s.clipboardFD(ctx, "SelectionRead", format)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	// The caller validates both length and encoding.
	return io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
}

func (s *PortalSession) WriteClipboardText(ctx context.Context, text string) error {
	if !s.ClipboardEnabled() {
		return errors.New("系统未授权此共享会话写入剪贴板")
	}
	cb := &s.clipboard
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if err := s.desktop.CallWithContext(ctx, clipboardPortal+".SetSelection", 0, s.path,
		options{"mime_types": dbus.MakeVariant(clipboardTextFormats)}).Err; err != nil {
		return err
	}
	cb.text, cb.mime, cb.own = text, clipboardTextFormats[0], true
	cb.seq++
	return nil
}

func (s *PortalSession) clipboardFD(ctx context.Context, method string, arg any) (*os.File, error) {
	var fd dbus.UnixFD
	if err := s.desktop.CallWithContext(ctx, clipboardPortal+"."+method, 0, s.path, arg).Store(&fd); err != nil {
		return nil, err
	}
	unix.CloseOnExec(int(fd))
	// A polled pipe can be interrupted by context cancellation or a deadline.
	if err := unix.SetNonblock(int(fd), true); err != nil {
		_ = unix.Close(int(fd))
		return nil, err
	}
	return os.NewFile(uintptr(fd), "portal-clipboard"), nil
}

func (s *PortalSession) transferClipboard(serial uint32, format, text string) {
	ctx, cancel := context.WithTimeout(s.conn.Context(), 2*time.Second)
	defer cancel()
	success := false
	if preferredTextFormat([]string{format}) != "" {
		if file, err := s.clipboardFD(ctx, "SelectionWrite", serial); err == nil {
			stop := context.AfterFunc(ctx, func() { _ = file.Close() })
			_, err = file.WriteString(text)
			stop()
			success = file.Close() == nil && err == nil
		}
	}
	// Even a timed-out transfer needs a negative acknowledgement.
	done, finish := context.WithTimeout(s.conn.Context(), time.Second)
	defer finish()
	s.desktop.CallWithContext(done, clipboardPortal+".SelectionWriteDone", 0, s.path, serial, success)
}
