package input

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

const (
	macHIDEventTap        = 0
	macMouseMoved         = 5
	macFlagsChanged       = 12
	macClickState         = 1
	macKeyboardAutorepeat = 8
	macPixelScroll        = 0
	macCombinedState      = 0
	macCapsLock           = 0x00010000
	macShift              = 0x00020000
	macControl            = 0x00040000
	macOption             = 0x00080000
	macCommand            = 0x00100000
	macNumericPad         = 0x00200000
)

type macButton struct {
	code, down, up, drag uint32
}

var macButtons = [3]macButton{
	{code: 0, down: 1, up: 2, drag: 6},    // left
	{code: 2, down: 25, up: 26, drag: 27}, // middle
	{code: 1, down: 3, up: 4, drag: 7},    // right
}

type macPoint struct{ X, Y float64 }
type macSize struct{ Width, Height float64 }
type macRect struct {
	Origin macPoint
	Size   macSize
}

type macInputAPI struct {
	canPost       func() bool
	axTrusted     func() bool
	requestPost   func() bool
	mainDisplay   func() uint32
	displayBounds func(uint32) macRect
	newEvent      func(uintptr) uintptr
	newMouse      func(uintptr, uint32, macPoint, uint32) uintptr
	newKey        func(uintptr, uint16, bool) uintptr
	newScroll     func(uintptr, uint32, uint32, int32, int32, int32) uintptr
	location      func(uintptr) macPoint
	setFlags      func(uintptr, uint64)
	setType       func(uintptr, uint32)
	setInt        func(uintptr, uint32, int64)
	stateFlags    func(int32) uint64
	post          func(uint32, uintptr)
	release       func(uintptr)
}

type macClick struct {
	at    time.Time
	point macPoint
	count int64
}

type nativeInput struct {
	api            *macInputAPI
	modifiers      map[uint16]uint64
	capsLock       bool
	postTrusted    bool
	boundsCache    macRect
	boundsAt       time.Time
	clicks         [3]macClick
	wheelX, wheelY float64
}

var loadMacInput = sync.OnceValues(func() (*macInputAPI, error) {
	graphics, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load CoreGraphics: %w", err)
	}
	foundation, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		_ = purego.Dlclose(graphics)
		return nil, fmt.Errorf("load CoreFoundation: %w", err)
	}
	api := new(macInputAPI)
	symbols := map[string]any{
		"CGPreflightPostEventAccess":     &api.canPost,
		"CGRequestPostEventAccess":       &api.requestPost,
		"CGMainDisplayID":                &api.mainDisplay,
		"CGDisplayBounds":                &api.displayBounds,
		"CGEventCreate":                  &api.newEvent,
		"CGEventCreateMouseEvent":        &api.newMouse,
		"CGEventCreateKeyboardEvent":     &api.newKey,
		"CGEventCreateScrollWheelEvent2": &api.newScroll,
		"CGEventGetLocation":             &api.location,
		"CGEventSetFlags":                &api.setFlags,
		"CGEventSetType":                 &api.setType,
		"CGEventSetIntegerValueField":    &api.setInt,
		"CGEventSourceFlagsState":        &api.stateFlags,
		"CGEventPost":                    &api.post,
		"CFRelease":                      &api.release,
	}
	for name, target := range symbols {
		library := graphics
		if name == "CFRelease" {
			library = foundation
		}
		address, err := purego.Dlsym(library, name)
		if err != nil {
			_ = purego.Dlclose(foundation)
			_ = purego.Dlclose(graphics)
			return nil, fmt.Errorf("load %s: %w", name, err)
		}
		purego.RegisterFunc(target, address)
	}
	// Load live AXIsProcessTrusted from ApplicationServices so Accessibility grants
	// activate immediately without waiting for CGPreflightPostEventAccess cache reset.
	if appServices, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW|purego.RTLD_LOCAL); err == nil {
		if sym, err := purego.Dlsym(appServices, "AXIsProcessTrusted"); err == nil {
			purego.RegisterFunc(&api.axTrusted, sym)
		}
	}
	return api, nil
})

