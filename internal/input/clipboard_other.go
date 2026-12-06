//go:build !windows && !darwin

package input

import (
	"context"
	"errors"
)

var errClipboardUnsupported = errors.New("text clipboard requires a Windows host")

func (*Controller) ClipboardAvailable() bool                           { return false }
func (*Controller) ClipboardPaste(context.Context, string) error       { return errClipboardUnsupported }
func (*Controller) ClipboardCopy(context.Context) (string, error)      { return "", errClipboardUnsupported }
func (*Controller) ClipboardRead(context.Context) (string, error)      { return "", errClipboardUnsupported }
func (*Controller) ClipboardWrite(context.Context, string) error       { return errClipboardUnsupported }
func (*Controller) ClipboardReadFiles(context.Context) ([]string, error) {
	return nil, errClipboardUnsupported
}
func (*Controller) ClipboardWriteFiles(context.Context, []string) error {
	return errClipboardUnsupported
}
func (*Controller) ClipboardPasteFiles(context.Context, []string) error {
	return errClipboardUnsupported
}
func (*Controller) ClipboardCopyAny(context.Context) (string, []string, error) {
	return "", nil, errClipboardUnsupported
}
