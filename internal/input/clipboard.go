package input

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxClipboardBytes bounds the UTF-8 text carried over the clipboard channel.
const MaxClipboardBytes = 60 << 10

// A full-sized LF-only payload can double in length when converted to CRLF.
const maxClipboardUnits = 2*MaxClipboardBytes + 1

var (
	// ErrClipboardUnchanged reports that sending Ctrl+C/Cmd+C did not change the OS clipboard.
	ErrClipboardUnchanged = errors.New("clipboard did not change after copy")
	errClipboardTooLarge  = errors.New("clipboard text exceeds the 60 KiB limit")
	errClipboardInvalid   = errors.New("clipboard contains invalid Unicode text")
	clipboardNewlines     = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

func normalizeClipboardText(text string) (string, error) {
	if len(text) > MaxClipboardBytes {
		return "", errClipboardTooLarge
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", errClipboardInvalid
	}
	return clipboardNewlines.Replace(text), nil
}

func encodeWinClipboard(text string) ([]uint16, error) {
	text, err := normalizeClipboardText(text)
	if err != nil {
		return nil, err
	}
	native := strings.ReplaceAll(text, "\n", "\r\n")
	return append(utf16.Encode([]rune(native)), 0), nil
}

func decodeWinClipboard(units []uint16) (string, error) {
	end := slices.Index(units, 0)
	if end == -1 || end >= maxClipboardUnits {
		if len(units) >= maxClipboardUnits {
			return "", errClipboardTooLarge
		}
		return "", errClipboardInvalid
	}
	units = units[:end]
	for i := 0; i < len(units); i++ {
		unit := units[i]
		if unit < 0xd800 || unit > 0xdfff {
			continue
		}
		if unit >= 0xdc00 || i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
			return "", errClipboardInvalid
		}
		i++
	}
	text := clipboardNewlines.Replace(string(utf16.Decode(units)))
	if len(text) > MaxClipboardBytes {
		return "", errClipboardTooLarge
	}
	return text, nil
}
