//go:build !windows && !darwin

package capture

import (
	"context"
	"errors"
)

type VirtualMicInfo struct {
	Name        string
	RenderID    string
	RenderName  string
	CaptureID   string
	CaptureName string
}

type MicSink struct{}

func MicAvailable() bool                     { return false }
func MicDeviceName() string                  { return "" }
func MicStatus() (string, string)            { return "", "" }
func MicRenderDeviceID() string              { return "" }
func FindVirtualMic() (VirtualMicInfo, bool) { return VirtualMicInfo{}, false }
func (*MicSink) WriteRTP([]byte) error       { return nil }
func (*MicSink) Info() VirtualMicInfo        { return VirtualMicInfo{} }
func (*MicSink) Done() <-chan struct{}       { return nil }
func (*MicSink) Close()                      {}

func StartMicSink(context.Context, string, func()) (*MicSink, error) {
	return nil, errors.New("virtual microphone forwarding is currently available on Windows hosts")
}
