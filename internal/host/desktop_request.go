package host

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"lanremote/internal/pairing"
)

func (d *Desktop) RequestConnection(ctx context.Context, id string) (string, error) {
	d.mu.Lock()
	run := d.run
	parentCtx := d.ctx
	if run != nil && run.ctx.Err() == nil {
		parentCtx = run.ctx
	}
	d.mu.Unlock()

	devices := d.discoveredDevices()
	if len(devices) == 0 {
		return "", errors.New("自动发现当前不可用，请使用配对链接")
	}
	for _, device := range devices {
		if device.ID != id {
			continue
		}
		address, err := netip.ParseAddrPort(device.Address)
		fingerprint, fingerprintErr := hex.DecodeString(device.Fingerprint)
		var peer pairing.Invite
		if err != nil || !pairing.IsLocal(address.Addr()) || address.Port() == 0 || fingerprintErr != nil || len(fingerprint) != len(peer.Fingerprint) {
			log.Printf("[viewer] 请求连接 %s(%s) 失败: 设备地址或证书指纹无效", device.Name, device.Address)
			break
		}
		peer.Address = address
		copy(peer.Fingerprint[:], fingerprint)
		log.Printf("[viewer] 发起连接请求 -> %s (%s)", device.Name, device.Address)
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		stop := context.AfterFunc(parentCtx, cancel)
		defer stop()
		invite, reqErr := requestConnection(ctx, peer, d.DeviceName())
		if reqErr != nil {
			var statusErr *requestStatusError
			if errors.As(reqErr, &statusErr) && statusErr.canFallbackToOwnerInvite() {
				if saved, ok := d.savedOwnerInvite(peer.Fingerprint, address); ok {
					log.Printf("[viewer] 目标设备要求配对链接，已自动复用本机保存的配对链接 -> %s (%s)", device.Name, device.Address)
					return saved, nil
				}
			}
			log.Printf("[viewer] 请求连接 %s (%s) 失败: %v", device.Name, device.Address, reqErr)
		} else {
			log.Printf("[viewer] 已获得 %s (%s) 连接授权", device.Name, device.Address)
		}
		return invite, reqErr
	}
	log.Printf("[viewer] 找不到待连接设备 id=%s（当前已发现 %d 台设备）", id, len(devices))
	return "", errors.New("找不到该设备，请确认对方仍在同一局域网内开启应用")
}

func (d *Desktop) savedOwnerInvite(fingerprint [32]byte, address netip.AddrPort) (string, bool) {
	d.mu.Lock()
	saved, ok := d.ownerInvites[fingerprint]
	d.mu.Unlock()
	if !ok || saved.Token == "" {
		return "", false
	}
	if address.IsValid() {
		saved.Address = address
	}
	return saved.String(), true
}

type requestStatusError struct {
	status        int
	message       string
	requireInvite bool
}

func (e *requestStatusError) Error() string {
	return e.message
}

func (e *requestStatusError) canFallbackToOwnerInvite() bool {
	return e.requireInvite || e.status == http.StatusNotFound
}

func requestConnection(ctx context.Context, peer pairing.Invite, name string) (string, error) {
	body, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: name})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+peer.Address.String()+"/request", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	tlsConfig := peer.TLSConfig()
	tlsConfig.GetClientCertificate = discoveryClientCertificate
	transport := &http.Transport{
		DialContext: (&net.Dialer{Timeout: 4 * time.Second}).DialContext, TLSClientConfig: tlsConfig,
		TLSHandshakeTimeout: 4 * time.Second, DisableKeepAlives: true,
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		log.Printf("[viewer] POST https://%s/request 网络错误: %v", peer.Address, err)
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return "", errors.New("无法连接 " + peer.Address.String() + "。请确认对方仍在共享，并允许当前局域网访问该 TCP 端口。")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("对方未在规定时间内确认连接，请重试")
		}
		if errors.Is(err, context.Canceled) {
			return "", errors.New("连接请求已取消")
		}
		if errors.Is(err, pairing.ErrFingerprint) {
			return "", errors.New("设备身份已改变，请刷新设备列表后重试")
		}
		return "", errors.New("无法请求连接。请确认两台设备在同一局域网，并允许应用通过专用网络防火墙。")
	}
	defer response.Body.Close()
	var rawBody []byte
	if response.StatusCode != http.StatusOK {
		rawBody, _ = io.ReadAll(io.LimitReader(response.Body, 512))
		log.Printf("[viewer] POST https://%s/request 返回 HTTP %d: %s", peer.Address, response.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	switch response.StatusCode {
	case http.StatusOK:
		var reply struct {
			Invite string `json:"invite"`
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 4097))
		if err != nil || len(data) > 4096 || json.Unmarshal(data, &reply) != nil {
			break
		}
		invite, err := pairing.Parse(reply.Invite)
		if err == nil && invite.Address == peer.Address && invite.Fingerprint == peer.Fingerprint {
			return invite.String(), nil
		}
	case http.StatusForbidden:
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rawBody, &payload) == nil && strings.Contains(payload.Error, "配对链接") {
			return "", &requestStatusError{
				status:        response.StatusCode,
				message:       payload.Error,
				requireInvite: true,
			}
		}
		return "", &requestStatusError{
			status:  response.StatusCode,
			message: "对方未允许本次连接，可稍后从附近设备重新请求。",
		}
	case http.StatusConflict:
		return "", errors.New("对方设备正在处理另一项连接，请稍后重试")
	case http.StatusRequestTimeout:
		return "", errors.New("对方未在规定时间内确认连接，请重试")
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return "", &requestStatusError{
			status:  response.StatusCode,
			message: "对方设备当前未接受连接，可以使用配对链接手动连接",
		}
	}
	return "", errors.New("对方设备返回了无效的连接响应")
}
