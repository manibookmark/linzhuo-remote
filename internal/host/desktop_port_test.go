package host

import (
	"net"
	"net/netip"
	"os"
	"testing"
)

func TestFixedPortCanBeReusedAfterUDPConflict(t *testing.T) {
	tcp, udp, err := listenPair(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	address := tcp.Addr().(*net.TCPAddr).AddrPort()
	tcp.Close()
	defer udp.Close()
	if l, u, err := listenPair(address); err == nil {
		l.Close()
		u.Close()
		t.Fatal("occupied UDP port should prevent sharing")
	}
	udp.Close()
	for i := 0; i < 2; i++ {
		l, u, err := listenPair(address)
		if err != nil {
			t.Fatal(err)
		}
		if l.Addr().(*net.TCPAddr).AddrPort() != address || u.LocalAddr().(*net.UDPAddr).AddrPort() != address {
			t.Error("sharing silently changed the selected port")
		}
		l.Close()
		u.Close()
	}
}

func TestDesktopPortPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("HOME", dir)
	if port := loadDesktopPort(); port != DefaultPort {
		t.Fatalf("first launch port = %d, want %d", port, DefaultPort)
	}
	for _, want := range []uint16{49001, 49002, DefaultPort} {
		if err := saveDesktopPort(want); err != nil {
			t.Fatal(err)
		}
		if got := loadDesktopPort(); got != want {
			t.Fatalf("saved port = %d, want %d", got, want)
		}
	}
	path, err := desktopPreferencePath("listen-port")
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"0", "65536", "invalid"} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadDesktopPort(); got != DefaultPort {
			t.Fatalf("invalid stored port %q resulted in %d", invalid, got)
		}
	}
}

func TestShareOnLaunchPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("HOME", dir)
	if loadShareOnLaunch() {
		t.Fatal("sharing on launch must default to off")
	}
	for _, tc := range []struct {
		stored string
		want   bool
	}{{"true\n", true}, {"false\n", false}, {"damaged", false}} {
		if err := saveDesktopPreference("share-on-launch", tc.stored); err != nil {
			t.Fatal(err)
		}
		if got := loadShareOnLaunch(); got != tc.want {
			t.Fatalf("setting %q resulted in %v", tc.stored, got)
		}
	}
}

func TestDarwinHostPausedPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("HOME", dir)
	if loadDarwinHostPaused() {
		t.Fatal("darwin host paused must default to false")
	}
	saveDarwinHostPaused(true)
	if !loadDarwinHostPaused() {
		t.Fatal("expected darwin host paused to persist true")
	}
	saveDarwinHostPaused(false)
	if loadDarwinHostPaused() {
		t.Fatal("expected darwin host paused to persist false")
	}
}

func TestWindowsHostPausedPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("HOME", dir)
	if loadWindowsHostPaused() {
		t.Fatal("windows host paused must default to false")
	}
	saveWindowsHostPaused(true)
	if !loadWindowsHostPaused() {
		t.Fatal("expected windows host paused to persist true")
	}
	saveWindowsHostPaused(false)
	if loadWindowsHostPaused() {
		t.Fatal("expected windows host paused to persist false")
	}
}
