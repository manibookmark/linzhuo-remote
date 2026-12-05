//go:build windows

package capture

import (
	"strings"
	"testing"
)

func TestEnumerateDXGIAdaptersLive(t *testing.T) {
	adapters := EnumerateDXGIAdapters()
	if len(adapters) == 0 {
		t.Fatal("expected at least one DXGI adapter on Windows")
	}
	summary := formatDXGISummary(adapters)
	t.Logf("live DXGI summary: %s", summary)
	diag := DesktopDiagnostics().Format()
	t.Logf("live DesktopDiagnostics: %s", diag)
	if !strings.Contains(diag, "dxgi=") {
		t.Fatalf("DesktopDiagnostics().Format() missing dxgi= summary: %s", diag)
	}
}
