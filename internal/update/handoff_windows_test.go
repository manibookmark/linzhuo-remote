package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const (
	fixturePath   = "LINZHUO_UPDATE_FIXTURE_PATH"
	fixtureKey    = "LINZHUO_UPDATE_FIXTURE_KEY"
	fixtureParent = "--test-linzhuo-update-parent"
	fixtureStage  = stagePrefix + "1"
)

func TestMain(m *testing.M) {
	directory := os.Getenv(fixturePath)
	if directory == "" || len(os.Args) < 2 {
		os.Exit(m.Run())
	}
	PublicKey = os.Getenv(fixtureKey)
	BuildVersion = "0.2.0"
	var err error
	switch os.Args[1] {
	case fixtureParent:
		BuildVersion = "0.1.0"
		stage := &Stage{dir: filepath.Join(directory, fixtureStage), target: filepath.Join(directory, appExeName)}
		err = stage.Start()
	case ApplyArg:
		err = ApplyWindows(os.Args[2])
	case CleanupArg:
		CleanupWindows(context.Background(), os.Args[2])
		err = os.WriteFile(filepath.Join(directory, "restarted"), nil, 0600)
	default:
		os.Exit(m.Run())
	}
	if err != nil {
		_ = os.WriteFile(filepath.Join(directory, "failed"), []byte(err.Error()), 0600)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestWindowsUpdateWaitsReplacesAndRelaunches(t *testing.T) {
	if testing.Short() {
		t.Skip("launches the packaged Windows helper in a temporary directory")
	}
	root := t.TempDir()
	// Windows can report the temporary directory using short path names.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, fixtureStage)
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, appExeName)
	if err := os.WriteFile(target, old, 0700); err != nil {
		t.Fatal(err)
	}
	newBytes := append(bytes.Clone(old), []byte("Linzhuo signed update test payload\n")...)
	if err := os.WriteFile(filepath.Join(directory, updateExeName), newBytes, 0700); err != nil {
		t.Fatal(err)
	}
	key, signer := keyPair(t)
	metadata := assetManifest("https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-test.exe", newBytes)
	if err := os.WriteFile(filepath.Join(directory, manifestName), signedEnvelope(t, metadata, signer), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, target, fixtureParent)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), fixturePath+"="+root, fixtureKey+"="+key)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch staged helper: %v\n%s", err, output)
	}
	for ctx.Err() == nil {
		if message, err := os.ReadFile(filepath.Join(root, "failed")); err == nil {
			t.Fatalf("update helper reported: %s", message)
		}
		if _, err := os.Stat(filepath.Join(root, "restarted")); err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("updated process did not relaunch and clean its helper")
	}
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, newBytes) {
		t.Fatalf("installed update bytes differ: %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("update temporary directory was not removed: %v", err)
	}
}
