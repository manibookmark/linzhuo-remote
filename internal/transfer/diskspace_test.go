package transfer

import (
	"errors"
	"testing"
)

func TestEnsureFreeSpaceRejectsHugeRequest(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureFreeSpace(dir, 0); err != nil {
		t.Fatalf("zero-byte check failed: %v", err)
	}
	if err := EnsureFreeSpace(dir, 1<<60); !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("expected ErrInsufficientSpace for 1 EiB request, got: %v", err)
	}
}
