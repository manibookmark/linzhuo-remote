package linuxdesktop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const (
	portalName         = "org.freedesktop.portal.Desktop"
	portalPath         = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	remoteDesktop      = "org.freedesktop.portal.RemoteDesktop"
	screenCast         = "org.freedesktop.portal.ScreenCast"
	requestResponse    = "org.freedesktop.portal.Request.Response"
	sessionClosed      = "org.freedesktop.portal.Session.Closed"
	dbusDaemon         = "org.freedesktop.DBus"
	keyboardAndPointer = uint32(3)
)

type options = map[string]dbus.Variant

// PortalSession owns a private bus connection, one portal-provided stream and
// the keyboard/pointer grant associated with it. Closing the connection also
// releases pending requests (including a picker that the user hasn't answered).
type PortalSession struct {
	conn          *dbus.Conn
	desktop       dbus.BusObject
	owner         string
	version       uint32 // RemoteDesktop interface version
	path          dbus.ObjectPath
	signals       chan *dbus.Signal
	eis           *eisInput
	clipboard     portalClipboard
	NodeID        uint32
	Serial        uint64
	Width, Height int // compositor coordinates for absolute input
}

func OpenPortal(ctx context.Context) (*PortalSession, error) {
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("无法连接桌面 D-Bus 会话：%w", err)
	}
	s := &PortalSession{conn: conn, signals: make(chan *dbus.Signal, 16)}
	if err := s.open(ctx); err != nil {
		s.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("Wayland 桌面共享未开启：%w", err)
	}
	go func() {
		for sig := range s.signals {
			if s.revoked(sig) {
				s.Close()
				return
			}
			s.handleClipboardSignal(sig)
		}
	}()
	return s, nil
}

func (s *PortalSession) open(ctx context.Context) error {
	if !s.conn.SupportsUnixFDs() {
		return errors.New("桌面 D-Bus 无法传递 PipeWire 文件描述符")
	}
	// Query the well-known name to activate the portal, then pin this session
	// and all its responses to that specific service instance.
	desktop := s.conn.Object(portalName, portalPath)
	var available dbus.Variant
	if err := desktop.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, remoteDesktop, "AvailableDeviceTypes").Store(&available); err != nil {
		return fmt.Errorf("桌面需要提供 XDG RemoteDesktop 和 ScreenCast 接口：%w", err)
	}
	devices, _ := available.Value().(uint32)
	if devices&keyboardAndPointer != keyboardAndPointer {
		return errors.New("当前桌面门户未提供键盘和鼠标控制")
	}
	if err := s.conn.BusObject().CallWithContext(ctx, dbusDaemon+".GetNameOwner", 0, portalName).Store(&s.owner); err != nil {
		return err
	}
	s.desktop = s.conn.Object(s.owner, portalPath)
	s.conn.Signal(s.signals)
	for _, rule := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(s.owner), dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")},
		{dbus.WithMatchSender(s.owner), dbus.WithMatchInterface("org.freedesktop.portal.Session"), dbus.WithMatchMember("Closed")},
		{dbus.WithMatchSender(dbusDaemon), dbus.WithMatchInterface(dbusDaemon), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, portalName)},
	} {
		if err := s.conn.AddMatchSignalContext(ctx, rule...); err != nil {
			return err
		}
	}
	created, err := s.request(ctx, remoteDesktop+".CreateSession", options{"session_handle_token": dbus.MakeVariant(rand.Text())})
	if err != nil {
		return err
	}
	// The original portal API returns session_handle as a string.
	switch path := created["session_handle"].Value().(type) {
	case string:
		s.path = dbus.ObjectPath(path)
	case dbus.ObjectPath:
		s.path = path
	}
	if !s.path.IsValid() || s.path == "/" {
		return errors.New("桌面门户未返回有效会话")
	}
	var version dbus.Variant
	if s.desktop.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, remoteDesktop, "version").Store(&version) == nil {
		s.version, _ = version.Value().(uint32)
	}
	devicesOpts := options{"types": dbus.MakeVariant(keyboardAndPointer)}
	restorePath := ""
	if s.version >= 2 {
		restorePath = portalRestorePath()
		if restorePath != "" {
			devicesOpts["persist_mode"] = dbus.MakeVariant(uint32(2))
			if token := takePortalRestoreToken(restorePath); token != "" {
				devicesOpts["restore_token"] = dbus.MakeVariant(token)
			}
		}
	}
	if _, err = s.request(ctx, remoteDesktop+".SelectDevices", devicesOpts, s.path); err != nil {
		return err
	}
	sources := options{"types": dbus.MakeVariant(uint32(1)), "multiple": dbus.MakeVariant(false)}
	var modes dbus.Variant
	if s.desktop.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, screenCast, "AvailableCursorModes").Store(&modes) == nil {
		if bits, ok := modes.Value().(uint32); ok && bits&2 != 0 {
			sources["cursor_mode"] = dbus.MakeVariant(uint32(2))
		}
	}
	if _, err = s.request(ctx, screenCast+".SelectSources", sources, s.path); err != nil {
		return err
	}
	clipboardRequested := s.requestClipboard(ctx)
	grants, err := s.request(ctx, remoteDesktop+".Start", options{}, s.path, "")
	if err != nil {
		return err
	}
	mapping, err := s.readGrant(grants)
	if err != nil {
		return err
	}
	if token, _ := grants["restore_token"].Value().(string); restorePath != "" && token != "" {
		if err := savePortalRestoreToken(restorePath, token); err != nil {
			log.Printf("[portal] 无法保存系统共享授权，下次开启被控时可能需要重新确认：%v", err)
		}
	}
	clipboardGranted, _ := grants["clipboard_enabled"].Value().(bool)
	s.clipboard.enabled = clipboardRequested && clipboardGranted
	return s.openEIS(ctx, mapping)
}

