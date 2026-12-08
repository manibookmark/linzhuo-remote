package capture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4/pkg/media/oggwriter"
)

// Run on a disposable X server with LINZHUO_X11_TEST=1 xvfb-run -a go test.
func TestLinuxX11Capture(t *testing.T) {
	if os.Getenv("LINZHUO_X11_TEST") != "1" {
		t.Skip("requires an isolated X11 display and FFmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := CheckLinuxCapture(ctx, "ffmpeg"); err != nil {
		t.Fatal(err)
	}
	config := Config{Width: 640, Height: 480, FPS: 15, BitrateKbps: 500}
	im := decodeFirstFrame(t, ctx, func(stream context.Context, write func([]byte) error) error {
		return Start(stream, config, write)
	})
	if im.Width > config.Width || im.Height > config.Height {
		t.Fatalf("captured %dx%d exceeds configured bounds", im.Width, im.Height)
	}
}

func TestLinuxGStreamerCapture(t *testing.T) {
	if os.Getenv("LINZHUO_GST_TEST") != "1" {
		t.Skip("requires GStreamer tools/plugins and FFmpeg for decoding")
	}
	config := Config{Width: 640, Height: 360, FPS: 15, BitrateKbps: 500, H264Profile: "main", H264Level: 40}
	for _, tc := range []struct{ w, h, wantW, wantH int }{{800, 600, 480, 360}, {320, 200, 320, 200}, {321, 199, 320, 198}} {
		t.Run(fmt.Sprintf("%dx%d", tc.w, tc.h), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			source := []string{"videotestsrc", "is-live=true", "!",
				fmt.Sprintf("video/x-raw,width=%d,height=%d,framerate=30/1", tc.w, tc.h)}
			im := decodeFirstFrame(t, ctx, func(stream context.Context, write func([]byte) error) error {
				return streamGStreamer(stream, config, source, nil, write)
			})
			if im.Width != tc.wantW || im.Height != tc.wantH {
				t.Fatalf("capture size = %dx%d, want %dx%d", im.Width, im.Height, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestLinuxGStreamerFrameRate(t *testing.T) {
	if os.Getenv("LINZHUO_GST_TEST") != "1" {
		t.Skip("requires GStreamer tools/plugins")
	}
	for _, tc := range []struct {
		name                                   string
		inputFPS, maxFPS, targetFPS, outputFPS int
		level                                  byte
	}{
		{"vfr30", 60, 60, 30, 30, 31},
		{"vfr60", 120, 120, 60, 60, 32},
		{"slow_fixed", 15, 0, 30, 15, 31},
		{"idle_keepalive", 4, 60, 30, 4, 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			config := Config{Width: 960, Height: 540, FPS: tc.targetFPS, BitrateKbps: 1500,
				H264Profile: "baseline", H264Level: int(tc.level)}
			source := []string{"videotestsrc", "pattern=black", "!",
				fmt.Sprintf("video/x-raw,format=BGRx,width=960,height=540,framerate=%d/1", tc.inputFPS)}
			if tc.maxFPS != 0 {
				// Reproduce Mutter/PipeWire caps while retaining actual buffer timestamps.
				source = append(source, "!", "capssetter",
					fmt.Sprintf("caps=video/x-raw,framerate=(fraction)0/1,max-framerate=(fraction)%d/1", tc.maxFPS))
			}
			var timestamps []uint32
			var profile, level byte
			finished := errors.New("collected eight frames")
			err := streamGStreamer(ctx, config, source, nil, func(raw []byte) error {
				var packet rtp.Packet
				if err := packet.Unmarshal(raw); err != nil {
					return err
				}
				if len(packet.Payload) >= 4 && packet.Payload[0]&0x1f == 7 {
					profile, level = packet.Payload[1], packet.Payload[3]
				}
				if packet.Marker {
					timestamps = append(timestamps, packet.Timestamp)
					if len(timestamps) == 8 {
						return finished
					}
				}
				return nil
			})
			if !errors.Is(err, finished) || profile != 66 || level != tc.level {
				t.Fatalf("%d frames, H.264 profile %d level %d: %v", len(timestamps), profile, level, err)
			}
			// RTP uses a 90 kHz video clock. Allow one tick for timestamp rounding.
			want := uint32(90000 / tc.outputFPS)
			for i := 1; i < len(timestamps); i++ {
				if got := timestamps[i] - timestamps[i-1]; got < want-1 || got > want+1 {
					t.Fatalf("RTP frame interval %d ticks, want %d", got, want)
				}
			}
		})
	}
}

func TestLinuxGStreamerMotionAfterIdle(t *testing.T) {
	if os.Getenv("LINZHUO_GST_TEST") != "1" {
		t.Skip("requires GStreamer tools/plugins")
	}
	// Present both parts as one continuous variable-rate PipeWire stream.
	// Keepalive frames arrive at 4 fps for four seconds, then motion at 60 fps.
	var source []string
	for _, fps := range []int{4, 60} {
		source = append(source, "videotestsrc", "pattern=black", fmt.Sprintf("num-buffers=%d", fps*4), "!",
			fmt.Sprintf("video/x-raw,width=64,height=64,format=I420,framerate=%d/1", fps), "!",
			"capssetter", "caps=video/x-raw,framerate=(fraction)0/1,max-framerate=(fraction)60/1", "!", "parts.")
	}
	source = append(source, "concat", "name=parts", "!", "identity", "single-segment=true")
	config := Config{Width: 64, Height: 64, FPS: 30, BitrateKbps: 500}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var bins [7]int
	var first uint32
	stopped := errors.New("collected seven seconds of RTP")
	err := streamGStreamer(ctx, config, source, nil, func(raw []byte) error {
		var packet rtp.Packet
		if err := packet.Unmarshal(raw); err != nil {
			return err
		}
		if packet.Marker {
			if bins[0] == 0 {
				first = packet.Timestamp
			}
			second := (packet.Timestamp - first) / 90000
			if second >= uint32(len(bins)) {
				return stopped
			}
			bins[second]++
		}
		return nil
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("collecting RTP frames: %v", err)
	}
	if bins[0]+bins[1]+bins[2]+bins[3] != 16 {
		t.Fatalf("idle cadence changed: %v", bins)
	}
	if bins[4] < 29 || bins[4] > 35 || bins[5] < 29 || bins[5] > 31 || bins[6] < 29 || bins[6] > 31 {
		t.Fatalf("expected motion to settle at 30 fps immediately after the transition: %v", bins)
	}
}

func TestLinuxGStreamerNegotiatesSquareDesktopPixels(t *testing.T) {
	if os.Getenv("LINZHUO_GST_TEST") != "1" {
		t.Skip("requires GStreamer tools/plugins and FFmpeg for decoding")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	config := Config{Width: 960, Height: 540, FPS: 30, BitrateKbps: 1500, H264Level: 31}
	// Unlike videotestsrc, this source leaves the pixel aspect ratio for the
	// downstream pipeline to choose. PipeWire 1.6 on Mutter supplies this
	// same native BGRA frame and rate, and picks 1/G_MAXINT if unconstrained.
	source := []string{"fakesrc", "sizetype=fixed", "sizemax=3686400", "filltype=zero",
		"format=time", "datarate=110592000", "!", "capsfilter",
		"caps=video/x-raw,format=BGRA,width=1280,height=720,framerate=0/1,max-framerate=60/1," +
			"interlace-mode=progressive,pixel-aspect-ratio=(fraction)[1/2147483647,2147483647/1]"}
	im := decodeFirstFrame(t, ctx, func(stream context.Context, write func([]byte) error) error {
		return streamGStreamer(stream, config, source, nil, write)
	})
	if im.Width != 960 || im.Height != 540 {
		t.Fatalf("desktop output = %dx%d, want 960x540", im.Width, im.Height)
	}
}

func decodeFirstFrame(t *testing.T, ctx context.Context, stream func(context.Context, func([]byte) error) error) image.Config {
	t.Helper()
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	var frame bytes.Buffer
	var depacketizer codecs.H264Packet
	err := stream(streamCtx, func(raw []byte) error {
		var packet rtp.Packet
		if err := packet.Unmarshal(raw); err != nil {
			return err
		}
		data, err := depacketizer.Unmarshal(packet.Payload)
		if err != nil {
			return err
		}
		frame.Write(data)
		if packet.Marker {
			stopStream()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || frame.Len() == 0 {
		t.Fatalf("first frame (%d bytes): %v", frame.Len(), err)
	}
	// Disable SIMD only in the reference decoder. Some emulated CPUs expose
	// vector instructions that the FFmpeg PNG encoder cannot execute reliably.
	decode := ffmpegCommand(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-cpuflags", "0", "-f", "h264",
		"-i", "pipe:0", "-frames:v", "1", "-vcodec", "png", "-f", "image2pipe", "pipe:1")
	decode.Stdin = &frame
	out, err := decode.Output()
	if err != nil {
		t.Fatalf("decode first H.264 frame: %v", err)
	}
	im, err := png.DecodeConfig(bytes.NewReader(out))
	if err != nil || im.Width < 2 || im.Height < 2 {
		t.Fatalf("decoded frame %dx%d, %v", im.Width, im.Height, err)
	}
	return im
}

func TestLinuxFFmpegInput(t *testing.T) {
	list := " D  x11grab      X11 capture\n DE pulse        Pulse audio\n  E xv           XVideo output\n"
	if !hasFFmpegInput(list, "x11grab") || !hasFFmpegInput(list, "pulse") || hasFFmpegInput(list, "xv") {
		t.Fatal("incorrect FFmpeg input device detection")
	}
}

// Run with a private PulseAudio server whose default sink is a null sink.
func TestLinuxPulseAudio(t *testing.T) {
	if os.Getenv("LINZHUO_PULSE_TEST") != "1" {
		t.Skip("requires a test playback sink and FFmpeg with PulseAudio/Opus")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var encoded bytes.Buffer
	ogg, err := oggwriter.NewWith(&encoded, 48000, 2)
	if err != nil {
		t.Fatal(err)
	}
	stream, stop := context.WithCancel(ctx)
	defer stop()
	packets := 0
	err = StreamAudio(stream, "ffmpeg", func(data []byte) error {
		var packet rtp.Packet
		if err := packet.Unmarshal(data); err != nil {
			return err
		}
		if err := ogg.WriteRTP(&packet); err != nil {
			return err
		}
		packets++
		if packets == 10 {
			stop()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || packets < 10 {
		t.Fatalf("received %d Opus RTP packets: %v", packets, err)
	}
	if err := ogg.Close(); err != nil {
		t.Fatal(err)
	}
	decode := ffmpegCommand(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "ogg",
		"-i", "pipe:0", "-f", "s16le", "pipe:1")
	decode.Stdin = &encoded
	pcm, err := decode.Output()
	if err != nil || len(pcm) == 0 {
		t.Fatalf("decode captured Opus into PCM (%d bytes): %v", len(pcm), err)
	}
}
