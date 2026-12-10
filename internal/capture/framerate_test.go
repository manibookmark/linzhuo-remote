package capture

import "testing"

func TestFrameRateUpdatesOnlyChangeActiveBackend(t *testing.T) {
	updates := NewFrameRateUpdates(60)
	if updates.TrySet(30) {
		t.Fatal("accepted a frame rate without an active backend")
	}
	var applied int
	stop := updates.bind(func(fps int) { applied = fps })
	defer stop()
	if !updates.TrySet(30) || applied != 30 {
		t.Fatalf("live frame rate = %d, want 30", applied)
	}
	if updates.TrySet(90) || updates.TrySet(0) || applied != 30 {
		t.Fatal("accepted a frame rate outside the active capture range")
	}
	if !updates.TrySet(60) || applied != 60 {
		t.Fatalf("failed to restore the preset frame rate, live = %d", applied)
	}
	stop()
	if updates.TrySet(30) {
		t.Fatal("updated a stopped backend")
	}
	if got := updates.currentOr(45); got != 60 {
		t.Fatalf("replacement backend rate = %d, want 60", got)
	}
}
