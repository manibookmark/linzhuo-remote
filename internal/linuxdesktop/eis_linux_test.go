package linuxdesktop

import (
	"os/exec"
	"testing"
)

// Region origins can be nonzero in a multi-monitor seat. Verify that the
// normalized point is translated within the selected region and that an
// unrelated pointer or seat cannot supply this stream's input devices.
func TestEISScreenMapping(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires python3")
	}
	const check = `
import sys
ns = {"__name__": "test"}
exec(sys.argv[1], ns)
absolute, keyboard, button, scroll = [ns[k] for k in ("ABSOLUTE","KEYBOARD","BUTTON","SCROLL")]
class Library:
    def ei_device_has_capability(self, d, c):
        return c in {1: (absolute,button,scroll), 2: (absolute,), 3: (keyboard,button,scroll), 4: (keyboard,)}[d]
    def ei_device_get_seat(self, d): return 1 if d != 4 else 2
    def ei_device_get_region(self, d, index): return d if index == 0 else 0
    def ei_region_get_mapping_id(self, region): return b"selected" if region == 2 else b"other"
    def ei_region_get_x(self, region): return 960
    def ei_region_get_y(self, region): return 45
    def ei_region_get_width(self, region): return 960
    def ei_region_get_height(self, region): return 540
    def ei_device_pointer_motion_absolute(self, d, x, y): self.motion = (d, x, y)
    def ei_device_frame(self, d, timestamp): self.frame = (d, timestamp)
    def ei_now(self, ctx): return 1234
lib = Library()
select = ns["select_devices"]
assert select(lib, [1,2,4], b"selected") == (None,None)
assert select(lib, [1,2,3,4], b"unknown") == (None,None)
devices, region = select(lib, [1,2,4,3], b"selected")
assert devices == {absolute:2, keyboard:3, button:3, scroll:3}, devices
ns["send_input"](lib, 0, devices, region, {}, b"M 0.9 0.9")
assert lib.motion == (2, 960 + 0.9*959, 45 + 0.9*539) and lib.frame == (2, 1234)
has_capability = lib.ei_device_has_capability
lib.ei_device_has_capability = lambda d,c: c != scroll and has_capability(d,c)
devices, region = select(lib, [1,2,3], b"selected")
assert scroll not in devices and devices[absolute] == 2
ns["send_input"](lib, 0, devices, region, {}, b"S 0 10")
`
	if output, err := exec.Command(python, "-I", "-S", "-c", check, eisHelper).CombinedOutput(); err != nil {
		t.Fatalf("libei screen mapping: %v\n%s", err, output)
	}
}