func openNativeInput() (nativeInput, error) {
	api, err := loadMacInput()
	if err != nil {
		return nativeInput{}, err
	}
	return nativeInput{
		api:       api,
		modifiers: make(map[uint16]uint64),
		capsLock:  api.stateFlags(macCombinedState)&macCapsLock != 0,
	}, nil
}

// AccessibilityGranted reports whether macOS Accessibility (CGEvent posting) is enabled.
func AccessibilityGranted() bool {
	api, err := loadMacInput()
	if err != nil {
		return false
	}
	if api.axTrusted != nil {
		return api.axTrusted()
	}
	return api.canPost()
}

// RequestAccessibility triggers the macOS Accessibility prompt if not already granted.
func RequestAccessibility() bool {
	api, err := loadMacInput()
	if err != nil {
		return false
	}
	if (api.axTrusted != nil && api.axTrusted()) || api.canPost() {
		return true
	}
	return api.requestPost()
}

var errMacAccessibilityDenied = errors.New("请在 macOS「系统设置 → 隐私与安全性 → 辅助功能」中勾选邻桌 Linzhuo，然后再试")

func (n *nativeInput) ensureCanPost() error {
	if n.api == nil {
		return errors.New("macOS 输入子系统未初始化")
	}
	if n.postTrusted {
		return nil
	}
	if (n.api.axTrusted != nil && n.api.axTrusted()) || n.api.canPost() {
		n.postTrusted = true
		return nil
	}
	return errMacAccessibilityDenied
}

func (n *nativeInput) sendCmdChord(keyCode uint16, cmdHeld bool) error {
	if err := n.ensureCanPost(); err != nil {
		return err
	}
	const cmdLeftCode = uint16(0x37)
	cmdFlags := uint64(macCommand | 0x0008)
	if n.capsLock {
		cmdFlags |= macCapsLock
	}
	if !cmdHeld {
		modDown := n.api.newKey(0, cmdLeftCode, true)
		if modDown == 0 {
			return errors.New("could not create macOS Command down event")
		}
		n.api.setType(modDown, macFlagsChanged)
		n.api.setFlags(modDown, cmdFlags)
		n.api.post(macHIDEventTap, modDown)
		n.api.release(modDown)
	}
	down := n.api.newKey(0, keyCode, true)
	up := n.api.newKey(0, keyCode, false)
	if down == 0 || up == 0 {
		if down != 0 {
			n.api.release(down)
		}
		if up != 0 {
			n.api.release(up)
		}
		return errors.New("could not create macOS clipboard key event")
	}
	n.api.setFlags(down, cmdFlags)
	n.api.post(macHIDEventTap, down)
	n.api.release(down)
	n.api.setFlags(up, cmdFlags)
	n.api.post(macHIDEventTap, up)
	n.api.release(up)
	if !cmdHeld {
		modUp := n.api.newKey(0, cmdLeftCode, false)
		if modUp != 0 {
			n.api.setType(modUp, macFlagsChanged)
			var restFlags uint64
			if n.capsLock {
				restFlags |= macCapsLock
			}
			n.api.setFlags(modUp, restFlags)
			n.api.post(macHIDEventTap, modUp)
			n.api.release(modUp)
		}
	}
	return nil
}

func (n *nativeInput) move(event Event, dragButton int) error {
	if err := n.ensureCanPost(); err != nil {
		return err
	}
	point, err := n.point(event)
	if err != nil {
		return err
	}
	eventType, code := uint32(macMouseMoved), uint32(0)
	if dragButton >= 0 {
		drag := macButtons[dragButton]
		eventType, code = drag.drag, drag.code
	}
	mouse := n.api.newMouse(0, eventType, point, code)
	if mouse == 0 {
		return errors.New("could not create macOS pointer event")
	}
	n.post(mouse, 0)
	return nil
}

