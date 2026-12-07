package linuxdesktop

import (
	"errors"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// RootGeometry measures the X screen, which can span multiple RandR outputs.
// Read current geometry each time so a resolution change is reflected.
func RootGeometry(conn *xgb.Conn) (int, int, error) {
	setup := xproto.Setup(conn)
	if conn.DefaultScreen < 0 || conn.DefaultScreen >= len(setup.Roots) {
		return 0, 0, errors.New("无效的 X11 屏幕编号")
	}
	root := setup.Roots[conn.DefaultScreen].Root
	g, err := xproto.GetGeometry(conn, xproto.Drawable(root)).Reply()
	if err != nil {
		return 0, 0, err
	}
	if g == nil || g.Width == 0 || g.Height == 0 {
		return 0, 0, errors.New("无法取得 X11 桌面尺寸")
	}
	return int(g.Width), int(g.Height), nil
}
