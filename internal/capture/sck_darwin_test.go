//go:build darwin && cgo

package capture

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSCKAudioCloseIsSafeDuringRead(t *testing.T) {
	reader, writer, err := openSCKPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(writer)
	// A zero native handle allows the ownership test to run without macOS
	// screen capture permission or an active ScreenCaptureKit session.
	stream := &sckAudioStream{reader: reader}
	defer stream.Close()
	readDone := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := stream.reader.Read(b[:])
		readDone <- err
	}()
	var closers sync.WaitGroup
	for range 2 {
		closers.Go(stream.Close)
	}
	closers.Wait()
	select {
	case err := <-readDone:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("read after Close returned %v, want os.ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not release the pipe reader")
	}
	suppressed, err := unix.FcntlInt(uintptr(writer), unix.F_GETNOSIGPIPE, 0)
	if err != nil || suppressed != 1 {
		t.Fatalf("F_GETNOSIGPIPE = %d, %v, want 1, nil", suppressed, err)
	}
	if _, err := unix.Write(writer, []byte{1}); !errors.Is(err, unix.EPIPE) {
		t.Fatalf("write after reader Close returned %v, want EPIPE", err)
	}
}
