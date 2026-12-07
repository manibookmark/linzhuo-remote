package linuxdesktop

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

//go:embed eis.py
var eisHelper string

// The helper loads the desktop's libei at runtime. The Go executable itself
// remains static, including on systems using musl or without a Wayland stack.
type eisInput struct {
	mu           sync.Mutex
	conn         net.Conn
	closeSession func()
}

func (s *PortalSession) openEIS(ctx context.Context, mapping string) error {
	if mapping == "" {
		return nil
	}
	var version dbus.Variant
	if err := s.desktop.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, remoteDesktop, "version").Store(&version); err != nil {
		return ctx.Err()
	}
	if v, _ := version.Value().(uint32); v < 2 {
		return nil
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		log.Print("[portal] Python 3 unavailable, using portal Notify for input")
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	err = exec.CommandContext(probe, python, "-I", "-S", "-c", eisHelper, "--probe").Run()
	cancel()
	if err != nil {
		log.Print("[portal] libei with mapping support unavailable, using portal Notify for input")
		return ctx.Err()
	}
	var fd dbus.UnixFD
	if err := s.desktop.CallWithContext(ctx, remoteDesktop+".ConnectToEIS", 0, s.path, options{}).Store(&fd); err != nil {
		var busErr dbus.Error
		if errors.As(err, &busErr) && (busErr.Name == "org.freedesktop.DBus.Error.UnknownMethod" || busErr.Name == "org.freedesktop.portal.Error.NotSupported") {
			return nil
		}
		return fmt.Errorf("连接桌面输入门户失败：%w", err)
	}
	// After a successful ConnectToEIS the portal rejects all legacy Notify
	// methods. A setup failure must terminate this grant.
	unix.CloseOnExec(int(fd))
	grant := os.NewFile(uintptr(fd), "portal-eis")
	defer grant.Close()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	remote := os.NewFile(uintptr(pair[1]), "libei-commands")
	defer remote.Close()
	local := os.NewFile(uintptr(pair[0]), "libei-controller")
	conn, err := net.FileConn(local)
	_ = local.Close()
	if err != nil {
		return err
	}
	cmd := exec.Command(python, "-I", "-S", "-c", eisHelper, "--serve", mapping)
	cmd.Stdin = remote
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{grant}
	if err := cmd.Start(); err != nil {
		_ = conn.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-s.Done():
			// EOF lets the helper release held keys/buttons. Bound the wait if
			// the desktop's shared library stops dispatching events.
			_ = conn.Close()
			select {
			case <-done:
			case <-time.After(time.Second):
				_ = cmd.Process.Kill()
			}
		}
	}()
	input := &eisInput{conn: conn, closeSession: s.Close}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	if err := input.expect("READY"); err != nil {
		_ = conn.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		close(done)
		return fmt.Errorf("无法匹配共享屏幕的 libei 键鼠设备：%w", err)
	}
	s.eis = input
	go func() {
		_ = cmd.Wait()
		close(done)
		_ = conn.Close()
		s.Close()
	}()
	return nil
}

func (e *eisInput) expect(want string) error {
	var packet [256]byte
	n, err := e.conn.Read(packet[:])
	if err != nil {
		return err
	}
	if string(packet[:n]) != want {
		return fmt.Errorf("libei: %s", packet[:n])
	}
	return nil
}

func (e *eisInput) send(ctx context.Context, kind string, a, b any) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = e.conn.SetDeadline(deadline)
	_, err := fmt.Fprintf(e.conn, "%s %v %v", kind, a, b)
	if err == nil {
		err = e.expect("OK")
	}
	if err != nil {
		// Do not pair a pending reply with the next input event.
		_ = e.conn.Close()
		e.closeSession()
	}
	return err
}
