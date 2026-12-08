package capture

import (
	"slices"
	"strings"
	"testing"
)

func TestDXGIEncoderPreferenceAcrossRestarts(t *testing.T) {
	target := DXGIOutputInfo{VendorID: 0x1002, Attached: true}
	choice := &dxgiEncoderChoice{ffmpeg: "ffmpeg.exe", target: target, name: "h264_amf"}
	otherOutput := target
	otherOutput.OutputIndex++
	original := []string{"h264_nvenc", "h264_qsv", "h264_amf", "libx264"}
	for _, tc := range []struct {
		name   string
		choice *dxgiEncoderChoice
		target DXGIOutputInfo
		ffmpeg string
		order  []string
		want   []string
	}{
		{"first capture", nil, target, choice.ffmpeg, original, original},
		{"same output", choice, target, choice.ffmpeg, original, []string{"h264_amf", "h264_nvenc", "h264_qsv", "libx264"}},
		{"different output", choice, otherOutput, choice.ffmpeg, original, original},
		{"different binary", choice, target, "other.exe", original, original},
		{"explicit selection", choice, target, choice.ffmpeg, []string{"h264_qsv"}, []string{"h264_qsv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := slices.Clone(tc.order)
			tc.choice.prefer(got, tc.ffmpeg, tc.target)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("encoder order = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCaptureDesktopChanged(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		changed       bool
	}{
		{"Default", "Winlogon", true},
		{"Winlogon", "Default", true},
		{"", "Winlogon", true},
		{"Winlogon", "", false},
		{"Default", "default", false},
		{"", "", false},
	} {
		if got := captureDesktopChanged(tc.before, tc.after); got != tc.changed {
			t.Errorf("captureDesktopChanged(%q, %q) = %t, want %t", tc.before, tc.after, got, tc.changed)
		}
	}
}

func TestSelectDXGIOutputPrefersPrimaryHardwareAcrossAdapters(t *testing.T) {
	// Simulates a headless RTX 5060 Ti PC where Adapter 0 has no physical monitor
	// and Parsec/GameViewer Indirect Display Driver exposes Output 0 on Adapter 3.
	outputs := []DXGIOutputInfo{
		{AdapterIndex: 4, OutputIndex: 0, AdapterName: "Microsoft Basic Render Driver", DeviceName: `\\.\DISPLAY9`, Software: true, Attached: true, Left: 0, Top: 0, Width: 1024, Height: 768},
		{AdapterIndex: 3, OutputIndex: 1, AdapterName: "NVIDIA GeForce RTX 5060 Ti", DeviceName: `\\.\DISPLAY21`, VendorID: 0x10DE, Attached: true, Left: 2560, Top: 0, Width: 1920, Height: 1080},
		{AdapterIndex: 3, OutputIndex: 0, AdapterName: "NVIDIA GeForce RTX 5060 Ti", DeviceName: `\\.\DISPLAY20`, VendorID: 0x10DE, Attached: true, Left: 0, Top: 0, Width: 2560, Height: 1600},
		{AdapterIndex: 2, OutputIndex: 0, AdapterName: "NVIDIA GeForce RTX 5060 Ti", DeviceName: `\\.\DISPLAY10`, VendorID: 0x10DE, Attached: false, Left: 0, Top: 0},
	}

	got, ok := selectDXGIOutput(outputs, "0")
	if !ok {
		t.Fatal("expected an active DXGI output")
	}
	if got.AdapterIndex != 3 || got.OutputIndex != 0 || got.DeviceName != `\\.\DISPLAY20` {
		t.Fatalf("selectDXGIOutput(0) = %+v, want Adapter 3 Output 0 (DISPLAY20)", got)
	}

	second, ok := selectDXGIOutput(outputs, "1")
	if !ok || second.AdapterIndex != 3 || second.OutputIndex != 1 {
		t.Fatalf("selectDXGIOutput(1) = %+v, want Adapter 3 Output 1", second)
	}

	if _, ok := selectDXGIOutput(nil, "0"); ok {
		t.Fatal("expected false when no DXGI outputs exist")
	}
}

func TestFormatDXGISummary(t *testing.T) {
	withOut := formatDXGISummary([]DXGIAdapterInfo{
		{Index: 0, Name: "NVIDIA GeForce RTX 5060 Ti", VendorID: 0x10DE},
		{Index: 3, Name: "NVIDIA GeForce RTX 5060 Ti", VendorID: 0x10DE, Outputs: []DXGIOutputInfo{
			{AdapterIndex: 3, OutputIndex: 0, AdapterName: "NVIDIA GeForce RTX 5060 Ti", DeviceName: `\\.\DISPLAY20`, Attached: true, Width: 2560, Height: 1600},
		}},
	})
	if !strings.Contains(withOut, `a3:o0(\\.\DISPLAY20,2560x1600,NVIDIA GeForce RTX 5060 Ti)`) {
		t.Fatalf("formatDXGISummary(withOut) = %q", withOut)
	}

	none := formatDXGISummary([]DXGIAdapterInfo{
		{Index: 0, Name: "NVIDIA GeForce RTX 5060 Ti"},
		{Index: 1, Name: "Microsoft Basic Render Driver", Software: true},
	})
	if !strings.Contains(none, "none(a0:NVIDIA GeForce RTX 5060 Ti; a1:Microsoft Basic Render Driver)") {
		t.Fatalf("formatDXGISummary(none) = %q", none)
	}
}

func TestFFmpegArgsBindsSecondaryDXGIAdapter(t *testing.T) {
	cfg := Config{
		Display:        "0",
		Width:          2560,
		Height:         1600,
		FPS:            60,
		BitrateKbps:    14000,
		H264Level:      52,
		nativeSize:     true,
		useDXGIAdapter: true,
		dxgiAdapter:    3,
		dxgiOutput:     0,
		dxgiVendorID:   0x10DE,
	}
	nvencGPU := encoderSettings{name: "h264_nvenc", gpuFrames: true}
	joined := strings.Join(ffmpegArgs("windows", cfg, nvencGPU, "127.0.0.1:50000"), " ")
	for _, want := range []string{
		"-init_hw_device d3d11va=dda:3",
		"-filter_hw_device dda",
		"ddagrab=output_idx=0:framerate=60:draw_mouse=1,setsar=1[screen]",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("secondary DXGI adapter args missing %q:\n%s", want, joined)
		}
	}

	// GDI fallback must never include D3D11VA hardware device init flags.
	nvencGDI := encoderSettings{name: "h264_nvenc", useGDI: true}
	gdiJoined := strings.Join(ffmpegArgs("windows", cfg, nvencGDI, "127.0.0.1:50000"), " ")
	if strings.Contains(gdiJoined, "-init_hw_device") || strings.Contains(gdiJoined, "-filter_hw_device") {
		t.Fatalf("GDI args should not include DXGI hw device flags:\n%s", gdiJoined)
	}
}
