package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

// This exercises the encrypted offer, fixed UDP listener, media, control and
// release lifecycle without requiring a display or sending system input.
func TestLoopbackSession(t *testing.T) {
	t.Run("manual", func(t *testing.T) { testLoopbackSession(t, Options{restrictedHost: true}, false) })
	t.Run("approved", func(t *testing.T) { testLoopbackSession(t, Options{approvals: true}, false) })
	t.Run("owner-only service", func(t *testing.T) { testLoopbackSession(t, Options{approvals: true, requireInvite: true}, false) })
	t.Run("Linux desktop consent", func(t *testing.T) {
		testLoopbackSession(t, Options{restrictedHost: true, confirmRequests: true}, false)
	})
	t.Run("elevated Linux desktop", func(t *testing.T) {
		testLoopbackSession(t, Options{restrictedHost: true, confirmRequests: true, requireInvite: true}, false)
	})
	t.Run("viewer closes without disconnect request", func(t *testing.T) {
		testLoopbackSession(t, Options{restrictedHost: true}, true)
	})
}

func TestIPv6LoopbackSession(t *testing.T) {
	listener, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skipf("IPv6 unavailable: %v", err)
	}
	probe, probeErr := net.DialTimeout("tcp6", listener.Addr().String(), time.Second)
	_ = listener.Close()
	if probeErr != nil {
		t.Skipf("IPv6 loopback connection unavailable: %v", probeErr)
	}
	_ = probe.Close()
	testLoopbackSession(t, Options{Listen: netip.MustParseAddrPort("[::1]:0"), restrictedHost: true}, false)
}

func assertRemoteTrack(t *testing.T, peer *webrtc.PeerConnection, track *webrtc.TrackRemote, wantGroup, wantID string) {
	t.Helper()
	if track.ID() != wantID || track.StreamID() != wantGroup {
		t.Errorf("got track %q in group %q, want %q in %q", track.ID(), track.StreamID(), wantID, wantGroup)
	}
	ssrc := fmt.Sprintf("a=ssrc:%d ", track.SSRC())
	msid := wantGroup + " " + wantID
	answer := peer.RemoteDescription().SDP
	for _, line := range []string{"a=msid:" + msid, ssrc + "msid:" + msid, ssrc + "mslabel:" + wantGroup, ssrc + "cname:lanremote"} {
		if !strings.Contains(answer, "\r\n"+line+"\r\n") {
			t.Errorf("signaled answer missing %q", line)
		}
	}
}

