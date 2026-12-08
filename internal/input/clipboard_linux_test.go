package input

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestX11Clipboard(t *testing.T) {
	if os.Getenv("LINZHUO_X11_TEST") != "1" {
		t.Skip("requires an isolated Xvfb server")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.ClipboardAvailable() {
		t.Fatal("XFIXES and xclip required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before := c.ClipboardSeq()
	if err := c.ClipboardPaste(ctx, "中文🙂\r\n两行\n"); err != nil {
		t.Fatal(err)
	}
	got, files, err := c.ClipboardWaitCopy(ctx, before)
	if err != nil || got != "中文🙂\n两行\n" || len(files) != 0 {
		t.Fatalf("remote selection = %q, files=%v, err=%v", got, files, err)
	}
	// A new selection must be observed even if the user copies identical text.
	before = c.ClipboardSeq()
	cmd := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-in")
	cmd.Stdin = strings.NewReader(got)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	got, _, err = c.ClipboardWaitCopy(ctx, before)
	if err != nil || got != "中文🙂\n两行\n" {
		t.Fatalf("repeat copy = %q, %v", got, err)
	}
	// Ctrl+C on an empty root window must leave the previous clipboard alone.
	if _, err := c.ClipboardCopy(ctx); !errors.Is(err, ErrClipboardUnchanged) {
		t.Fatalf("unchanged copy: %v", err)
	}
}
