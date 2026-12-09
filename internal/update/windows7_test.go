package update

import (
	"strings"
	"testing"
)

// Win7 bundles a browser runtime. Its size and filename rules must never apply
// to the desktop and service update feeds used by existing installations.
func TestWindows7Channel(t *testing.T) {
	key, signer := keyPair(t)
	const base = "https://example.test/linzhuo/"
	for _, arch := range []string{"x64", "x86"} {
		client, err := newClient("2026.12.9", base+"updates/windows7-"+arch+".json", key, nil)
		if err != nil {
			t.Fatal(err)
		}
		client.win7Arch = arch
		name := "Linzhuo-2026.12.10-win7-SP1-" + arch + "-setup.exe"
		meta := assetManifest(base+"downloads/"+name, []byte("fixture"))
		meta.Version = "2026.12.10"
		meta.Size = 150 << 20
		if _, err := client.verify(signedEnvelope(t, meta, signer)); err != nil {
			t.Fatal(err)
		}
		other := map[string]string{"x64": "x86", "x86": "x64"}[arch]
		for _, incorrect := range []string{
			strings.Replace(name, arch, other, 1),
			strings.Replace(name, "2026.12.10", "2026.12.11", 1),
			"Linzhuo-0.9.6-windows-x64-setup.exe",
			"Linzhuo-0.9.6-windows-online-setup.exe",
		} {
			meta.URL = base + "downloads/" + incorrect
			if _, err := client.verify(signedEnvelope(t, meta, signer)); err == nil {
				t.Fatalf("%s feed accepted %s", arch, incorrect)
			}
		}
	}
}
