package input

import (
	"syscall"
	"testing"
	"unsafe"
)

func TestWindowsClipboardSymbols(t *testing.T) {
	for _, procedure := range []*syscall.LazyProc{
		openClipboard, closeClipboard, emptyClipboard, getClipboardData, setClipboardData, clipboardSequence,
		availableClipboardFormat, createClipboardWindow, destroyClipboardWindow, getAsyncKeyState,
		globalAlloc, globalFree, globalSize, globalLock, globalUnlock, moveMemory,
	} {
		if err := procedure.Find(); err != nil {
			t.Errorf("%s: %v", procedure.Name, err)
		}
	}
}

func TestClipboardChordKeepsHeldControl(t *testing.T) {
	for _, ctrlHeld := range []bool{true, false} {
		packets := winClipboardChord(vkC, ctrlHeld)
		wantKeys := []uint16{vkLeftControl, vkC, vkC, vkLeftControl}
		if ctrlHeld {
			wantKeys = []uint16{vkC, vkC}
		}
		if len(packets) != len(wantKeys) {
			t.Fatalf("held Ctrl=%v: got %d packets, want %d", ctrlHeld, len(packets), len(wantKeys))
		}
		for i, packet := range packets {
			key := *(*winKeyboardInput)(unsafe.Pointer(&packet.data))
			if packet.kind != winKeyboard || key.virtualKey != wantKeys[i] || (key.flags&winKeyUp != 0) != (i >= len(packets)/2) {
				t.Fatalf("held Ctrl=%v: unexpected packet %d: %+v", ctrlHeld, i, key)
			}
		}
	}
}

func TestClipboardPartialSendReleasesOnlySynthesizedKeys(t *testing.T) {
	for sent, want := range []int{4, 3, 2, 3, 4} {
		if got := pendingClipboardRelease(sent, 2); got != want {
			t.Errorf("sent %d of 4: releases start at %d, want %d", sent, got, want)
		}
	}
	for sent, want := range []int{2, 1, 2} {
		if got := pendingClipboardRelease(sent, 1); got != want {
			t.Errorf("sent %d of 2: releases start at %d, want %d", sent, got, want)
		}
	}
}

func TestMouseReleaseMovesToFinalPositionFirst(t *testing.T) {
	packets := winButtonPackets(Event{X: 1, Y: 0.5, Button: 0}, true)
	if len(packets) != 2 || packets[0].data.flags != winMove|winAbsolute|winMoveNoCoalesce ||
		packets[0].data.x != 65535 || packets[0].data.y != 32768 || packets[1].data.flags != winButtons[0][1] {
		t.Fatalf("positioned button release packets = %+v", packets)
	}
	packets = winButtonPackets(Event{Button: 0}, false)
	if len(packets) != 1 || packets[0].data.flags != winButtons[0][1] {
		t.Fatalf("disconnect button release packets = %+v", packets)
	}
}
