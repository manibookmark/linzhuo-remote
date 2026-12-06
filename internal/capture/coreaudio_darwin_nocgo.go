//go:build darwin && !cgo

package capture

type coreAudioDevice struct {
	ID             uint32
	UID            string
	Name           string
	InputChannels  int
	OutputChannels int
	SampleRate     int
}

func caListDevices() []coreAudioDevice      { return nil }
func caGetDefaultOutputDevice() uint32      { return 0 }
func caGetDefaultInputDevice() uint32       { return 0 }
func caSetDefaultOutputDevice(uint32) bool  { return false }
func caSetDefaultInputDevice(uint32) bool   { return false }
func caGetOutputMute(uint32) (bool, bool)   { return false, false }
func caSetOutputMute(uint32, bool) bool     { return false }
func caGetOutputVolume(uint32) (float32, bool) { return 0, false }
func caSetOutputVolume(uint32, float32) bool   { return false }

type caRenderer struct{}

func caStartRender(uint32, int) (*caRenderer, bool) { return nil, false }
func (*caRenderer) Write([]byte)                    {}
func (*caRenderer) Close()                          {}
