package capture

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBitrateUpdatesCarryAcceptedRateAcrossBackendRestart(t *testing.T) {
	const initialKbps = 8_000
	const acceptedKbps = 6_000
	updates := NewBitrateUpdates()
	ctx := t.Context()
	if updates.Available() || !errors.Is(updates.Set(ctx, acceptedKbps), ErrLiveBitrateUnsupported) {
		t.Fatal("no backend should be available before binding")
	}

	rejected := errors.New("backend rejected bitrate")
	stop := updates.bind(ctx, func(kbps int) error {
		if kbps == acceptedKbps {
			return nil
		}
		return rejected
	})
	defer stop()
	if !updates.Available() {
		t.Fatal("bound backend should be available")
	}
	if err := updates.Set(ctx, acceptedKbps); err != nil {
		t.Fatalf("setting accepted bitrate: %v", err)
	}
	if err := updates.Set(ctx, 4_400); !errors.Is(err, rejected) {
		t.Fatalf("setting rejected bitrate returned %v", err)
	}
	stop()
	if updates.Available() {
		t.Fatal("stopped backend should be unavailable")
	}
	if got := updates.currentOr(initialKbps); got != acceptedKbps {
		t.Fatalf("next backend would start at %d kbps, want %d", got, acceptedKbps)
	}
}

func TestBitrateUpdatesCancellationDoesNotWaitForNativeSetter(t *testing.T) {
	updates := NewBitrateUpdates()
	changeCtx, cancelChange := context.WithCancel(t.Context())
	defer cancelChange()

	started := make(chan struct{})
	release := make(chan struct{})
	stop := updates.bind(t.Context(), func(int) error {
		close(started)
		<-release
		return nil
	})
	defer stop()
	defer close(release)
	result := make(chan error, 1)
	go func() { result <- updates.Set(changeCtx, 6_000) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not start applying the request")
	}

	cancelChange()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled request waited for the native setter")
	}
}
