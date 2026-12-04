package transfer

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNameRejectsPathsAndDeviceNames(t *testing.T) {
	const name = "预算 2026+.xlsx"
	if decoded, err := ParseName(url.PathEscape(name)); err != nil || decoded != name {
		t.Fatalf("filename decoded as %q with %v", decoded, err)
	}
	for _, name := range []string{"..", "../out.txt", `..\out.txt`, `C:\out.txt`, "file.txt:secret", "bad\x00name", "hidden.", "NUL.txt", "COM¹.txt", "LPT9"} {
		if _, err := ParseName(url.PathEscape(name)); err == nil {
			t.Errorf("accepted invalid name %q", name)
		}
	}
	if _, err := ParseName("%ZZ"); err == nil {
		t.Error("accepted invalid URL escaping")
	}
}

func TestReceiveDoesNotOverwriteAndCleansPartialFiles(t *testing.T) {
	ctx := context.Background()
	downloads := t.TempDir()
	result, err := Receive(ctx, downloads, "notes.txt", strings.NewReader("first"), 5)
	if err != nil || result != (Result{Name: "notes.txt", Size: 5}) {
		t.Fatalf("first file result = %+v, %v", result, err)
	}
	result, err = Receive(ctx, downloads, "notes.txt", strings.NewReader("second"), 6)
	if err != nil || result != (Result{Name: "notes (2).txt", Size: 6}) {
		t.Fatalf("duplicate file result = %+v, %v", result, err)
	}
	if _, err = Receive(ctx, downloads, "truncated.txt", strings.NewReader("short"), 99); !errors.Is(err, io.EOF) {
		t.Fatalf("truncated transfer error = %v", err)
	}
	target := filepath.Join(downloads, "Linzhuo")
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected completed/partial files: %v, %v", entries, err)
	}
	for name, want := range map[string]string{"notes.txt": "first", "notes (2).txt": "second"} {
		data, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(data) != want {
			t.Fatalf("%q is %q, %v", name, data, err)
		}
	}
}