func (n *nativeInput) button(event Event, position bool) error {
	if err := n.ensureCanPost(); err != nil {
		return err
	}
	var point macPoint
	if position {
		var err error
		point, err = n.point(event)
		if err != nil {
			return err
		}
	} else {
		current := n.api.newEvent(0)
		if current == 0 {
			return errors.New("could not read macOS pointer position")
		}
		point = n.api.location(current)
		n.api.release(current)
	}
	button := macButtons[event.Button]
	eventType := button.up
	if event.Down {
		eventType = button.down
	}
	mouse := n.api.newMouse(0, eventType, point, button.code)
	if mouse == 0 {
		return errors.New("could not create macOS mouse button event")
	}
	click := &n.clicks[event.Button]
	if event.Down {
		const doubleClickInterval = 500 * time.Millisecond
		const doubleClickDistance = 4
		now := time.Now()
		if now.Sub(click.at) <= doubleClickInterval && math.Hypot(point.X-click.point.X, point.Y-click.point.Y) <= doubleClickDistance {
			click.count++
		} else {
			click.count = 1
		}
		click.at, click.point = now, point
	}
	n.api.setInt(mouse, macClickState, click.count)
	n.post(mouse, 0)
	return nil
}

func (n *nativeInput) point(event Event) (macPoint, error) {
	// Quartz uses global display coordinates, which differ from native video
	// pixel dimensions on Retina displays. Cache bounds briefly to avoid a
	// CoreGraphics IPC lookup on every 120Hz+ pointer move event.
	now := time.Now()
	bounds := n.boundsCache
	if bounds.Size.Width < 1 || bounds.Size.Height < 1 || now.Sub(n.boundsAt) >= 2*time.Second {
		bounds = n.api.displayBounds(n.api.mainDisplay())
		if bounds.Size.Width < 1 || bounds.Size.Height < 1 {
			return macPoint{}, errors.New("macOS primary display is unavailable")
		}
		n.boundsCache = bounds
		n.boundsAt = now
	}
	return macPoint{
		X: bounds.Origin.X + event.X*(bounds.Size.Width-1),
		Y: bounds.Origin.Y + event.Y*(bounds.Size.Height-1),
	}, nil
}

func (n *nativeInput) key(event Event, repeat bool) error {
	if err := n.ensureCanPost(); err != nil {
		return err
	}
	code, supported := macKeys[event.Code]
	if !supported {
		return fmt.Errorf("unsupported macOS key %q", event.Code)
	}
	modifier, isModifier := macModifiers[code]
	if repeat && (isModifier || event.Code == "CapsLock") {
		return nil
	}
	key := n.api.newKey(0, code, event.Down)
	if key == 0 {
		return errors.New("could not create macOS keyboard event")
	}
	if isModifier {
		if event.Down {
			n.modifiers[code] = modifier
		} else {
			delete(n.modifiers, code)
		}
		n.api.setType(key, macFlagsChanged)
	}
	if event.Code == "CapsLock" {
		if event.Down {
			n.capsLock = !n.capsLock
		}
		n.api.setType(key, macFlagsChanged)
	}
	if repeat {
		n.api.setInt(key, macKeyboardAutorepeat, 1)
	}
	var flags uint64
	if strings.HasPrefix(event.Code, "Numpad") {
		flags |= macNumericPad
	}
	n.post(key, flags)
	return nil
}

func (n *nativeInput) wheel(event Event) error {
	if err := n.ensureCanPost(); err != nil {
		return err
	}
	vertical := wheelDelta(-event.DeltaY, &n.wheelY)
	horizontal := wheelDelta(-event.DeltaX, &n.wheelX)
	if vertical == 0 && horizontal == 0 {
		return nil
	}
	scroll := n.api.newScroll(0, macPixelScroll, 2, vertical, horizontal, 0)
	if scroll == 0 {
		return errors.New("could not create macOS scroll event")
	}
	n.post(scroll, 0)
	return nil
}

func (n *nativeInput) reset() {
	n.clicks = [3]macClick{}
	n.wheelX, n.wheelY = 0, 0
}

func (*nativeInput) sas() error { return nil }

func (n *nativeInput) post(event uintptr, flags uint64) {
	for _, modifier := range n.modifiers {
		flags |= modifier
	}
	if n.capsLock {
		flags |= macCapsLock
	}
	n.api.setFlags(event, flags)
	n.api.post(macHIDEventTap, event)
	n.api.release(event)
}

