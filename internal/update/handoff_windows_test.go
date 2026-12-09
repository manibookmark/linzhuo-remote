package update

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const fixtureMarker = "LINZHUO_INSTALLER_MARKER"

func TestMain(m *testing.M) {
	marker := os.Getenv(fixtureMarker)
	if marker != "" && len(os.Args) >= 2 && (os.Args[1] == "/SILENT" || os.Args[1] == "/WIN7UPDATE") {
		_ = os.WriteFile(marker, []byte(strings.Join(os.Args[1:], " ")), 0600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWindowsStageVerifiesAndLaunchesSignedInstaller(t *testing.T) {
	if testing.Short() {
		t.Skip("launches a signed test executable in a temporary directory")
	}
	for _, arch := range []string{"", "x64", "x86"} {
		t.Run("installer-"+arch, func(t *testing.T) { testInstallerHandoff(t, arch) })
	}
}

func testInstallerHandoff(t *testing.T, win7Arch string) {
	feed := "/linzhuo/updates/windows-amd64.json"
	name := "Linzhuo-0.2.0-windows-x64-setup.exe"
	expectedArgs := strings.Join(silentInstallerArgs, " ")
	if win7Arch != "" {
		feed = "/linzhuo/updates/windows7-" + win7Arch + ".json"
		name = "Linzhuo-0.2.0-win7-SP1-" + win7Arch + "-setup.exe"
		expectedArgs = "/WIN7UPDATE " + expectedArgs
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
	if runtime.GOARCH == "386" {
		installerBytes = asInvokerFixture(t, root, installerBytes)
	}
	key, signer := keyPair(t)

	var manifestData []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case feed:
			_, _ = w.Write(manifestData)
		case "/linzhuo/downloads/" + name:
			_, _ = w.Write(installerBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	metadata := assetManifest(server.URL+"/linzhuo/downloads/"+name, installerBytes)
	metadata.Notes = "全新桌面界面与静默更新"
	manifestData = signedEnvelope(t, metadata, signer)

	client, err := newClient("0.1.0", server.URL+feed, key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	client.win7Arch = win7Arch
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

	if filepath.Base(stage.Path()) != name {
		t.Fatalf("unexpected staged installer name: %s", stage.Path())
	}

	marker := filepath.Join(root, "installer-ran")
	t.Setenv(fixtureMarker, marker)
	if err := stage.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(marker); err == nil && len(data) > 0 {
			if string(data) != expectedArgs {
				t.Fatalf("installer received %q, expected %q", data, expectedArgs)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("staged signed installer did not launch")
}

// The 32-bit Go test binary has no application manifest. Give the fixture
// the same non-elevated execution level as the real Inno installer before
// giving it a setup.exe filename, which triggers Windows installer detection.
func asInvokerFixture(t *testing.T, root string, executable []byte) []byte {
	t.Helper()
	name := filepath.Join(root, "fixture.exe")
	// The resource editor rewrites the PE layout and drops external COFF
	// symbols. Windows does not use the test binary's COFF debug table.
	peOffset := int(binary.LittleEndian.Uint32(executable[0x3c:]))
	clear(executable[peOffset+12 : peOffset+20])
	if err := os.WriteFile(name, executable, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	dll := windows.NewLazySystemDLL("kernel32.dll")
	update, _, err := dll.NewProc("BeginUpdateResourceW").Call(uintptr(unsafe.Pointer(p)), 0)
	if update == 0 {
		t.Fatal(err)
	}
	data := []byte(`<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0"><trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security></trustInfo></assembly>`)
	end := dll.NewProc("EndUpdateResourceW")
	ok, _, err := dll.NewProc("UpdateResourceW").Call(update, 24, 1, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	if ok == 0 {
		_, _, _ = end.Call(update, 1)
		t.Fatal(err)
	}
	if ok, _, err := end.Call(update, 0); ok == 0 {
		t.Fatal(err)
	}
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