func (s *PortalSession) readGrant(result options) (string, error) {
	devices, _ := result["devices"].Value().(uint32)
	if devices&keyboardAndPointer != keyboardAndPointer {
		return "", errors.New("此次共享需要在系统对话框中允许键盘和鼠标控制")
	}
	// godbus decodes a D-Bus struct as []any. Keep the nested property
	// variants as received so tuple signatures survive unpacking.
	streams, ok := result["streams"].Value().([][]any)
	if !ok || len(streams) != 1 || len(streams[0]) != 2 {
		return "", errors.New("桌面门户未返回单个可用的屏幕共享流")
	}
	node, nodeOK := streams[0][0].(uint32)
	props, propsOK := streams[0][1].(options)
	if !nodeOK || !propsOK {
		return "", errors.New("桌面门户返回的视频节点无效")
	}
	size, ok := props["size"]
	var geometry struct{ Width, Height int32 }
	if !ok || size.Signature().String() != "(ii)" || size.Store(&geometry) != nil || geometry.Width < 1 || geometry.Height < 1 {
		return "", errors.New("桌面门户未提供显示器坐标，无法定位远程指针")
	}
	s.Width, s.Height = int(geometry.Width), int(geometry.Height)
	s.NodeID = node
	s.Serial, _ = props["pipewire-serial"].Value().(uint64)
	mapping, _ := props["mapping_id"].Value().(string)
	return mapping, nil
}

func (s *PortalSession) request(ctx context.Context, method string, opts options, args ...any) (options, error) {
	opts["handle_token"] = dbus.MakeVariant(rand.Text())
	var handle dbus.ObjectPath
	if err := s.desktop.CallWithContext(ctx, method, 0, append(args, opts)...).Store(&handle); err != nil {
		return nil, fmt.Errorf("%s：%w", method, err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case sig, ok := <-s.signals:
			if !ok || s.revoked(sig) {
				return nil, errors.New("桌面共享授权已结束")
			}
			if sig.Sender != s.owner || sig.Name != requestResponse || sig.Path != handle {
				// The compositor may announce the initial clipboard formats
				// before the RemoteDesktop.Start response reaches us.
				s.handleClipboardSignal(sig)
				continue
			}
			if len(sig.Body) != 2 {
				return nil, errors.New("桌面门户返回了无效的授权结果")
			}
			code, codeOK := sig.Body[0].(uint32)
			result, resultOK := sig.Body[1].(options)
			if !codeOK || !resultOK {
				return nil, errors.New("无法读取桌面门户的授权结果")
			}
			switch code {
			case 0:
				return result, nil
			case 1:
				return nil, errors.New("用户已取消系统桌面共享授权")
			default:
				return nil, fmt.Errorf("桌面门户拒绝了 %s（%d）", method, code)
			}
		}
	}
}

func (s *PortalSession) revoked(sig *dbus.Signal) bool {
	if sig.Name == sessionClosed {
		return sig.Sender == s.owner && sig.Path == s.path
	}
	return sig.Sender == dbusDaemon && sig.Name == dbusDaemon+".NameOwnerChanged" &&
		len(sig.Body) == 3 && sig.Body[0] == portalName && sig.Body[1] == s.owner
}

func (s *PortalSession) Done() <-chan struct{} { return s.conn.Context().Done() }
func (s *PortalSession) Close()                { _ = s.conn.Close() }

func (s *PortalSession) OpenPipeWireRemote(ctx context.Context) (*os.File, error) {
	var fd dbus.UnixFD
	if err := s.desktop.CallWithContext(ctx, screenCast+".OpenPipeWireRemote", 0, s.path, options{}).Store(&fd); err != nil {
		return nil, err
	}
	unix.CloseOnExec(int(fd))
	return os.NewFile(uintptr(fd), "portal-pipewire"), nil
}

func (s *PortalSession) notify(ctx context.Context, event string, values ...any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	args := append([]any{s.path, options{}}, values...)
	return s.desktop.CallWithContext(ctx, remoteDesktop+".Notify"+event, 0, args...).Err
}

func buttonState(down bool) uint32 {
	if down {
		return 1
	}
	return 0
}

func (s *PortalSession) Key(ctx context.Context, code int32, down bool) error {
	if s.eis != nil {
		return s.eis.send(ctx, "K", code, buttonState(down))
	}
	return s.notify(ctx, "KeyboardKeycode", code, buttonState(down))
}
func (s *PortalSession) Button(ctx context.Context, code int32, down bool) error {
	if s.eis != nil {
		return s.eis.send(ctx, "B", code, buttonState(down))
	}
	return s.notify(ctx, "PointerButton", code, buttonState(down))
}
func (s *PortalSession) MoveNormalized(ctx context.Context, x, y float64) error {
	if s.eis != nil {
		return s.eis.send(ctx, "M", x, y)
	}
	return s.notify(ctx, "PointerMotionAbsolute", s.NodeID, x*float64(s.Width-1), y*float64(s.Height-1))
}
func (s *PortalSession) Scroll(ctx context.Context, dx, dy float64) error {
	if s.eis != nil {
		return s.eis.send(ctx, "S", dx, dy)
	}
	return s.notify(ctx, "PointerAxis", dx, dy)
}
