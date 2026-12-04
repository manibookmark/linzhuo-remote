package capture

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const fixtureExecutable = "verified executable fixture"

func setupRuntime(t *testing.T, names ...string) ([]byte, runtimeArchive) {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(fixtureExecutable)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(archive.Bytes())
	exeHash := sha256.Sum256([]byte(fixtureExecutable))
	return archive.Bytes(), runtimeArchive{
		size:         int64(archive.Len()),
		digest:       hex.EncodeToString(hash[:]),
		member:       "release/bin/ffmpeg.exe",
		memberSize:   int64(len(fixtureExecutable)),
		memberDigest: hex.EncodeToString(exeHash[:]),
	}
}

func TestRuntimeInstallRepairsCache(t *testing.T) {
	archive, want := setupRuntime(t, "release/bin/ffprobe.exe", "release/bin/ffmpeg.exe", "README.txt")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if encoding := r.Header.Get("Accept-Encoding"); encoding != "identity" {
			t.Errorf("unexpected encoding %q", encoding)
		}
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	want.url = server.URL
	cache := t.TempDir()
	target := filepath.Join(cache, "ffmpeg.exe")
	if err := os.WriteFile(target, []byte(strings.Repeat("x", len(fixtureExecutable))), 0600); err != nil {
		t.Fatal(err)
	}
	var downloads int
	for range 2 {
		got, err := installRuntime(context.Background(), server.Client(), cache, want, func(p RuntimeProgress) {
			if p.Phase == "downloading" && p.Received == 0 {
				downloads++
			}
		})
		if err != nil || got != target {
			t.Fatalf("installRuntime() = %q, %v", got, err)
		}
	}
	if got := requests.Load(); got != 1 || downloads != 1 {
		t.Fatalf("reused cache made %d requests and %d notifications", got, downloads)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != fixtureExecutable {
		t.Fatalf("unexpected installed executable: %q, %v", data, err)
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 1 || entries[0].Name() != "ffmpeg.exe" {
		t.Fatalf("unexpected cache entries: %v, %v", entries, err)
	}
}

func TestRuntimeRejectsInvalidRelease(t *testing.T) {
	for _, test := range []string{"archive hash", "member hash", "duplicate", "missing"} {
		t.Run(test, func(t *testing.T) {
			names := []string{"release/bin/ffmpeg.exe"}
			if test == "duplicate" {
				names = append(names, names[0])
			}
			if test == "missing" {
				names[0] = "other/ffmpeg.exe"
			}
			archive, want := setupRuntime(t, names...)
			if test == "member hash" {
				want.memberDigest = strings.Repeat("0", 64)
			}
			if test == "archive hash" {
				want.digest = strings.Repeat("0", 64)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
				_, _ = w.Write(archive)
			}))
			defer server.Close()
			want.url = server.URL
			cache := t.TempDir()
			if _, err := installRuntime(context.Background(), server.Client(), cache, want, nil); err == nil {
				t.Fatal("invalid runtime was installed")
			}
			entries, err := os.ReadDir(cache)
			if err != nil || len(entries) != 0 {
				t.Fatalf("wrote unexpected cache entries: %v, %v", entries, err)
			}
		})
	}
}

func TestRuntimeCancellationDoesNotInstall(t *testing.T) {
	_, want := setupRuntime(t, "release/bin/ffmpeg.exe")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cache := filepath.Join(t.TempDir(), "not-created")
	if _, err := installRuntime(ctx, nil, cache, want, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation error %v", err)
	}
	if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled runtime download created the cache directory: %v", err)
	}
}

func TestRuntimeRedirectsStayOnOfficialTLSHosts(t *testing.T) {
	original, err := http.NewRequest(http.MethodGet, windowsFFmpeg.fallback.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		url     string
		allowed bool
	}{
		{"https://release-assets.githubusercontent.com/github-production-release-asset/x", true},
		{"https://objects.githubusercontent.com/release.zip", true},
		{"http://release-assets.githubusercontent.com/release.zip", false},
		{"https://release-assets.githubusercontent.com:444/release.zip", false},
		{"https://github.com/WrongProject/project/releases/download/v1/ffmpeg.zip", false},
		{"https://example.com/ffmpeg.zip", false},
	} {
		req, err := http.NewRequest(http.MethodGet, test.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := runtimeRedirect(req, []*http.Request{original}) == nil; got != test.allowed {
			t.Errorf("redirect to %s allowed = %t", test.url, got)
		}
	}
}
