//go:build darwin && !cgo

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Linzhuo macOS desktop app requires CGO_ENABLED=1 on macOS. Use scripts/build-macos.sh or build ./cmd/lanremote for CLI mode.")
	os.Exit(1)
}
