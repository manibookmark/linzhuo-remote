package update

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func keyPair(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(publicKey), privateKey
}

func signedEnvelope(t *testing.T, metadata manifest, privateKey ed25519.PrivateKey) []byte {
	t.Helper()
	// Sign the actual object bytes, including internal whitespace.
	raw, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Appendf(nil, `{"manifest":%s,"signature":%q}`, raw, base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, raw)))
}

func assetManifest(location string, artifact []byte) manifest {
	digest := sha256.Sum256(artifact)
	return manifest{Version: "v0.2.0", URL: location, SHA256: hex.EncodeToString(digest[:]), Size: int64(len(artifact))}
}

func TestSignedUpdateCheckAndDownload(t *testing.T) {
	key, signer := keyPair(t)
	artifact := bytes.Repeat([]byte("packaged executable"), 4096)
	var data []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/linzhuo/updates/windows-amd64.json":
			_, _ = w.Write(data)
		case "/linzhuo/downloads/Linzhuo-0.2.0.exe":
			if r.Header.Get("Accept-Encoding") != "gzip" {
				t.Error("client did not negotiate automatic gzip decoding")
			}
			w.Header().Set("Content-Encoding", "gzip")
			compressed := gzip.NewWriter(w)
			_, _ = compressed.Write(artifact)
			_ = compressed.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	target := server.URL + "/linzhuo/downloads/Linzhuo-0.2.0.exe"
	data = signedEnvelope(t, assetManifest(target, artifact), signer)
	client, err := newClient("0.1.0", server.URL+"/linzhuo/updates/windows-amd64.json", key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	release, err := client.Check(context.Background())
	if err != nil || release == nil || release.Version() != "0.2.0" {
		t.Fatalf("unexpected release: %+v, %v", release, err)
	}
	var destination bytes.Buffer
	var events []DownloadProgress
	if err := client.download(context.Background(), release, &destination, func(progress DownloadProgress) {
		events = append(events, progress)
	}); err != nil || !bytes.Equal(destination.Bytes(), artifact) {
		t.Fatalf("download length %d: %v", destination.Len(), err)
	}
	size := int64(len(artifact))
	if len(events) < 3 || events[0] != (DownloadProgress{Phase: DownloadTransferring, Total: size}) ||
		events[len(events)-1] != (DownloadProgress{Phase: DownloadVerifying, Received: size, Total: size}) {
		t.Fatalf("unexpected progress sequence: %+v", events)
	}
	var previous int64
	var sawPartial bool
	for _, event := range events {
		if event.Received < previous || event.Received > size || event.Total != size {
			t.Fatalf("progress did not use the signed, decompressed byte count: %+v", events)
		}
		sawPartial = sawPartial || (event.Received > 0 && event.Received < size)
		previous = event.Received
	}
	if !sawPartial {
		t.Fatalf("no progress was reported before validation: %+v", events)
	}
	matchingClient, err := newClient("0.2.0", client.manifestURL.String(), key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	if release, err := matchingClient.Check(context.Background()); err != nil || release != nil {
		t.Fatalf("same version should be ignored: %+v, %v", release, err)
	}
	if err := matchingClient.download(context.Background(), release, &destination, nil); err == nil {
		t.Fatal("downloaded an executable for the same version")
	}
}

func TestUpdateDownloadTimesOutAfterReceivingPartialBody(t *testing.T) {
	key, signer := keyPair(t)
	artifact := []byte("packaged executable")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(artifact[:7])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	client, err := newClient("0.1.0", server.URL+"/linzhuo/updates/current.json", key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	client.downloadIdle = 250 * time.Millisecond
	release, err := client.verify(signedEnvelope(t, assetManifest(server.URL+"/linzhuo/downloads/Linzhuo.exe", artifact), signer))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var destination bytes.Buffer
	var progress DownloadProgress
	err = client.download(ctx, release, &destination, func(event DownloadProgress) { progress = event })
	if !errors.Is(err, ErrDownloadStalled) {
		t.Fatalf("expected idle timeout, got %v", err)
	}
	if progress != (DownloadProgress{Phase: DownloadTransferring, Received: 7, Total: int64(len(artifact))}) || destination.String() != "package" {
		t.Fatalf("unexpected partial download: %+v %q", progress, destination.String())
	}
}

func TestRejectUntrustedManifestMetadata(t *testing.T) {
	key, signer := keyPair(t)
	client, err := newClient("0.1.0", "https://example.test/linzhuo/updates/windows-amd64.json", key, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*manifest){
		"other origin":       func(m *manifest) { m.URL = "https://outside.test/linzhuo/downloads/Linzhuo.exe" },
		"other port":         func(m *manifest) { m.URL = "https://example.test:444/linzhuo/downloads/Linzhuo.exe" },
		"cleartext":          func(m *manifest) { m.URL = "http://example.test/linzhuo/downloads/Linzhuo.exe" },
		"other folder":       func(m *manifest) { m.URL = "https://example.test/other/Linzhuo.exe" },
		"encoded traversal":  func(m *manifest) { m.URL = "https://example.test/linzhuo/downloads/%2e%2e/Linzhuo.exe" },
		"query parameter":    func(m *manifest) { m.URL += "?redirect=https://outside.test" },
		"oversized payload":  func(m *manifest) { m.Size = maxExecutableBytes + 1 },
		"oversized checksum": func(m *manifest) { m.SHA256 = strings.Repeat("a", 128) },
		"unstable version":   func(m *manifest) { m.Version = "0.2.0-rc.1" },
	} {
		t.Run(name, func(t *testing.T) {
			metadata := assetManifest("https://example.test/linzhuo/downloads/Linzhuo.exe", []byte("exe"))
			mutate(&metadata)
			if _, err := client.verify(signedEnvelope(t, metadata, signer)); err == nil {
				t.Fatal("accepted unsafe signed metadata")
			}
		})
	}
	data := signedEnvelope(t, assetManifest("https://example.test/linzhuo/downloads/Linzhuo.exe", []byte("exe")), signer)
	tampered := bytes.Replace(data, []byte("0.2.0"), []byte("9.2.0"), 1)
	if _, err := client.verify(tampered); err == nil {
		t.Fatal("accepted a changed manifest")
	}
}

func TestUpdateRejectsRedirectAndInvalidPayload(t *testing.T) {
	key, signer := keyPair(t)
	var envelope []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/linzhuo/updates/current.json":
			_, _ = w.Write(envelope)
		case "/linzhuo/updates/redirect.json", "/linzhuo/downloads/redirect.exe":
			http.Redirect(w, r, "/linzhuo/downloads/unsafe.exe", http.StatusFound)
		case "/linzhuo/downloads/unsafe.exe":
			_, _ = w.Write([]byte("bad"))
		case "/linzhuo/downloads/too-long.exe":
			_, _ = w.Write([]byte("exec and trailing data"))
		}
	}))
	defer server.Close()
	redirectClient, err := newClient("0.1.0", server.URL+"/linzhuo/updates/redirect.json", key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := redirectClient.Check(context.Background()); err == nil {
		t.Fatal("followed a manifest redirect")
	}
	client, err := newClient("0.1.0", server.URL+"/linzhuo/updates/current.json", key, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"redirect.exe", "unsafe.exe", "too-long.exe"} {
		t.Run(name, func(t *testing.T) {
			envelope = signedEnvelope(t, assetManifest(server.URL+"/linzhuo/downloads/"+name, []byte("exe")), signer)
			release, err := client.Check(context.Background())
			if err != nil || release == nil {
				t.Fatalf("manifest check: %v", err)
			}
			if err := client.download(context.Background(), release, &bytes.Buffer{}, nil); err == nil {
				t.Fatal("accepted an invalid update payload")
			}
		})
	}
}

func TestIsNewerVersion(t *testing.T) {
	if !IsNewerVersion("0.7.7", "0.7.6") {
		t.Fatal("expected 0.7.7 > 0.7.6")
	}
	if !IsNewerVersion("v0.8.0", "0.7.9") {
		t.Fatal("expected v0.8.0 > 0.7.9")
	}
	if IsNewerVersion("0.7.6", "0.7.6") {
		t.Fatal("expected equal versions to return false")
	}
	if IsNewerVersion("0.7.5", "0.7.6") {
		t.Fatal("expected older version to return false")
	}
	if IsNewerVersion("dev", "0.7.6") {
		t.Fatal("expected invalid version to return false")
	}
}
