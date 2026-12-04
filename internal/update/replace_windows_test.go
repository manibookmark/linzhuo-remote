package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageRefusesTamperedInstallerBeforeLaunch(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, stagePrefix+"123")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, signer := keyPair(t)
	client, err := newClient("0.1.0", "https://yl.zj-ai.cn/linzhuo/updates/windows-amd64.json", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	goodPayload := []byte("signed installer payload")
	metadata := assetManifest("https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-0.2.0-windows-x64-setup.exe", goodPayload)
	if err := os.WriteFile(filepath.Join(dir, manifestName), signedEnvelope(t, metadata, signer), 0600); err != nil {
		t.Fatal(err)
	}

	stage := &Stage{dir: dir, exeName: "Linzhuo-0.2.0-windows-x64-setup.exe", client: client}
	if err := os.WriteFile(stage.Path(), []byte("tampered payload"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := stage.startWithArgs("/VERYSILENT"); err == nil {
		t.Fatal("launched a tampered staged installer")
	}
}
