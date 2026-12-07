package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"lanremote/internal/diag"
)

func TestLinuxDesktopLogRotatesAtStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "linzhuo.log")
	initial, err := openLinuxDesktopLog(path)
	if err != nil {
		t.Fatal(err)
	}
	const previousSize = 2<<20 + 1
	if err := initial.Truncate(previousSize); err != nil {
		initial.Close()
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := openLinuxDesktopLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	current, err := next.Stat()
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path + ".old")
	if err != nil {
		t.Fatal(err)
	}
	if current.Size() != 0 || old.Size() != previousSize || current.Mode().Perm()&0o077 != 0 || old.Mode().Perm()&0o077 != 0 {
		t.Fatalf("current=%d bytes, %o; old=%d bytes, %o", current.Size(), current.Mode().Perm(), old.Size(), old.Mode().Perm())
	}
}

func TestLinuxDesktopLogFallsBackAfterFileWriteFailure(t *testing.T) {
	file, err := openLinuxDesktopLog(filepath.Join(t.TempDir(), "linzhuo.log"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	previous := diag.LogFile()
	diag.SetLogFile(file.Name())
	t.Cleanup(func() { diag.SetLogFile(previous) })

	var captured bytes.Buffer
	sink := &linuxDesktopLog{file: file, fallback: &captured}
	line := []byte("log after disk write failure\n")
	if n, err := sink.Write(line); err != nil || n != len(line) {
		t.Fatalf("fallback write: n=%d, err=%v", n, err)
	}
	if diag.LogFile() != "" || !bytes.HasSuffix(captured.Bytes(), line) {
		t.Fatalf("fallback file=%q, output=%q", diag.LogFile(), captured.String())
	}
}
