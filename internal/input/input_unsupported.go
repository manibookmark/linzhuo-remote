//go:build !windows && !darwin

package input

import "errors"

var errUnsupported = errors.New("remote input requires Windows or macOS")

type nativeInput struct{}

func openNativeInput() (nativeInput, error)   { return nativeInput{}, errUnsupported }
func (*nativeInput) move(Event, int) error    { return errUnsupported }
func (*nativeInput) button(Event, bool) error { return errUnsupported }
func (*nativeInput) key(Event, bool) error    { return errUnsupported }
func (*nativeInput) wheel(Event) error        { return errUnsupported }
func (*nativeInput) reset()                   {}
func (*nativeInput) sas() error               { return errUnsupported }