func testLoopbackSession(t *testing.T, options Options, closeViewer bool) {
	approvals, requireInvite := options.approvals, options.requireInvite
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ready := make(chan pairing.Invite, 1)
	hostReady := make(chan *host, 1)
	stopped := make(chan error, 1)
	connected := make(chan bool, 2)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	var hostDevice inputDevice = device
	var clipboard *testClipboard
	var audio *testAudio
	if approvals {
		clipboard = &testClipboard{testInput: device, started: make(chan string, 1), proceed: make(chan struct{})}
		hostDevice = clipboard
	}
	if !options.Listen.IsValid() {
		options.Listen = netip.MustParseAddrPort("127.0.0.1:0")
	}
	options.routing = func() func() { return func() {} }
	options.onSession = func(active bool, _ string) { connected <- active }
	if approvals {
		options.downloads = t.TempDir()
		audio = &testAudio{started: make(chan struct{}, 2), stopped: make(chan struct{}, 1), fail: true}
		options.audio = audio.capture
	}
	go func() {
		stopped <- serve(ctx, options, hostDevice, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, listener *host) {
			hostReady <- listener
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})
	var invite pairing.Invite
	select {
	case invite = <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	wrongPin := invite
	wrongPin.Fingerprint[0] ^= 1
	if _, err := post(ctx, wrongPin, "/connect", signaling.Offer{}); err == nil {
		t.Fatal("wrong certificate fingerprint was accepted")
	}
	wrongToken := invite
	wrongToken.Token = "invalid"
	rejected, err := post(ctx, wrongToken, "/connect", signaling.Offer{})
	if err != nil {
		t.Fatal(err)
	}
	_ = rejected.Body.Close()
	if rejected.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token returned %s", rejected.Status)
	}
	if requireInvite {
		discovered := invite
		discovered.Token = ""
		if _, err := requestConnection(ctx, discovered, "Test Viewer"); err == nil {
			t.Fatal("privileged host issued a discovery grant")
		}
	} else if approvals || options.confirmRequests {
		invite = approvedInvite(t, ctx, <-hostReady, invite)
	}
	if options.restrictedHost {
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig()}}
		defer client.CloseIdleConnections()
		for _, endpoint := range []struct{ method, path string }{
			{"POST", "/request"}, {"GET", "/logs"}, {"GET", "/update"}, {"POST", "/update"},
			{"POST", "/rename"}, {"POST", transfer.UploadPath},
		} {
			if endpoint.path == "/request" && options.confirmRequests && !requireInvite {
				continue
			}
			req, err := http.NewRequestWithContext(ctx, endpoint.method, "https://"+invite.Address.String()+endpoint.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusNotFound {
				t.Fatalf("manual host %s %s returned %s", endpoint.method, endpoint.path, response.Status)
			}
		}
	}

	settings := webrtc.SettingEngine{}
	settings.SetSCTPMaxMessageSize(64 << 10)
	settings.SetIncludeLoopbackCandidate(true)
	network := webrtc.NetworkTypeUDP4
	if invite.Address.Addr().Is6() {
		network = webrtc.NetworkTypeUDP6
		// pion/ice/v4's localInterfaces() filters out IPv6 loopback (::1) via
		// isSupportedIPv6Partial because ip[0:12] is zero; bind a dedicated
		// UDP mux so the test viewer gathers its ::1 candidate cleanly.
		clientUDP, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
		if err != nil {
			t.Fatal(err)
		}
		clientMux := webrtc.NewICEUDPMux(nil, clientUDP)
		defer func() {
			_ = clientMux.Close()
			_ = clientUDP.Close()
		}()
		settings.SetICEUDPMux(clientMux)
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{network})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	video := make(chan byte, 1)
	audioRTP := make(chan byte, 1)
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		packet, _, err := track.ReadRTP()
		if err == nil && len(packet.Payload) > 0 {
			if track.Kind() == webrtc.RTPCodecTypeAudio {
				assertRemoteTrack(t, peer, track, "lanremote-audio", "system-audio")
				audioRTP <- packet.Payload[0]
			} else {
				assertRemoteTrack(t, peer, track, "lanremote", "desktop")
				video <- packet.Payload[0]
			}
		}
	})
	_, err = peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		t.Fatal(err)
	}
	if audio != nil {
		if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	control, err := peer.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	control.OnOpen(func() { close(opened) })
	controlReply := make(chan []byte, 4)
	control.OnMessage(func(message webrtc.DataChannelMessage) { controlReply <- message.Data })
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	request := signaling.Offer{Preset: "wifi", Offer: *peer.LocalDescription()}
	if !approvals {
		// A cold browser may post its SDP before its first interface is ready.
		// Exercise the fixed-port host's authenticated peer-reflexive ICE path.
		var retained []string
		for _, line := range strings.Split(request.Offer.SDP, "\r\n") {
			if !strings.HasPrefix(line, "a=candidate:") && line != "a=end-of-candidates" {
				retained = append(retained, line)
			}
		}
		request.Offer.SDP = strings.Join(retained, "\r\n")
	}
	response, err := post(ctx, invite, "/connect", request)
	if err != nil {
		t.Fatal(err)
	}
	var answer signaling.Answer
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		t.Fatalf("offer returned %s: %s", response.Status, body)
	}
	err = json.NewDecoder(response.Body).Decode(&answer)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if (approvals || options.confirmRequests) && !requireInvite {
		// A replay must be rejected before parsing the offer. Keep the request
		// short so the early rejection does not race with a large TLS write.
		replay, err := post(ctx, invite, "/connect", signaling.Offer{})
		if err != nil {
			t.Fatal(err)
		}
		_ = replay.Body.Close()
		if replay.StatusCode != http.StatusUnauthorized {
			t.Fatalf("grant replay returned %s", replay.Status)
		}
	}
	if err := peer.SetRemoteDescription(answer.Answer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("control channel did not open")
	}
	select {
	case active := <-connected:
		if !active {
			t.Fatal("host did not report an active secure session")
		}
	case <-ctx.Done():
		t.Fatal("host did not report session state")
	}
	select {
	case payload := <-controlReply:
		var caps struct {
			Type            string `json:"type"`
			Clipboard       bool   `json:"clipboard"`
			PositionedWheel bool   `json:"positionedWheel"`
			Files           bool   `json:"files"`
			Audio           bool   `json:"audio"`
		}
		if json.Unmarshal(payload, &caps) != nil || caps.Type != "capabilities" || caps.Clipboard != approvals || !caps.PositionedWheel || caps.Files != approvals || caps.Audio != approvals {
			t.Fatalf("unexpected control capabilities: %+v", caps)
		}
	case <-ctx.Done():
		t.Fatal("control capabilities were not received")
	}
	if clipboard != nil {
		verifyClipboardSession(t, ctx, control, clipboard, controlReply)
	}
	if audio != nil {
		verifyAudioSession(t, ctx, control, audio, controlReply, audioRTP)
	}
	if err := control.SendText(`{"type":"key","code":"KeyA","down":true}`); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-device.events:
		if event.Type != "key" || event.Code != "KeyA" || !event.Down {
			t.Fatalf("unexpected input event: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal("input did not reach host")
	}
	select {
	case payload := <-video:
		if payload != 0x65 {
			t.Fatalf("unexpected RTP payload: %x", payload)
		}
	case <-ctx.Done():
		t.Fatal("RTP did not reach viewer")
	}
	if closeViewer {
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case active := <-connected:
			if active {
				t.Fatal("host did not return to waiting after the peer closed")
			}
		case <-ctx.Done():
			t.Fatal("host did not finish the session after the peer closed")
		}
		select {
		case <-device.released:
		default:
			t.Fatal("peer closure did not release input")
		}
		response, err := post(ctx, invite, "/connect", request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("host stopped accepting offers after the peer closed: %s", response.Status)
		}
		var next signaling.Answer
		if err := json.NewDecoder(response.Body).Decode(&next); err != nil {
			t.Fatal(err)
		}
		if next.Session == "" || next.Session == answer.Session {
			t.Fatalf("new offer did not receive a distinct session: %q", next.Session)
		}
		return
	}
	var unfinished <-chan error
	var uploadWriter *io.PipeWriter
	if approvals {
		uploadWriter, unfinished = verifyFileSession(t, ctx, invite, answer.Session, options.downloads)
		defer uploadWriter.Close()
	}
	disconnected, err := post(ctx, invite, "/disconnect", signaling.Disconnect{Session: answer.Session})
	if err != nil {
		t.Fatal(err)
	}
	_ = disconnected.Body.Close()
	if disconnected.StatusCode != http.StatusNoContent {
		t.Fatalf("disconnect returned %s", disconnected.Status)
	}
	if uploadWriter != nil {
		_ = uploadWriter.Close()
		select {
		case err := <-unfinished:
			if err == nil {
				t.Fatal("partial upload committed after disconnect")
			}
		case <-ctx.Done():
			t.Fatal("upload did not abort on disconnect")
		}
		entries, err := os.ReadDir(filepath.Join(options.downloads, "Linzhuo"))
		if err != nil || len(entries) != 1 || entries[0].Name() != "notes.txt" {
			t.Fatalf("unfinished transfer was not cleaned: %v, %v", entries, err)
		}
	}
	select {
	case active := <-connected:
		if active {
			t.Fatal("host still reported an active session after disconnect")
		}
	default:
		t.Fatal("disconnect returned before updating session state")
	}
	select {
	case <-device.released:
	default:
		t.Fatal("disconnect did not release input")
	}
}

