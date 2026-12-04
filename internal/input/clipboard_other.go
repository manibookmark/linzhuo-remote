//go:build !windows

package input

import (
	"context"
	"errors"
)

var errClipboardUnsupported = errors.New("text clipboard requires a Windows host")

func (*Controller) ClipboardAvailable() bool                      { return false }
func (*Controller) ClipboardPaste(context.Context, string) error  { return errClipboardUnsupported }
func (*Controller) ClipboardCopy(context.Context) (string, error) { return "", errClipboardUnsupported }
func (*Controller) ClipboardRead(context.Context) (string, error) { return "", errClipboardUnsupported }
func (*Controller) ClipboardWrite(context.Context, string) error  { return errClipboardUnsupported }
