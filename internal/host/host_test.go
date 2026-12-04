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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

// This exercises the encrypted offer, fixed UDP listener, media, control and
// release lifecycle without requiring a display or sending system input.
func TestLoopbackSession(t *testing.T) {
	t.Run("manual", func(t *testing.T) { testLoopbackSession(t, false) })
	t.Run("approved", func(t *testing.T) { testLoopbackSession(t, true) })
}

func testLoopbackSession(t *testing.T, approvals bool) {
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
	options := Options{
		Listen:    netip.MustParseAddrPort("127.0.0.1:0"),
		approvals: approvals,
		onSession: func(active bool, _ string) { connected <- active },
	}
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
	if approvals {
		invite = approvedInvite(t, ctx, <-hostReady, invite)
	} else {
		response, err := post(ctx, invite, "/request", map[string]string{"name": "Test Mac"})
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("manual host /request returned %s", response.Status)
		}
	}

	settings := webrtc.SettingEngine{}
	settings.SetSCTPMaxMessageSize(64 << 10)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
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
				audioRTP <- packet.Payload[0]
			} else {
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
	if approvals {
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
	result := make(chan struct {
		invite string
		err    error
	}, 1)
	request := func(requestCtx context.Context) {
		invite, err := requestConnection(requestCtx, manual, "Test Mac")
		result <- struct {
			invite string
			err    error
		}{invite, err}
	}
	waitForPrompt := func() *ApprovalRequest {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			if prompt := listener.pendingRequest(); prompt != nil {
				return prompt
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatal("host did not receive the approval prompt")
			}
		}
	}
	requestCtx, cancel := context.WithCancel(ctx)
	go request(requestCtx)
	canceled := waitForPrompt()
	cancel()
	if attempt := <-result; attempt.err == nil || !strings.Contains(attempt.err.Error(), "取消") {
		t.Fatalf("canceled request returned %+v", attempt)
	}
	// The canceled HTTP connection must disappear before accepting a fresh approval.
	for listener.pendingRequest() != nil {
		select {
		case <-time.After(5 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("canceled request remained visible")
		}
	}
	if err := listener.approve(canceled.ID, true); err == nil {
		t.Fatal("canceled request could still be approved")
	}

	go request(ctx)
	declined := waitForPrompt()
	if err := listener.approve(declined.ID, false); err != nil {
		t.Fatal(err)
	}
	if attempt := <-result; attempt.err == nil || !strings.Contains(attempt.err.Error(), "拒绝") {
		t.Fatalf("declined request returned %+v", attempt)
	}

	go request(ctx)
	pending := waitForPrompt()
	if pending.Name != "Test Mac" || pending.Address != "127.0.0.1" || pending.ID == declined.ID {
		t.Fatalf("unexpected approval prompt: %+v", pending)
	}
	if _, err := requestConnection(ctx, manual, "Other Mac"); err == nil || !strings.Contains(err.Error(), "另一项") {
		t.Fatalf("parallel request returned %v", err)
	}
	if err := listener.approve(pending.ID, true); err != nil {
		t.Fatal(err)
	}
	approved := <-result
	if approved.err != nil {
		t.Fatal(approved.err)
	}
	invite, err := pairing.Parse(approved.invite)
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
