// Command viewerhost serves color bars and logs remote input without accessing the desktop.
// Default to an emulator; real-phone tests specify both a local interface IP and the phone IP.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

func main() {
	inviteFile := flag.String("invite-file", "", "temporary file for the private invitation")
	localIP := flag.String("local-ip", "", "LAN IPv4 address of this computer (requires -phone-ip)")
	phoneIP := flag.String("phone-ip", "", "LAN IPv4 address of the allowed Android phone (requires -local-ip)")
	nearby := flag.Bool("nearby", false, "announce the synthetic host and accept discovery requests from the specified phone")
	drop := flag.Duration("drop-after", 0, "end the first connected session after this delay to exercise reconnection")
	duration := flag.Duration("duration", 10*time.Minute, "maximum test duration")
	flag.Parse()
	if *inviteFile == "" && !*nearby {
		log.Fatal("specify -invite-file or -nearby")
	}
	scope, err := networkScope(*localIP, *phoneIP)
	if err != nil {
		log.Fatal(err)
	}
	if (*nearby && !scope.phone.IsValid()) || *drop < 0 {
		log.Fatal("-nearby requires a LAN interface and one phone IP; -drop-after must be non-negative")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	if err := run(ctx, *inviteFile, scope, *nearby, *drop); err != nil {
		log.Fatal(err)
	}
}

type network struct {
	local, advertised, phone netip.Addr
}

func networkScope(local, phone string) (network, error) {
	if local == "" && phone == "" {
		// An Android emulator reaches the host loopback at 10.0.2.2.
		return network{local: netip.MustParseAddr("127.0.0.1"), advertised: netip.MustParseAddr("10.0.2.2")}, nil
	}
	host, err := netip.ParseAddr(local)
	allowed, phoneErr := netip.ParseAddr(phone)
	if err != nil || phoneErr != nil || !pairing.IsLocal(host) || !pairing.IsLocal(allowed) ||
		host.IsLoopback() || allowed.IsLoopback() || host == allowed {
		return network{}, errors.New("real-phone testing requires distinct LAN IPv4 addresses in -local-ip and -phone-ip")
	}
	return network{local: host, advertised: host, phone: allowed}, nil
}

type phoneListener struct {
	*net.TCPListener
	phone netip.Addr
}

func (l phoneListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptTCP()
		if err != nil {
			return nil, err
		}
		if conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap() == l.phone {
			return conn, nil
		}
		conn.Close()
	}
}

type phonePackets struct {
	*net.UDPConn
	phone netip.Addr
}

func (p phonePackets) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, peer, err := p.ReadFromUDPAddrPort(b)
		if err != nil {
			return 0, nil, err
		}
		if peer.Addr().Unmap() == p.phone {
			return n, net.UDPAddrFromAddrPort(peer), nil
		}
	}
}

func (p phonePackets) WriteTo(b []byte, addr net.Addr) (int, error) {
	peer, ok := addr.(*net.UDPAddr)
	if !ok || peer.AddrPort().Addr().Unmap() != p.phone {
		return 0, errors.New("destination is outside the selected phone")
	}
	return p.WriteToUDP(b, peer)
}

func run(ctx context.Context, inviteFile string, scope network, nearby bool, drop time.Duration) error {
	// Encode one independently decodable SMPTE test frame; repeat at 8 fps.
	frame, err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "smptebars=size=640x360",
		"-frames:v", "1", "-c:v", "libx264", "-profile:v", "baseline", "-pix_fmt", "yuv420p", "-f", "h264", "pipe:1").Output()
	if err != nil {
		return fmt.Errorf("encode test pattern: %w", err)
	}
	ip := net.IP(scope.local.AsSlice())
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip})
	if err != nil {
		return err
	}
	defer tcp.Close()
	port := tcp.Addr().(*net.TCPAddr).Port
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: port})
	if err != nil {
		return err
	}
	defer udp.Close()
	var listener net.Listener = tcp
	var packets net.PacketConn = udp
	if scope.phone.IsValid() {
		listener = phoneListener{tcp, scope.phone}
		packets = phonePackets{udp, scope.phone}
	}
	mux := webrtc.NewICEUDPMux(nil, packets)
	defer mux.Close()
	settings := webrtc.SettingEngine{}
	settings.SetLite(true)
	settings.SetICEUDPMux(mux)
	settings.SetIncludeLoopbackCandidate(scope.local.IsLoopback())
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(candidate net.IP) bool { return candidate.Equal(ip) })
	if scope.phone.IsValid() {
		settings.SetRemoteIPFilter(func(candidate net.IP) bool { return candidate.Equal(net.IP(scope.phone.AsSlice())) })
	} else {
		err = settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			Local: scope.local.String(), External: []string{scope.advertised.String()}, AsCandidateType: webrtc.ICECandidateTypeHost,
		})
		if err != nil {
			return err
		}
	}
	invite, certificate, err := pairing.New(netip.AddrPortFrom(scope.advertised, uint16(port)))
	if err != nil {
		return err
	}
	h := &fixture{api: webrtc.NewAPI(webrtc.WithSettingEngine(settings)), frame: frame, advertised: scope.advertised,
		invite: invite, dropAfter: drop}
	routes := http.NewServeMux()
	routes.HandleFunc("POST /connect", h.connect)
	routes.HandleFunc("POST /disconnect", h.disconnect)
	if nearby {
		stop, err := announce(ctx, scope, invite)
		if err != nil {
			return err
		}
		defer stop()
		routes.HandleFunc("POST /request", h.request)
	}
	server := signaling.Server(routes)
	server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}
	if inviteFile != "" {
		if err := os.WriteFile(inviteFile, []byte(invite.String()), 0600); err != nil {
			return err
		}
		defer os.Remove(inviteFile)
	}
	log.Printf("synthetic viewer host ready on %s:%d", scope.local, port)
	go func() { <-ctx.Done(); server.Close() }()
	defer h.close("")
	if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type fixture struct {
	api                *webrtc.API
	frame              []byte
	advertised         netip.Addr
	invite             pairing.Invite
	dropAfter          time.Duration
	dropOnce           sync.Once
	mu                 sync.Mutex
	peer               *webrtc.PeerConnection
	id                 string
	grant, activeToken string
	grantExpires       time.Time
}

