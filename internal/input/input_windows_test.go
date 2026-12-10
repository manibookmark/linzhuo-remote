//go:build windows

package input

import (
	"testing"
	"unsafe"
)

func TestWinKeyPacketShiftAndSlash(t *testing.T) {
	tests := []struct {
		code      string
		down      bool
		wantVK    uint16
		wantScan  uint16
		wantFlags uint32
	}{
		{"ShiftLeft", true, 0xA0, 0x2a, 0},
		{"ShiftLeft", false, 0xA0, 0x2a, winKeyUp},
		{"ShiftRight", true, 0xA1, 0x36, 0},
		{"ShiftRight", false, 0xA1, 0x36, winKeyUp},
		{"Slash", true, 0, 0x35, winScanCode},
		{"Slash", false, 0, 0x35, winScanCode | winKeyUp},
	}
	for _, tc := range tests {
		pkt, err := winKeyPacket(tc.code, tc.down)
		if err != nil {
			t.Fatalf("winKeyPacket(%q, %v) failed: %v", tc.code, tc.down, err)
		}
		if pkt.kind != winKeyboard {
			t.Fatalf("winKeyPacket(%q) kind = %d, want %d", tc.code, pkt.kind, winKeyboard)
		}
		kb := *(*winKeyboardInput)(unsafe.Pointer(&pkt.data))
		if kb.virtualKey != tc.wantVK || kb.scan != tc.wantScan || kb.flags != tc.wantFlags {
			t.Errorf("winKeyPacket(%q, %v) = {vk:0x%x scan:0x%x flags:0x%x}, want {vk:0x%x scan:0x%x flags:0x%x}",
				tc.code, tc.down, kb.virtualKey, kb.scan, kb.flags, tc.wantVK, tc.wantScan, tc.wantFlags)
		}
	}
}
