package host

import (
	"context"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/linuxdesktop"
)

func usesPortal() bool { return linuxdesktop.IsWayland() }

func openHostDesktop(ctx context.Context, cancel context.CancelFunc, ffmpeg string) (*input.Controller, captureFunc, error) {
	if !usesPortal() {
		if err := capture.CheckLinuxCapture(ctx, ffmpeg); err != nil {
			return nil, nil, err
		}
		device, err := input.New()
		return device, capture.Start, err
	}
	if err := capture.CheckWaylandCapture(ctx); err != nil {
		return nil, nil, err
	}
	session, err := linuxdesktop.OpenPortal(ctx)
	if err != nil {
		return nil, nil, err
	}
	go func() {
		select {
		case <-session.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	stream := func(ctx context.Context, config capture.Config, write func([]byte) error) error {
		return capture.StartWayland(ctx, config, session, write)
	}
	return input.NewPortal(ctx, session), stream, nil
}