func (h *fixture) close(id string) {
	h.mu.Lock()
	var old *webrtc.PeerConnection
	if id == "" || id == h.id {
		old, h.peer, h.id = h.peer, nil, ""
		h.activeToken = ""
	}
	h.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func (h *fixture) disconnect(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	h.mu.Lock()
	ok := matches(token, h.invite.Token) || matches(token, h.activeToken)
	h.mu.Unlock()
	if !ok {
		signaling.Error(w, 401, "配对授权已失效")
		return
	}
	var req signaling.Disconnect
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" {
		signaling.Error(w, 400, "会话编号无效")
		return
	}
	h.close(req.Session)
	w.WriteHeader(204)
}

func (h *fixture) connect(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	h.mu.Lock()
	ok := h.allowed(token)
	h.mu.Unlock()
	if !ok {
		signaling.Error(w, 401, "配对授权已失效")
		return
	}
	var req signaling.Offer
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Offer.Type != webrtc.SDPTypeOffer {
		signaling.Error(w, 400, "连接请求格式无效")
		return
	}
	peer, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		signaling.Error(w, 500, err.Error())
		return
	}
	id := rand.Text()
	h.mu.Lock()
	if !h.allowed(token) {
		h.mu.Unlock()
		peer.Close()
		signaling.Error(w, 401, "配对授权已失效")
		return
	}
	if h.peer != nil {
		h.mu.Unlock()
		peer.Close()
		signaling.Error(w, 409, "测试主机已有连接")
		return
	}
	h.peer, h.id, h.activeToken, h.grant = peer, id, token, ""
	h.mu.Unlock()
	peer.OnDataChannel(func(channel *webrtc.DataChannel) {
		var held bool
		var startX, startY float64
		channel.OnOpen(func() {
			log.Printf("channel open %s", channel.Label())
			if channel.Label() == "control" {
				_ = channel.SendText(`{"type":"capabilities","input":true,"hostOS":"windows","positionedWheel":true}`)
			}
		})
		channel.OnMessage(func(data webrtc.DataChannelMessage) {
			var event struct {
				Type            string `json:"type"`
				X, Y            float64
				Button          int
				Down            bool
				DeltaX, DeltaY  float64
				Res             string
				Decoded, RxPkts int
			}
			if json.Unmarshal(data.Data, &event) != nil {
				return
			}
			switch event.Type {
			case "button", "move", "wheel", "key", "release":
				log.Printf("input %s button=%d down=%t x=%.3f y=%.3f dx=%.0f dy=%.0f", event.Type, event.Button, event.Down, event.X, event.Y, event.DeltaX, event.DeltaY)
				if event.Type == "release" {
					held = false
				}
				if event.Type == "button" && event.Button == 0 {
					if event.Down {
						held, startX, startY = true, event.X, event.Y
					} else if held {
						held = false
						action := "click"
						if math.Hypot(event.X-startX, event.Y-startY) >= .03 {
							action = "drag"
						}
						log.Printf("completed %s from (%.3f,%.3f) to (%.3f,%.3f)", action, startX, startY, event.X, event.Y)
					}
				}
			case "telemetry":
				log.Printf("viewer telemetry resolution=%q decoded=%d packets=%d", event.Res, event.Decoded, event.RxPkts)
			}
		})
	})
	ctx, stop := context.WithCancel(context.Background())
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		log.Printf("peer %s", state)
		switch state {
		case webrtc.PeerConnectionStateConnected:
			if h.dropAfter > 0 {
				h.dropOnce.Do(func() {
					time.AfterFunc(h.dropAfter, func() {
						log.Printf("test: dropping first session to verify reconnect")
						h.close(id)
					})
				})
			}
		case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateDisconnected:
			stop()
			go h.close(id)
		}
	})
	video, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "screen", "synthetic")
	if err == nil {
		_, err = peer.AddTrack(video)
	}
	if err == nil {
		err = peer.SetRemoteDescription(req.Offer)
	}
	var answer webrtc.SessionDescription
	if err == nil {
		answer, err = peer.CreateAnswer(nil)
	}
	if err == nil {
		done := webrtc.GatheringCompletePromise(peer)
		err = peer.SetLocalDescription(answer)
		if err == nil {
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				err = errors.New("candidate gathering timed out")
			}
		}
	}
	if err == nil && !strings.Contains(peer.LocalDescription().SDP, " "+h.advertised.String()+" ") {
		err = errors.New("expected host candidate missing")
	}
	if err != nil {
		stop()
		h.close(id)
		signaling.Error(w, 400, err.Error())
		return
	}
	signaling.JSON(w, 200, signaling.Answer{Session: id, Answer: *peer.LocalDescription()})
	go func() {
		const period = time.Second / 8
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = video.WriteSample(media.Sample{Data: h.frame, Duration: period})
			}
		}
	}()
}

func bearer(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func matches(token, expected string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

// The caller holds h.mu. Network ingress is additionally limited to one selected phone.
func (h *fixture) allowed(token string) bool {
	return matches(token, h.invite.Token) || (time.Now().Before(h.grantExpires) && matches(token, h.grant))
}
