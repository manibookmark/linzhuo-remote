package linuxdesktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTakePortalRestoreToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Linzhuo", "portal-restore-token")
	if err := savePortalRestoreToken(path, "saved"); err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 2)
	for range 2 {
		go func() { results <- takePortalRestoreToken(path) }()
	}
	first, second := <-results, <-results
	if first+second != "saved" {
		t.Fatalf("two callers obtained %q and %q", first, second)
	}

	for _, invalid := range [][]byte{{0xff}, {'a', 0, 'b'}} {
		if err := os.WriteFile(path, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if got := takePortalRestoreToken(path); got != "" {
			t.Errorf("submitted corrupt token %q", got)
		}
	}
}
