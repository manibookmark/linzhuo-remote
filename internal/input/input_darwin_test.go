//go:build darwin

package input

import "testing"

func TestMacMouseDeltaComputesRelativeMotionAndPostKeyWakeup(t *testing.T) {
	dx, dy := macMouseDelta(macPoint{X: 100, Y: 200}, macPoint{X: 112.4, Y: 195.6}, true, false)
	if dx != 12 || dy != -4 {
		t.Fatalf("got (%d, %d), want (12, -4)", dx, dy)
	}
	// Sub-point move must still emit a non-zero delta so macOS unhides the cursor.
	dx, dy = macMouseDelta(macPoint{X: 100, Y: 200}, macPoint{X: 100.3, Y: 200.1}, true, false)
	if dx != 1 || dy != 0 {
		t.Fatalf("sub-point positive move got (%d, %d), want (1, 0)", dx, dy)
	}
	dx, dy = macMouseDelta(macPoint{X: 100, Y: 200}, macPoint{X: 100, Y: 199.7}, true, false)
	if dx != 0 || dy != -1 {
		t.Fatalf("sub-point negative Y move got (%d, %d), want (0, -1)", dx, dy)
	}
	// Stationary move after keyboard input forces a non-zero delta to clear hiddenUntilMouseMoves.
	dx, dy = macMouseDelta(macPoint{X: 100, Y: 200}, macPoint{X: 100, Y: 200}, true, true)
	if dx == 0 && dy == 0 {
		t.Fatal("expected non-zero delta when waking cursor after keyboard input")
	}
	// Without prior position or forced wake, delta stays zero.
	dx, dy = macMouseDelta(macPoint{}, macPoint{X: 50, Y: 50}, false, false)
	if dx != 0 || dy != 0 {
		t.Fatalf("uninitialized move got (%d, %d), want (0, 0)", dx, dy)
	}
}
