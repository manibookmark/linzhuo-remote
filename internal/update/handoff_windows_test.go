package update

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	fixtureMarker = "LINZHUO_INSTALLER_MARKER"
	fixtureFlag   = "--test-linzhuo-installer-run"
)

func TestMain(m *testing.M) {
	marker := os.Getenv(fixtureMarker)
	if marker != "" && len(os.Args) >= 2 && os.Args[1] == fixtureFlag {
		_ = os.WriteFile(marker, []byte("launched"), 0600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWindowsStageVerifiesAndLaunchesSignedInstaller(t *testing.T) {
	if testing.Short() {
		t.Skip("launches a signed test executable in a temporary directory")
	}
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installerBytes, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	key, signer := keyPair(t)

	var manifestData []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/linzhuo/updates/windows-amd64.json":
			_, _ = w.Write(manifestData)
		case "/linzhuo/downloads/Linzhuo-0.2.0-windows-x64-setup.exe":
			_, _ = w.Write(installerBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	metadata := assetManifest(server.URL+"/linzhuo/downloads/Linzhuo-0.2.0-windows-x64-setup.exe", installerBytes)
	metadata.Notes = "全新桌面界面与静默更新"
	manifestData = signedEnvelope(t, metadata, signer)

	client, err := newClient("0.1.0", server.URL+"/linzhuo/updates/windows-amd64.json", key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	release, err := client.Check(context.Background())
	if err != nil || release == nil {
		t.Fatalf("unexpected release: %+v, %v", release, err)
	}
	if release.Notes() != "全新桌面界面与静默更新" {
		t.Fatalf("unexpected release notes: %q", release.Notes())
	}

	stage, err := client.stageIn(context.Background(), root, release, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()

	if filepath.Base(stage.Path()) != "Linzhuo-0.2.0-windows-x64-setup.exe" {
		t.Fatalf("unexpected staged installer name: %s", stage.Path())
	}

	marker := filepath.Join(root, "installer-ran")
	t.Setenv(fixtureMarker, marker)
	if err := stage.startWithArgs(fixtureFlag); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(marker); err == nil && bytes.Equal(data, []byte("launched")) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("staged signed installer did not launch")
}
