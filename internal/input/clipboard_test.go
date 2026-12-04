package input

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestClipboardUnicodeAndNewlines(t *testing.T) {
	encoded, err := encodeWinClipboard("中文🙂\r\nA\rB\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []uint16{0x4e2d, 0x6587, 0xd83d, 0xde42, '\r', '\n', 'A', '\r', '\n', 'B', '\r', '\n', 0}
	if !slices.Equal(encoded, want) {
		t.Fatalf("UTF-16 = %x, want %x", encoded, want)
	}
	text, err := decodeWinClipboard(append(encoded, 0xffff))
	if err != nil || text != "中文🙂\nA\nB\n" {
		t.Fatalf("decoded = %q, %v", text, err)
	}
	text, err = decodeWinClipboard([]uint16{0})
	if err != nil || text != "" {
		t.Fatalf("empty text = %q, %v", text, err)
	}
}

func TestClipboardRejectsOversizeAndInvalidText(t *testing.T) {
	if _, err := encodeWinClipboard(strings.Repeat("甲", MaxClipboardBytes/3+1)); !errors.Is(err, errClipboardTooLarge) {
		t.Fatalf("oversize text error = %v", err)
	}
	for _, text := range []string{"\xff", "a\x00b"} {
		if _, err := encodeWinClipboard(text); !errors.Is(err, errClipboardInvalid) {
			t.Fatalf("encoding %q: error = %v", text, err)
		}
	}
	for _, text := range [][]uint16{{'a'}, {0xd800, 0}, {0xdc00, 0}, {0xd800, 'a', 0}} {
		if _, err := decodeWinClipboard(text); !errors.Is(err, errClipboardInvalid) {
			t.Fatalf("decoding %x: error = %v", text, err)
		}
	}
	if _, err := decodeWinClipboard(make([]uint16, maxClipboardUnits+1)); err != nil {
		t.Fatalf("empty text with extra allocated space: %v", err)
	}
	oversize := make([]uint16, MaxClipboardBytes/3+2)
	for i := range oversize[:len(oversize)-1] {
		oversize[i] = 0x7532
	}
	if _, err := decodeWinClipboard(oversize); !errors.Is(err, errClipboardTooLarge) {
		t.Fatalf("expanded text error = %v", err)
	}
}

func TestClipboardMaxNewlinePayload(t *testing.T) {
	text := strings.Repeat("\n", MaxClipboardBytes)
	encoded, err := encodeWinClipboard(text)
	if err != nil || len(encoded) != maxClipboardUnits {
		t.Fatalf("encoded units = %d, error = %v", len(encoded), err)
	}
	decoded, err := decodeWinClipboard(encoded)
	if err != nil || decoded != text {
		t.Fatalf("decoded bytes = %d, error = %v", len(decoded), err)
	}
}
