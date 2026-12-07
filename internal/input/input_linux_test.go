package input

import (
	"os"
	"slices"
	"testing"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// Run under xvfb-run with LINZHUO_X11_TEST=1 to exercise real XTEST events
// on an isolated X server. Ordinary tests never post input to a desktop.
func TestX11Input(t *testing.T) {
	if os.Getenv("LINZHUO_X11_TEST") != "1" {
		t.Skip("requires an isolated Xvfb server")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	observer, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	root := xproto.Setup(observer).DefaultScreen(observer).Root
	mask := []uint32{xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease}
	if err := xproto.ChangeWindowAttributesChecked(observer, root, xproto.CwEventMask, mask).Check(); err != nil {
		t.Fatal(err)
	}
	apply := func(e Event) {
		t.Helper()
		if err := c.Apply(e); err != nil {
			t.Fatal(err)
		}
	}
	checkKey := func(code byte, down bool) {
		t.Helper()
		keys, err := xproto.QueryKeymap(observer).Reply()
		if err != nil {
			t.Fatal(err)
		}
		if got := keys.Keys[code/8]&(1<<(code%8)) != 0; got != down {
			t.Fatalf("keycode %d pressed = %t, want %t", code, got, down)
		}
	}
	checkPointer := func(buttonMask uint16) {
		t.Helper()
		pos, err := xproto.QueryPointer(observer, root).Reply()
		if err != nil {
			t.Fatal(err)
		}
		size, err := xproto.GetGeometry(observer, xproto.Drawable(root)).Reply()
		if err != nil {
			t.Fatal(err)
		}
		if int(pos.RootX) != int(size.Width)-1 || int(pos.RootY) != int(size.Height)-1 {
			t.Fatalf("pointer (%d,%d) outside expected bottom right of %dx%d", pos.RootX, pos.RootY, size.Width, size.Height)
		}
		if got := pos.Mask & (xproto.ButtonMask1 | xproto.ButtonMask2 | xproto.ButtonMask3); got != buttonMask {
			t.Fatalf("pointer button mask = %x, want %x", got, buttonMask)
		}
	}
	apply(Event{Type: "button", Button: 2, Down: true, X: 0.5, Y: 0.5})
	apply(Event{Type: "move", X: 1, Y: 1})
	checkPointer(xproto.ButtonMask3)
	apply(Event{Type: "key", Code: "ShiftLeft", Down: true})
	checkKey(50, true)
	apply(Event{Type: "key", Code: "KeyA", Down: true})
	checkKey(38, true)
	c.ReleaseAll()
	checkKey(50, false)
	checkKey(38, false)
	checkPointer(0)

	// Ctrl, Alt, Super and Shift retain their left/right identity on X11.
	for _, key := range []struct {
		code     string
		xkeycode byte
	}{
		{"ControlLeft", 37}, {"ControlRight", 105},
		{"AltLeft", 64}, {"AltRight", 108},
		{"MetaLeft", 133}, {"MetaRight", 134},
		{"ShiftLeft", 50}, {"ShiftRight", 62},
	} {
		apply(Event{Type: "key", Code: key.code, Down: true})
		checkKey(key.xkeycode, true)
		apply(Event{Type: "key", Code: key.code, Down: false})
		checkKey(key.xkeycode, false)
	}

	apply(Event{Type: "wheel", DeltaY: -40})
	apply(Event{Type: "wheel", DeltaY: -60, DeltaX: 100})
	observer.Sync()
	var wheelButtons []int
	for {
		ev, err := observer.PollForEvent()
		if err != nil {
			t.Fatal(err)
		}
		if ev == nil {
			break
		}
		switch event := ev.(type) {
		case xproto.ButtonPressEvent:
			if event.Detail >= 4 {
				wheelButtons = append(wheelButtons, int(event.Detail))
			}
		case xproto.ButtonReleaseEvent:
			if event.Detail >= 4 {
				wheelButtons = append(wheelButtons, -int(event.Detail))
			}
		}
	}
	if want := []int{4, -4, 7, -7}; !slices.Equal(wheelButtons, want) {
		t.Fatalf("wheel button events = %v, want %v", wheelButtons, want)
	}
	apply(Event{Type: "key", Code: "ControlRight", Down: true})
	c.Close()
	checkKey(105, false)
	if err := c.Apply(Event{Type: "key", Code: "KeyA", Down: true}); err == nil {
		t.Fatal("closed controller accepted input")
	}
}
