package update

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceKeepsPriorFileUnlessDigestMatches(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, stagePrefix+"123")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stage := &Stage{dir: dir, target: filepath.Join(root, appExeName)}
	if err := os.WriteFile(stage.target, []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stage.exe(), []byte("bad"), 0700); err != nil {
		t.Fatal(err)
	}
	release := &Release{size: 3, digest: sha256.Sum256([]byte("new"))}
	if err := stage.replace(release); err == nil {
		t.Fatal("replaced installed app using a modified stage executable")
	}
	if installed, err := os.ReadFile(stage.target); err != nil || string(installed) != "old" {
		t.Fatalf("installed app after failed install: %q, %v", installed, err)
	}
	if err := os.WriteFile(stage.exe(), []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := stage.replace(release); err != nil {
		t.Fatal(err)
	}
	if installed, err := os.ReadFile(stage.target); err != nil || string(installed) != "new" {
		t.Fatalf("installed app after successful install: %q, %v", installed, err)
	}
}
