package host

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"lanremote/internal/pairing"
)

func TestDiscoveryClientTLS(t *testing.T) {
	setProfile := func() {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("LocalAppData", dir)
	}
	setProfile()
	var invite pairing.Invite
	received := make(chan string, 4)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- requestDeviceFingerprint(r)
		json.NewEncoder(w).Encode(map[string]string{"invite": invite.String()})
	}))
	var cert tls.Certificate
	var err error
	invite, cert, err = pairing.New(server.Listener.Addr().(*net.TCPAddr).AddrPort())
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequestClientCert}
	server.StartTLS()
	defer server.Close()
	request := func(name string) string {
		t.Helper()
		if _, err := requestConnection(t.Context(), invite, name); err != nil {
			t.Fatal(err)
		}
		return <-received
	}
	first := request("desktop")
	if hexID, err := hex.DecodeString(first); err != nil || len(hexID) != 32 {
		t.Fatal("missing SHA-256 device identity")
	}
	if request("renamed") != first {
		t.Fatal("reconnected controller lost its identity")
	}
	setProfile()
	if next := request("desktop"); next == first || next == "" {
		t.Fatal("second profile claiming the same name must prove a different identity")
	}
	legacy := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig(), DisableKeepAlives: true}}
	resp, err := legacy.Post(server.URL+"/request", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if <-received != "" {
		t.Fatal("legacy client received a rememberable identity")
	}
	wrongServer := invite
	wrongServer.Fingerprint[0] ^= 1
	if _, err := requestConnection(t.Context(), wrongServer, "desktop"); err == nil || len(received) != 0 {
		t.Fatal("request sent without verifying host certificate pin")
	}
}

func TestConcurrentDiscoveryIdentity(t *testing.T) {
	// Simultaneous first use from separate application processes must never
	// send different keys or expose a partly written seed.
	if path := os.Getenv("LINZHUO_TEST_DISCOVERY_KEY"); path != "" {
		cert, err := loadDiscoveryCertificate(path)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(os.Getenv("LINZHUO_TEST_DISCOVERY_SPKI"), leaf.RawSubjectPublicKeyInfo, 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	root := t.TempDir()
	path := filepath.Join(root, "profile", "discovery.key")
	var processes []*exec.Cmd
	var outputs []string
	for _, name := range []string{"first", "second", "third"} {
		out := filepath.Join(root, name)
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConcurrentDiscoveryIdentity$")
		cmd.Env = append(os.Environ(), "LINZHUO_TEST_DISCOVERY_KEY="+path, "LINZHUO_TEST_DISCOVERY_SPKI="+out)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, out)
		processes = append(processes, cmd)
	}
	var publicKey string
	for i, cmd := range processes {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		spki, err := os.ReadFile(outputs[i])
		if err != nil || len(spki) == 0 || (i > 0 && string(spki) != publicKey) {
			t.Fatal("processes disagreed on persistent client key", err)
		}
		publicKey = string(spki)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("seed file must be private", err)
		}
	}
}