// Device-independent flags preserve shortcuts. The lower bits identify the
// left and right physical modifier keys when both keys share a flag.
var macModifiers = map[uint16]uint64{
	0x36: macCommand | 0x0010,
	0x37: macCommand | 0x0008,
	0x38: macShift | 0x0002,
	0x3a: macOption | 0x0020,
	0x3b: macControl | 0x0001,
	0x3c: macShift | 0x0004,
	0x3d: macOption | 0x0040,
	0x3e: macControl | 0x2000,
}

// Quartz virtual keycodes are physical positions. The host's active keyboard
// layout determines the character produced by each key.
var macKeys = map[string]uint16{
	"KeyA": 0x00, "KeyS": 0x01, "KeyD": 0x02, "KeyF": 0x03,
	"KeyH": 0x04, "KeyG": 0x05, "KeyZ": 0x06, "KeyX": 0x07,
	"KeyC": 0x08, "KeyV": 0x09, "IntlBackslash": 0x0a, "KeyB": 0x0b,
	"KeyQ": 0x0c, "KeyW": 0x0d, "KeyE": 0x0e, "KeyR": 0x0f,
	"KeyY": 0x10, "KeyT": 0x11, "Digit1": 0x12, "Digit2": 0x13,
	"Digit3": 0x14, "Digit4": 0x15, "Digit6": 0x16, "Digit5": 0x17,
	"Equal": 0x18, "Digit9": 0x19, "Digit7": 0x1a, "Minus": 0x1b,
	"Digit8": 0x1c, "Digit0": 0x1d, "BracketRight": 0x1e, "KeyO": 0x1f,
	"KeyU": 0x20, "BracketLeft": 0x21, "KeyI": 0x22, "KeyP": 0x23,
	"Enter": 0x24, "KeyL": 0x25, "KeyJ": 0x26, "Quote": 0x27,
	"KeyK": 0x28, "Semicolon": 0x29, "Backslash": 0x2a, "Comma": 0x2b,
	"Slash": 0x2c, "KeyN": 0x2d, "KeyM": 0x2e, "Period": 0x2f,
	"Tab": 0x30, "Space": 0x31, "Backquote": 0x32, "Backspace": 0x33,
	"Escape": 0x35, "MetaRight": 0x36, "MetaLeft": 0x37, "ShiftLeft": 0x38,
	"CapsLock": 0x39, "AltLeft": 0x3a, "ControlLeft": 0x3b, "ShiftRight": 0x3c,
	"AltRight": 0x3d, "ControlRight": 0x3e, "F17": 0x40, "NumpadDecimal": 0x41,
	"NumpadMultiply": 0x43, "NumpadAdd": 0x45, "NumLock": 0x47, "NumpadDivide": 0x4b,
	"NumpadEnter": 0x4c, "NumpadSubtract": 0x4e, "F18": 0x4f, "F19": 0x50,
	"NumpadEqual": 0x51, "Numpad0": 0x52, "Numpad1": 0x53, "Numpad2": 0x54,
	"Numpad3": 0x55, "Numpad4": 0x56, "Numpad5": 0x57, "Numpad6": 0x58,
	"Numpad7": 0x59, "F20": 0x5a, "Numpad8": 0x5b, "Numpad9": 0x5c,
	"IntlYen": 0x5d, "IntlRo": 0x5e, "NumpadComma": 0x5f, "F5": 0x60,
	"F6": 0x61, "F7": 0x62, "F3": 0x63, "F8": 0x64,
	"F9": 0x65, "F11": 0x67, "F13": 0x69, "F16": 0x6a,
	"F14": 0x6b, "F10": 0x6d, "F12": 0x6f, "F15": 0x71,
	"Insert": 0x72, "Home": 0x73, "PageUp": 0x74, "Delete": 0x75,
	"F4": 0x76, "End": 0x77, "F2": 0x78, "PageDown": 0x79,
	"F1": 0x7a, "ArrowLeft": 0x7b, "ArrowRight": 0x7c, "ArrowDown": 0x7d,
	"ArrowUp": 0x7e,
}
