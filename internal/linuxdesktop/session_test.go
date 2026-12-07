package linuxdesktop

import "testing"

func TestX11Display(t *testing.T) {
	for _, tc := range []struct{ name, session, wayland, display, want string }{
		{"Xorg", "x11", "", ":1.0", ":1.0"},
		{"xinit", "", "", "unix/:3", ":3"},
		{"Unix socket", "", "", "unix:2", ":2"},
		{"Wayland plus XWayland", "wayland", "", ":0", ""},
		{"Wayland environment", "", "wayland-0", ":0", ""},
		{"no desktop", "", "", "", ""},
		{"forwarded X11", "", "", "localhost:10.0", ""},
		{"capture region", "x11", "", ":1+30,40", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_SESSION_TYPE", tc.session)
			t.Setenv("WAYLAND_DISPLAY", tc.wayland)
			t.Setenv("DISPLAY", tc.display)
			got, err := X11Display()
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("X11Display() = %q, %v", got, err)
			}
		})
	}
}