func verifyAudioSession(t *testing.T, ctx context.Context, channel *webrtc.DataChannel, audio *testAudio, replies <-chan []byte, opus <-chan byte) {
	t.Helper()
	select {
	case <-audio.started:
		t.Fatal("audio started without a user control")
	default:
	}
	if err := channel.SendText(`{"type":"audio-start"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replies:
		if !bytes.Contains(reply, []byte(`"type":"audio-error"`)) {
			t.Fatal("synthetic audio failure did not report an audio-only error")
		}
	case <-ctx.Done():
		t.Fatal("audio failure was not reported")
	}
	if err := channel.SendText(`{"type":"audio-start"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-opus:
		if value != 0xf8 {
			t.Fatal("unexpected Opus payload")
		}
	case <-ctx.Done():
		t.Fatal("receiver did not get system audio after restart")
	}
	if err := channel.SendText(`{"type":"audio-stop"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-audio.stopped:
	case <-ctx.Done():
		t.Fatal("audio did not stop")
	}
}

func verifyFileSession(t *testing.T, ctx context.Context, invite pairing.Invite, sessionID, downloads string) (*io.PipeWriter, <-chan error) {
	t.Helper()
	postFile := func(session, name string, data io.Reader, size int64) (*http.Response, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Address.String()+transfer.UploadPath, data)
		if err != nil {
			return nil, err
		}
		request.ContentLength = size
		request.Header.Set("Authorization", "Bearer "+invite.Token)
		request.Header.Set("Content-Type", "application/octet-stream")
		request.Header.Set(transfer.NameHeader, url.PathEscape(name))
		request.Header.Set(transfer.SessionHeader, session)
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig(), DisableKeepAlives: true}}
		return client.Do(request)
	}
	for _, tc := range []struct {
		session, name string
		status        int
	}{{"incorrect", "notes.txt", http.StatusUnauthorized}, {sessionID, "../escape.txt", http.StatusBadRequest}} {
		response, err := postFile(tc.session, tc.name, strings.NewReader("test"), 4)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("unauthorized/invalid upload returned %s", response.Status)
		}
	}
	response, err := postFile(sessionID, "notes.txt", strings.NewReader("test"), 4)
	if err != nil {
		t.Fatal(err)
	}
	var result transfer.Result
	err = json.NewDecoder(response.Body).Decode(&result)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || err != nil || result != (transfer.Result{Name: "notes.txt", Size: 4}) {
		t.Fatalf("file transfer result = %s, %+v, %v", response.Status, result, err)
	}
	contents, err := os.ReadFile(filepath.Join(downloads, "Linzhuo", "notes.txt"))
	if err != nil || string(contents) != "test" {
		t.Fatal("received file did not contain the sent bytes")
	}

	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	finished := make(chan error, 1)
	go func() {
		response, err := postFile(sessionID, "partial.txt", reader, 100)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK {
				err = fmt.Errorf("upload returned %s", response.Status)
			}
		}
		finished <- err
	}()
	if _, err := writer.Write([]byte("started")); err != nil {
		t.Fatal(err)
	}
	for {
		entries, err := os.ReadDir(filepath.Join(downloads, "Linzhuo"))
		if err != nil {
			t.Fatal(err)
		}
		var writing bool
		for _, entry := range entries {
			writing = writing || strings.HasSuffix(entry.Name(), ".part")
		}
		if writing {
			break
		}
		select {
		case <-time.After(5 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("partial file never opened")
		}
	}
	response, err = postFile(sessionID, "parallel.txt", strings.NewReader("test"), 4)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("parallel upload returned %s", response.Status)
	}
	return writer, finished
}

func verifyClipboardSession(t *testing.T, ctx context.Context, channel *webrtc.DataChannel, clipboard *testClipboard, replies <-chan []byte) {
	t.Helper()
	send := func(value any) {
		t.Helper()
		payload, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := channel.SendText(string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	readReply := func(id string) clipboardResult {
		t.Helper()
		select {
		case payload := <-replies:
			var result clipboardResult
			if json.Unmarshal(payload, &result) != nil || result.Type != "clipboard-result" || result.ID != id {
				t.Fatalf("unexpected clipboard response for %s", id)
			}
			return result
		case <-ctx.Done():
			t.Fatal("clipboard response not received")
			return clipboardResult{}
		}
	}
	text := strings.Repeat("远程", 8000)
	send(map[string]string{"type": "clipboard-paste", "id": "paste-1", "text": text})
	send(input.Event{Type: "key", Code: "KeyB", Down: true})
	select {
	case received := <-clipboard.started:
		if received != text {
			t.Fatal("remote pasted different text")
		}
	case <-ctx.Done():
		t.Fatal("paste was not sent to the remote clipboard")
	}
	select {
	case <-clipboard.events:
		t.Fatal("typing passed the preceding clipboard paste")
	default:
	}
	close(clipboard.proceed)
	if result := readReply("paste-1"); result.Error != "" || result.Text != nil {
		t.Fatalf("paste returned an unexpected result: %s", result.Error)
	}
	select {
	case event := <-clipboard.events:
		if event.Type != "key" || event.Code != "KeyB" {
			t.Fatalf("unexpected event after paste: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal("typing did not resume after paste")
	}

	send(map[string]string{"type": "clipboard-copy", "id": "copy-1"})
	if result := readReply("copy-1"); result.Error != "" || result.Text == nil || *result.Text != "copied selection" {
		t.Fatal("clipboard copy did not return selected text")
	}
	send(map[string]string{"type": "clipboard-read", "id": "read-1"})
	if result := readReply("read-1"); result.Error != "" || result.Text == nil || *result.Text != text {
		t.Fatal("explicit clipboard read did not return the payload")
	}
	send(map[string]string{"type": "clipboard-paste", "id": "paste-big", "text": strings.Repeat("a", 61<<10)})
	if result := readReply("paste-big"); result.Error == "" || result.Text != nil {
		t.Fatal("oversized clipboard message was accepted")
	}
}

func approvedInvite(t *testing.T, ctx context.Context, listener *host, manual pairing.Invite) pairing.Invite {
	t.Helper()
	var raw string
	if listener.options.confirmRequests {
		raw = confirmDesktopRequest(t, ctx, listener, manual)
	} else {
		var err error
		raw, err = requestConnection(ctx, manual, "Test Mac")
		if err != nil {
			t.Fatal(err)
		}
	}
	invite, err := pairing.Parse(raw)
	if err != nil || invite.Token == manual.Token {
		t.Fatal("approval did not issue a distinct grant")
	}
	listener.mu.Lock()
	wrongSource := listener.validGrant(netip.MustParseAddr("127.0.0.2"), invite.Token)
	listener.mu.Unlock()
	if wrongSource {
		t.Fatal("grant was not bound to the requester IP")
	}
	return invite
}

func confirmDesktopRequest(t *testing.T, ctx context.Context, listener *host, peer pairing.Invite) string {
	t.Helper()
	type response struct {
		invite string
		err    error
	}
	peer.Token = ""
	for _, allow := range []bool{false, true} {
		reply := make(chan response, 1)
		go func() {
			invite, err := requestConnection(ctx, peer, "Test Mac")
			reply <- response{invite, err}
		}()
		request := listener.pendingRequest()
		for request == nil {
			select {
			case result := <-reply:
				t.Fatalf("discovery request finished before local consent: %v", result.err)
			case <-ctx.Done():
				t.Fatal("discovery request did not reach the host")
			case <-time.After(5 * time.Millisecond):
				request = listener.pendingRequest()
			}
		}
		if request.Name != "Test Mac" || request.Address != "127.0.0.1" {
			t.Fatalf("unexpected local approval prompt: %+v", request)
		}
		if !allow {
			response, err := post(ctx, peer, "/request", map[string]string{"name": "Other Viewer"})
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusConflict {
				t.Fatalf("overlapping discovery request returned %s", response.Status)
			}
		}
		if err := listener.approve("wrong-request-id", true, false); err == nil {
			t.Fatal("unrelated local approval accepted")
		}
		if err := listener.approve(request.ID, allow, false); err != nil {
			t.Fatal(err)
		}
		result := <-reply
		if allow {
			if result.err != nil {
				t.Fatal(result.err)
			}
			return result.invite
		}
		if result.err == nil || result.invite != "" || listener.pendingRequest() != nil {
			t.Fatal("declined discovery request still active or authorized")
		}
	}
	t.Fatal("missing discovery grant")
	return ""
}

func TestPendingApprovalEndsWithoutGrant(t *testing.T) {
	for _, end := range []string{"timeout", "viewer canceled", "host stopped"} {
		t.Run(end, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			viewer, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &pendingApproval{info: ApprovalRequest{ID: "pending"}, canceled: viewer.Done(), deadline: time.Now().Add(approvalWait)}
			listener := &host{ctx: ctx, pending: p}
			response := httptest.NewRecorder()
			switch end {
			case "timeout":
				p.deadline = time.Now()
			case "viewer canceled":
				cancel()
			case "host stopped":
				stop()
			}
			if token := listener.awaitApproval(response, p); token != "" || listener.pending != nil || listener.grant != nil {
				t.Fatal("ended request remained pending or received a grant")
			}
			if err := listener.approve(p.info.ID, true, false); err == nil {
				t.Fatal("accepted consent after the request ended")
			}
			if end == "timeout" && response.Code != http.StatusRequestTimeout {
				t.Fatalf("timeout returned %d", response.Code)
			}
		})
	}
}

func post(ctx context.Context, invite pairing.Invite, path string, data any) (*http.Response, error) {
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Address.String()+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+invite.Token)
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: invite.TLSConfig(), DisableKeepAlives: true}}
	return client.Do(request)
}

func testVideo(ctx context.Context, _ capture.Config, write func([]byte) error) error {
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	packet := []byte{0x80, 0xe0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0x65, 0x88}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			packet[3]++
			if err := write(packet); err != nil {
				return err
			}
		}
	}
}

type testInput struct {
	events   chan input.Event
	released chan struct{}
}

type testClipboard struct {
	*testInput
	started chan string
	proceed chan struct{}
	text    string
}

type testAudio struct {
	started chan struct{}
	stopped chan struct{}
	fail    bool
}

func (audio *testAudio) capture(ctx context.Context, _ string, write func([]byte) error) error {
	audio.started <- struct{}{}
	if audio.fail {
		audio.fail = false
		return errors.New("synthetic audio failure")
	}
	packet := []byte{0x80, 111, 0, 0, 0, 0, 0, 1, 0, 0, 0, 2, 0xf8, 0xff, 0xfe}
	if err := write(packet); err != nil {
		return err
	}
	<-ctx.Done()
	audio.stopped <- struct{}{}
	return ctx.Err()
}

func (*testClipboard) ClipboardAvailable() bool { return true }

func (clipboard *testClipboard) ClipboardPaste(ctx context.Context, text string) error {
	clipboard.started <- text
	select {
	case <-clipboard.proceed:
		clipboard.text = text
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (*testClipboard) ClipboardCopy(context.Context) (string, error) {
	return "copied selection", nil
}

func (clipboard *testClipboard) ClipboardRead(context.Context) (string, error) {
	return clipboard.text, nil
}

func (d *testInput) Apply(event input.Event) error {
	d.events <- event
	return nil
}

func (d *testInput) ReleaseAll() {
	d.released <- struct{}{}
}

type testMicSink struct {
	packets    chan []byte
	closed     chan struct{}
	done       chan struct{}
	doneOnce   sync.Once
	onFeedback func()
}

func newTestMicSink(onFeedback func()) *testMicSink {
	return &testMicSink{
		packets:    make(chan []byte, 8),
		closed:     make(chan struct{}, 1),
		done:       make(chan struct{}),
		onFeedback: onFeedback,
	}
}

func (m *testMicSink) WriteRTP(pkt []byte) error {
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	select {
	case m.packets <- cp:
	default:
	}
	return nil
}

func (m *testMicSink) Done() <-chan struct{} {
	return m.done
}

func (m *testMicSink) crash() {
	m.doneOnce.Do(func() { close(m.done) })
}

func (m *testMicSink) Close() {
	m.doneOnce.Do(func() { close(m.done) })
	select {
	case m.closed <- struct{}{}:
	default:
	}
}

// TestLoopbackMicForwarding verifies bidirectional audio over a single sendrecv
// WebRTC audio transceiver: host system audio flows to the controller while
// controller microphone Opus RTP flows to the host's virtual microphone sink
// only between mic-start and mic-stop (and always closes on disconnect).
func TestLoopbackMicForwarding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	audio := &testAudio{started: make(chan struct{}, 2), stopped: make(chan struct{}, 1)}
	micStarted := make(chan *testMicSink, 4)
	routed := make(chan struct{}, 2)
	unrouted := make(chan struct{}, 2)

	options := Options{
		Listen: netip.MustParseAddrPort("127.0.0.1:0"),
		audio:  audio.capture,
		routing: func() func() {
			routed <- struct{}{}
			return func() { unrouted <- struct{}{} }
		},
		mic: func(_ context.Context, _ string, onFeedback func()) (micSink, error) {
			sink := newTestMicSink(onFeedback)
			micStarted <- sink
			return sink, nil
		},
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	network := webrtc.NetworkTypeUDP4
	if invite.Address.Addr().Is6() {
		network = webrtc.NetworkTypeUDP6
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{network})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	hostAudioRx := make(chan byte, 1)
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		pkt, _, err := track.ReadRTP()
		if err == nil && len(pkt.Payload) > 0 {
			hostAudioRx <- pkt.Payload[0]
		}
	})

	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	micCodec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	micTrack, err := webrtc.NewTrackLocalStaticRTP(micCodec, "controller-mic", "lanremote-mic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.AddTransceiverFromTrack(micTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
		t.Fatal(err)
	}

	control, err := peer.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	replies := make(chan []byte, 4)
	control.OnMessage(func(msg webrtc.DataChannelMessage) {
		if bytes.Contains(msg.Data, []byte(`"type":"stream"`)) {
			return
		}
		replies <- msg.Data
	})

	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	response, err := post(ctx, invite, "/connect", signaling.Offer{Preset: "wifi", Offer: *peer.LocalDescription()})
	if err != nil {
		t.Fatal(err)
	}
	var answer signaling.Answer
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		t.Fatalf("offer returned %s: %s", response.Status, body)
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		_ = response.Body.Close()
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if err := peer.SetRemoteDescription(answer.Answer); err != nil {
		t.Fatal(err)
	}

	// Verify capabilities advertise both audio and mic.
	select {
	case payload := <-replies:
		var caps struct {
			Type      string `json:"type"`
			Audio     bool   `json:"audio"`
			Mic       bool   `json:"mic"`
			MicDevice string `json:"micDevice"`
		}
		if err := json.Unmarshal(payload, &caps); err != nil || caps.Type != "capabilities" || !caps.Audio || !caps.Mic || caps.MicDevice == "" {
			t.Fatalf("unexpected capabilities: %s (%+v)", payload, caps)
		}
	case <-ctx.Done():
		t.Fatal("capabilities not received")
	}

	// Verify host -> controller system audio works on the same sendrecv transceiver.
	if err := control.SendText(`{"type":"audio-start"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-hostAudioRx:
		if b != 0xf8 {
			t.Fatalf("unexpected host audio payload: %x", b)
		}
	case <-ctx.Done():
		t.Fatal("host system audio did not arrive on sendrecv transceiver")
	}

	// Pump controller mic Opus RTP packets in the background.
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		var seq uint16 = 1
		var ts uint32 = 960
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pkt := []byte{
					0x80, 111, byte(seq >> 8), byte(seq),
					byte(ts >> 24), byte(ts >> 16), byte(ts >> 8), byte(ts),
					0, 0, 0, 7,
					0xfc, 0xaa, 0xbb,
				}
				seq++
				ts += 960
				if _, err := micTrack.Write(pkt); err != nil {
					return
				}
			}
		}
	}()

	// Before mic-start, no mic sink should have been opened.
	select {
	case <-micStarted:
		t.Fatal("mic sink opened before mic-start")
	case <-time.After(80 * time.Millisecond):
	}

	// Start mic forwarding and verify controller's Opus RTP reaches the sink.
	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink1 *testMicSink
	select {
	case sink1 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not start after mic-start")
	}
	select {
	case pkt := <-sink1.packets:
		if len(pkt) < 15 || pkt[12] != 0xfc || pkt[13] != 0xaa {
			t.Fatalf("unexpected forwarded mic RTP payload: %x", pkt)
		}
	case <-ctx.Done():
		t.Fatal("controller mic RTP did not reach host mic sink")
	}

	// Stop mic forwarding and verify sink closes.
	if err := control.SendText(`{"type":"mic-stop"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink1.closed:
	case <-ctx.Done():
		t.Fatal("mic sink did not close after mic-stop")
	}

	// Restart mic forwarding and verify disconnect closes it cleanly.
	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink2 *testMicSink
	select {
	case sink2 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not restart after second mic-start")
	}
	select {
	case <-sink2.packets:
	case <-ctx.Done():
		t.Fatal("restarted mic sink did not receive packets")
	}

	// A detected howl must close the sink and tell the controller why.
	go sink2.onFeedback()
	select {
	case <-sink2.closed:
	case <-ctx.Done():
		t.Fatal("feedback did not close the mic sink")
	}
	select {
	case reply := <-replies:
		if !bytes.Contains(reply, []byte(`"type":"mic-error"`)) || !bytes.Contains(reply, []byte(`"reason":"feedback"`)) {
			t.Fatalf("unexpected feedback notice: %s", reply)
		}
	case <-ctx.Done():
		t.Fatal("controller was not told about the feedback loop")
	}

	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink3 *testMicSink
	select {
	case sink3 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not restart after feedback")
	}
	select {
	case <-sink3.packets:
	case <-ctx.Done():
		t.Fatal("third mic sink did not receive packets")
	}

	disconnected, err := post(ctx, invite, "/disconnect", signaling.Disconnect{Session: answer.Session})
	if err != nil {
		t.Fatal(err)
	}
	_ = disconnected.Body.Close()
	select {
	case <-sink3.closed:
	default:
		t.Fatal("disconnect did not close active mic sink before returning")
	}
	if len(routed) != 1 {
		t.Fatalf("session audio routing applied %d times, want 1", len(routed))
	}
	select {
	case <-unrouted:
	default:
		t.Fatal("disconnect did not restore host audio routing")
	}
	cancel()
	<-sendDone
}

// TestLoopbackTracklessReplaceTrackAndPlayoutDelay verifies the exact browser
// flow used in app.js/audio.js:
//  1. Audio transceiver is offered as sendrecv with no track yet; a mic track is
//     attached later via ReplaceTrack, detached (switch to another PC), and
//     re-attached (switch back).
//  2. Video RTP packets carry the negotiated playout-delay (min=0, max=0) header
//     extension so Chromium renders without 100-150 ms jitter buffering.
func TestLoopbackTracklessReplaceTrackAndPlayoutDelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	audio := &testAudio{started: make(chan struct{}, 2), stopped: make(chan struct{}, 1)}
	micStarted := make(chan *testMicSink, 4)

	options := Options{
		Listen:  netip.MustParseAddrPort("127.0.0.1:0"),
		audio:   audio.capture,
		routing: func() func() { return func() {} },
		mic: func(_ context.Context, _ string, onFeedback func()) (micSink, error) {
			sink := newTestMicSink(onFeedback)
			micStarted <- sink
			return sink, nil
		},
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.SDESMidURI}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatal(err)
	}
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	network := webrtc.NetworkTypeUDP4
	if invite.Address.Addr().Is6() {
		network = webrtc.NetworkTypeUDP6
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{network})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	playoutExtCh := make(chan []byte, 1)
	var playoutExtID uint8
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeVideo {
			return
		}
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if playoutExtID != 0 {
				if ext := pkt.GetExtension(playoutExtID); ext != nil {
					select {
					case playoutExtCh <- ext:
					default:
					}
					return
				}
			}
		}
	})

	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	audioTr, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
	if err != nil {
		t.Fatal(err)
	}
	control, err := peer.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	control.OnOpen(func() { close(opened) })

	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	response, err := post(ctx, invite, "/connect", signaling.Offer{Preset: "wifi", Offer: *peer.LocalDescription()})
	if err != nil {
		t.Fatal(err)
	}
	var answer signaling.Answer
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		_ = response.Body.Close()
		t.Fatal(err)
	}
	_ = response.Body.Close()
	playoutExtID = videoExtMapID(answer.Answer, playoutDelayURI)
	if playoutExtID == 0 {
		t.Fatal("host answer did not negotiate playout-delay video header extension")
	}
	if err := peer.SetRemoteDescription(answer.Answer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("control channel did not open")
	}

	select {
	case ext := <-playoutExtCh:
		if !bytes.Equal(ext, []byte{0, 0, 0}) {
			t.Fatalf("unexpected playout-delay extension payload: %x", ext)
		}
	case <-ctx.Done():
		t.Fatal("video RTP packets did not include playout-delay=0,0 extension")
	}

	// Attach mic track AFTER connect via ReplaceTrack, just like audio.js.
	micCodec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	micTrack, err := webrtc.NewTrackLocalStaticRTP(micCodec, "controller-mic", "lanremote-mic")
	if err != nil {
		t.Fatal(err)
	}
	if err := audioTr.Sender().ReplaceTrack(micTrack); err != nil {
		t.Fatalf("ReplaceTrack(mic) failed: %v", err)
	}
	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink1 *testMicSink
	select {
	case sink1 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not start")
	}

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		var seq uint16 = 1
		var ts uint32 = 960
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pkt := []byte{
					0x80, 111, byte(seq >> 8), byte(seq),
					byte(ts >> 24), byte(ts >> 16), byte(ts >> 8), byte(ts),
					0, 0, 0, 9,
					0xfc, 0x55, 0x66,
				}
				seq++
				ts += 960
				_, _ = micTrack.Write(pkt)
			}
		}
	}()

	select {
	case pkt := <-sink1.packets:
		if len(pkt) < 15 || pkt[12] != 0xfc || pkt[13] != 0x55 {
			t.Fatalf("unexpected mic packet after ReplaceTrack: %x", pkt)
		}
	case <-ctx.Done():
		t.Fatal("host did not receive mic RTP after trackless offer + ReplaceTrack")
	}

	// Simulate switching to another PC and switching back.
	if err := control.SendText(`{"type":"mic-stop"}`); err != nil {
		t.Fatal(err)
	}
	if err := audioTr.Sender().ReplaceTrack(nil); err != nil {
		t.Fatalf("ReplaceTrack(nil) failed: %v", err)
	}
	select {
	case <-sink1.closed:
	case <-ctx.Done():
		t.Fatal("mic sink did not close on switch away")
	}

	if err := audioTr.Sender().ReplaceTrack(micTrack); err != nil {
		t.Fatalf("second ReplaceTrack(mic) failed: %v", err)
	}
	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink2 *testMicSink
	select {
	case sink2 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not restart on switch back")
	}
	select {
	case <-sink2.packets:
	case <-ctx.Done():
		t.Fatal("host did not receive mic RTP after switching back")
	}

	disconnected, err := post(ctx, invite, "/disconnect", signaling.Disconnect{Session: answer.Session})
	if err != nil {
		t.Fatal(err)
	}
	_ = disconnected.Body.Close()
	cancel()
	<-sendDone
}

// TestAudioAndMicAutoRecovery verifies that:
//  1. When host system audio returns capture.ErrAudioDeviceChanged (e.g., Windows
//     switched default playback device mid-session), the host seamlessly reopens
//     capture and keeps streaming Opus RTP without sending audio-error.
//  2. When the host's virtual microphone sink exits unexpectedly (e.g., WASAPI
//     invalidation or FFmpeg restart), the host automatically reopens a new sink
//     and resumes forwarding controller microphone RTP packets.
func TestAudioAndMicAutoRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	micStarted := make(chan *testMicSink, 4)

	var audioRuns int
	audioCapture := func(actx context.Context, _ string, write func([]byte) error) error {
		audioRuns++
		if audioRuns == 1 {
			// Emit first packet then simulate a Windows default playback device change.
			if err := write([]byte{0x80, 111, 0, 1, 0, 0, 3, 0xc0, 0, 0, 0, 2, 0xf8, 0x11}); err != nil {
				return err
			}
			return capture.ErrAudioDeviceChanged
		}
		// Second run resumes after device change with a fresh RTP clock.
		if err := write([]byte{0x80, 111, 0, 1, 0, 0, 3, 0xc0, 0, 0, 0, 5, 0xf8, 0x22}); err != nil {
			return err
		}
		<-actx.Done()
		return actx.Err()
	}

	options := Options{
		Listen:  netip.MustParseAddrPort("127.0.0.1:0"),
		audio:   audioCapture,
		routing: func() func() { return func() {} },
		mic: func(_ context.Context, _ string, onFeedback func()) (micSink, error) {
			sink := newTestMicSink(onFeedback)
			micStarted <- sink
			return sink, nil
		},
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	network := webrtc.NetworkTypeUDP4
	if invite.Address.Addr().Is6() {
		network = webrtc.NetworkTypeUDP6
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{network})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	audioPayloads := make(chan byte, 4)
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if len(pkt.Payload) >= 2 {
				audioPayloads <- pkt.Payload[1]
			}
		}
	})

	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	micCodec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	micTrack, err := webrtc.NewTrackLocalStaticRTP(micCodec, "controller-mic", "lanremote-mic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.AddTransceiverFromTrack(micTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
		t.Fatal(err)
	}

	control, err := peer.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	replies := make(chan []byte, 8)
	control.OnMessage(func(msg webrtc.DataChannelMessage) {
		if bytes.Contains(msg.Data, []byte(`"type":"stream"`)) {
			return
		}
		replies <- msg.Data
	})

	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	response, err := post(ctx, invite, "/connect", signaling.Offer{Preset: "wifi", Offer: *peer.LocalDescription()})
	if err != nil {
		t.Fatal(err)
	}
	var answer signaling.Answer
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		_ = response.Body.Close()
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if err := peer.SetRemoteDescription(answer.Answer); err != nil {
		t.Fatal(err)
	}

	// Drain capabilities message.
	select {
	case <-replies:
	case <-ctx.Done():
		t.Fatal("capabilities not received")
	}

	// 1. Verify system audio recovers transparently across ErrAudioDeviceChanged.
	if err := control.SendText(`{"type":"audio-start"}`); err != nil {
		t.Fatal(err)
	}
	for _, want := range []byte{0x11, 0x22} {
		select {
		case got := <-audioPayloads:
			if got != want {
				t.Fatalf("audio payload = %#x, want %#x", got, want)
			}
		case msg := <-replies:
			t.Fatalf("unexpected control message during audio device recovery: %s", msg)
		case <-ctx.Done():
			t.Fatalf("did not receive audio payload %#x after device change", want)
		}
	}

	// 2. Verify virtual mic sink auto-recovers after an unexpected crash.
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		var seq uint16 = 1
		var ts uint32 = 960
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pkt := []byte{
					0x80, 111, byte(seq >> 8), byte(seq),
					byte(ts >> 24), byte(ts >> 16), byte(ts >> 8), byte(ts),
					0, 0, 0, 7,
					0xfc, 0x77, 0x88,
				}
				seq++
				ts += 960
				_, _ = micTrack.Write(pkt)
			}
		}
	}()

	if err := control.SendText(`{"type":"mic-start"}`); err != nil {
		t.Fatal(err)
	}
	var sink1 *testMicSink
	select {
	case sink1 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("initial mic sink did not start")
	}
	select {
	case <-sink1.packets:
	case <-ctx.Done():
		t.Fatal("initial mic sink did not receive packets")
	}

	// Simulate an unexpected WASAPI/FFmpeg crash on the active mic sink.
	sink1.crash()
	var sink2 *testMicSink
	select {
	case sink2 = <-micStarted:
	case <-ctx.Done():
		t.Fatal("mic sink did not auto-restart after unexpected exit")
	}
	select {
	case <-sink2.packets:
	case <-ctx.Done():
		t.Fatal("recovered mic sink did not receive packets")
	}

	// Ensure no audio-error or mic-error was emitted during seamless recovery.
	select {
	case msg := <-replies:
		t.Fatalf("unexpected error emitted during seamless recovery: %s", msg)
	default:
	}

	disconnected, err := post(ctx, invite, "/disconnect", signaling.Disconnect{Session: answer.Session})
	if err != nil {
		t.Fatal(err)
	}
	_ = disconnected.Body.Close()
	cancel()
	<-sendDone
}

// The owner's link authorizes sanitized logs over fingerprint-pinned TLS.
func TestRemoteDiagnosticLogsEndpoint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	logFile := filepath.Join(t.TempDir(), "linzhuo.log")
	content := strings.Join([]string{
		`time=2026-12-05T18:00:00+08:00 level=INFO msg="=== Linzhuo 0.5.7 启动 ==="`,
		`time=2026-12-05T18:00:01+08:00 level=WARN msg="[viewer] failed lanremote://192.168.10.2:50000/#t=SECRET_TOKEN&f=abcd"`,
		`time=2026-12-05T18:00:02+08:00 level=INFO msg="[video-tx] fps=60 kbps=1200"`,
		`time=2026-12-05T18:00:03+08:00 level=INFO msg="[host] /request 冲突: 已被占用"`,
	}, "\n") + "\n"
	if err := os.WriteFile(logFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	prevLog := diag.LogFile()
	diag.SetLogFile(logFile)
	t.Cleanup(func() { diag.SetLogFile(prevLog) })

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:     netip.MustParseAddrPort("127.0.0.1:0"),
		deviceName: "TestNode-B",
		routing:    func() func() { return func() {} },
		peers: func() []diag.PeerInfo {
			return []diag.PeerInfo{{ID: "peer1", Name: "PeerA", Address: "192.168.10.47:50000"}}
		},
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	// Wrong certificate fingerprint must be rejected.
	wrong := invite
	wrong.Fingerprint[0] ^= 0xff
	if _, err := diag.FetchPeerLogs(ctx, wrong, "summary", 50); err == nil {
		t.Fatal("FetchPeerLogs accepted a mismatched TLS certificate fingerprint")
	}

	discovered := invite
	discovered.Token = ""
	if _, err := diag.FetchPeerLogs(ctx, discovered, "summary", 50); err == nil {
		t.Fatal("a discovery fingerprint alone must not authorize diagnostic logs")
	}
	// The owner's invitation returns a sanitized node report with peers.
	report, err := diag.FetchPeerLogs(ctx, invite, "summary", 50)
	if err != nil {
		t.Fatalf("FetchPeerLogs failed: %v", err)
	}
	if report.Device != "TestNode-B" || report.State != "waiting" || len(report.Peers) != 1 {
		t.Fatalf("unexpected node report metadata: %+v", report)
	}
	desktop := &Desktop{}
	if _, err := desktop.RememberOwnerInvite(invite.String()); err != nil {
		t.Fatal(err)
	}
	reports := desktop.CollectLogs(ctx, invite.Address.String(), "summary", 50)
	if len(reports) != 1 || reports[0].Device != report.Device || reports[0].Error != "" {
		t.Fatalf("desktop could not collect the paired host's report: %+v", reports)
	}
	joined := strings.Join(report.Lines, "\n")
	if strings.Contains(joined, "SECRET_TOKEN") {
		t.Fatalf("diagnostic logs leaked invite secret: %s", joined)
	}
	if !strings.Contains(joined, "lanremote://[REDACTED]") || !strings.Contains(joined, "/request 冲突") {
		t.Fatalf("expected sanitized error lines in report, got: %s", joined)
	}
}

type testUpdateController struct {
	mu      sync.Mutex
	status  UpdateStatus
	install bool
}

func (c *testUpdateController) UpdateStatus() UpdateStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *testUpdateController) TriggerRemoteUpdate(install bool) (UpdateStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.install = install
	if install {
		c.status.State = "installing"
		c.status.AutoInstall = true
	} else {
		c.status.State = "checking"
	}
	return c.status, nil
}

// TestRemoteUpdateEndpoint verifies GET /update and POST /update over
// fingerprint-pinned TLS 1.3 (and rejects mismatched certificates).
func TestRemoteUpdateEndpoint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ctrl := &testUpdateController{
		status: UpdateStatus{
			State:          "ready",
			CurrentVersion: "0.5.7",
			Version:        "0.5.8",
		},
	}

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:  netip.MustParseAddrPort("127.0.0.1:0"),
		routing: func() func() { return func() {} },
		updater: func() UpdateController { return ctrl },
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	wrong := invite
	wrong.Fingerprint[0] ^= 0x55
	if _, err := FetchPeerUpdate(ctx, wrong, http.MethodGet, false); err == nil {
		t.Fatal("FetchPeerUpdate accepted a mismatched TLS certificate fingerprint")
	}

	discovered := invite
	discovered.Token = ""
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if _, err := FetchPeerUpdate(ctx, discovered, method, true); err == nil || ctrl.install {
			t.Fatal("a discovery fingerprint alone must not authorize update management")
		}
	}
	got, err := FetchPeerUpdate(ctx, invite, http.MethodGet, false)
	if err != nil {
		t.Fatalf("GET /update failed: %v", err)
	}
	if got.State != "ready" || got.CurrentVersion != "0.5.7" || got.Version != "0.5.8" {
		t.Fatalf("unexpected GET /update status: %+v", got)
	}

	triggered, err := FetchPeerUpdate(ctx, invite, http.MethodPost, true)
	if err != nil {
		t.Fatalf("POST /update failed: %v", err)
	}
	if triggered.State != "installing" || !triggered.AutoInstall || !ctrl.install {
		t.Fatalf("POST /update did not trigger install: %+v", triggered)
	}
	desktop := &Desktop{}
	if peers := desktop.TriggerPeerUpdates(ctx, nil, true); len(peers) != 0 {
		t.Fatal("bulk update should only target manually paired devices")
	}
	if _, err := desktop.RememberOwnerInvite(invite.String()); err != nil {
		t.Fatal(err)
	}
	peers := desktop.TriggerPeerUpdates(ctx, nil, true)
	if len(peers) != 1 || peers[0].Status == nil || peers[0].Status.State != "installing" {
		t.Fatalf("desktop could not update its paired host: %+v", peers)
	}
	peers = desktop.QueryPeerUpdates(ctx)
	if len(peers) != 1 || peers[0].Status == nil || peers[0].Error != "" {
		t.Fatalf("desktop could not query its paired host: %+v", peers)
	}
}

// TestLiveQualitySwitchMidSession verifies that sending {"type":"quality-set"}
// on the control DataChannel restarts capture with the new preset seamlessly
// without disconnecting WebRTC, while keeping RTP packets flowing.
func TestLiveQualitySwitchMidSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	startedConfigs := make(chan capture.Config, 4)
	var captureRun int
	captureFn := func(cctx context.Context, cfg capture.Config, write func([]byte) error) error {
		captureRun++
		ssrcByte := byte(captureRun)
		startedConfigs <- cfg
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		pkt := []byte{0x80, 0xe0, 0, 0, 0, 0, 0, 0, 0, 0, 0, ssrcByte, 0x65, ssrcByte}
		for {
			select {
			case <-cctx.Done():
				return cctx.Err()
			case <-ticker.C:
				pkt[3]++
				if err := write(pkt); err != nil {
					return err
				}
			}
		}
	}

	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:  netip.MustParseAddrPort("127.0.0.1:0"),
		routing: func() func() { return func() {} },
	}
	go func() {
		stopped <- serve(ctx, options, device, captureFn, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	invite := <-ready

	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	network := webrtc.NetworkTypeUDP4
	if invite.Address.Addr().Is6() {
		network = webrtc.NetworkTypeUDP6
	}
	settings.SetNetworkTypes([]webrtc.NetworkType{network})
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	videoTags := make(chan byte, 16)
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if len(pkt.Payload) >= 2 {
				select {
				case videoTags <- pkt.Payload[1]:
				default:
				}
			}
		}
	})
	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	control, err := peer.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	replies := make(chan []byte, 8)
	control.OnMessage(func(msg webrtc.DataChannelMessage) { replies <- msg.Data })

	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered

	resp, err := post(ctx, invite, "/connect", signaling.Offer{Preset: "wifi", Offer: *peer.LocalDescription()})
	if err != nil {
		t.Fatal(err)
	}
	var answer signaling.Answer
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		_ = resp.Body.Close()
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if err := peer.SetRemoteDescription(answer.Answer); err != nil {
		t.Fatal(err)
	}

	// Verify capabilities advertise liveQuality.
	select {
	case raw := <-replies:
		var caps struct {
			Type        string `json:"type"`
			LiveQuality bool   `json:"liveQuality"`
		}
		if err := json.Unmarshal(raw, &caps); err != nil || caps.Type != "capabilities" || !caps.LiveQuality {
			t.Fatalf("unexpected capabilities: %s", raw)
		}
	case <-ctx.Done():
		t.Fatal("capabilities not received")
	}

	// Verify initial capture config is wifi (1280x720@30fps, 2500kbps).
	select {
	case cfg1 := <-startedConfigs:
		if cfg1.Width != 1280 || cfg1.Height != 720 || cfg1.FPS != 30 || cfg1.BitrateKbps != 2500 {
			t.Fatalf("initial capture config = %+v, want 1280x720@30 2500kbps", cfg1)
		}
	case <-ctx.Done():
		t.Fatal("initial capture did not start")
	}

	// Wait for first RTP packet from capture run 1.
	select {
	case tag := <-videoTags:
		if tag != 1 {
			t.Fatalf("initial video tag = %d, want 1", tag)
		}
	case <-ctx.Done():
		t.Fatal("initial RTP did not arrive")
	}

	// Send an invalid preset first: must be ignored without restarting capture.
	if err := control.SendText(`{"type":"quality-set","preset":"bogus"}`); err != nil {
		t.Fatal(err)
	}
	// Request live switch to wired (1920x1080@60fps, 10000kbps).
	if err := control.SendText(`{"type":"quality-set","preset":"wired"}`); err != nil {
		t.Fatal(err)
	}

	select {
	case cfg2 := <-startedConfigs:
		if cfg2.Width != 1920 || cfg2.Height != 1080 || cfg2.FPS != 60 || cfg2.BitrateKbps != 10000 {
			t.Fatalf("switched capture config = %+v, want 1920x1080@60 10000kbps", cfg2)
		}
	case <-ctx.Done():
		t.Fatal("capture did not restart after quality-set")
	}

	// Expect a stream notification confirming the new preset.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case raw := <-replies:
			var msg struct {
				Type   string `json:"type"`
				Preset string `json:"preset"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
				FPS    int    `json:"fps"`
				Kbps   int    `json:"kbps"`
			}
			if json.Unmarshal(raw, &msg) == nil && msg.Type == "stream" && msg.Preset == "wired" {
				if msg.Width != 1920 || msg.Height != 1080 || msg.FPS != 60 || msg.Kbps != 10000 {
					t.Fatalf("unexpected stream notice: %+v", msg)
				}
				goto gotNotice
			}
		case <-deadline:
			t.Fatal("did not receive stream notice for wired preset")
		}
	}
gotNotice:

	// Verify RTP packets from the restarted capture (run 2) keep arriving over the same PeerConnection.
	deadline = time.After(3 * time.Second)
	for {
		select {
		case tag := <-videoTags:
			if tag == 2 {
				return
			}
		case <-deadline:
			t.Fatal("restarted video RTP did not arrive after mid-session quality switch")
		}
	}
}
