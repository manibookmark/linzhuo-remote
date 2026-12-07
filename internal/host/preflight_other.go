//go:build !linux

package host

import (
	"context"

	"lanremote/internal/capture"
	"lanremote/internal/input"
)

func usesPortal() bool { return false }

func openHostDesktop(context.Context, context.CancelFunc, string) (*input.Controller, captureFunc, error) {
	device, err := input.New()
	return device, capture.Start, err
}
