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
	"sort"
	"strings"
	"sync"
	"time"

	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/update"
)

// UpdateStatus mirrors the local desktop updater state for UI and LAN sync.
type UpdateStatus struct {
	State          string `json:"state"`
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version,omitempty"`
	Notes          string `json:"notes,omitempty"`
	Message        string `json:"message,omitempty"`
	ReceivedBytes  int64  `json:"receivedBytes"`
	TotalBytes     int64  `json:"totalBytes"`
	CanReveal      bool   `json:"canReveal,omitempty"`
	AutoInstall    bool   `json:"autoInstall,omitempty"`
}

// UpdateController bridges the platform desktop updater into the host LAN server.
type UpdateController interface {
	UpdateStatus() UpdateStatus
	TriggerRemoteUpdate(install bool) (UpdateStatus, error)
}

// PeerUpdateResult reports the update state of one discovered LAN device.
type PeerUpdateResult struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Address string        `json:"address"`
	Status  *UpdateStatus `json:"status,omitempty"`
	Error   string        `json:"error,omitempty"`
}

func (h *host) currentUpdater() UpdateController {
	if h.options.updater == nil {
		return nil
	}
	return h.options.updater()
}

func (h *host) getUpdate(w http.ResponseWriter, r *http.Request) {
	if _, ok := localRequester(w, r); !ok {
		return
	}
	ctrl := h.currentUpdater()
	if ctrl == nil {
		signaling.JSON(w, http.StatusOK, UpdateStatus{
			State:          "unconfigured",
			CurrentVersion: update.BuildVersion,
			Message:        "当前设备不支持自动更新（开发构建或非 Windows 桌面端）",
		})
		return
	}
	signaling.JSON(w, http.StatusOK, ctrl.UpdateStatus())
}

func (h *host) postUpdate(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	var req struct {
		Install bool `json:"install"`
	}
	if r.Body != nil {
		_ = signaling.ReadJSON(w, r, &req)
	}
	ctrl := h.currentUpdater()
	if ctrl == nil {
		signaling.JSON(w, http.StatusOK, UpdateStatus{
			State:          "unconfigured",
			CurrentVersion: update.BuildVersion,
			Message:        "当前设备不支持自动更新（开发构建或非 Windows 桌面端）",
		})
		return
	}
	if h.logger != nil {
		h.logger.Printf("[update] 收到局域网设备 %s 的同步更新请求 (install=%v)", source, req.Install)
	}
	status, err := ctrl.TriggerRemoteUpdate(req.Install)
	if err != nil {
		if h.logger != nil {
			h.logger.Printf("[update] 触发同步更新失败: %v", err)
		}
		signaling.Error(w, http.StatusConflict, err.Error())
		return
	}
	signaling.JSON(w, http.StatusOK, status)
}

// SetUpdater attaches the platform updater so LAN peers can query or trigger
// signed updates on this desktop host.
func (d *Desktop) SetUpdater(u UpdateController) {
	d.mu.Lock()
	d.updater = u
	d.mu.Unlock()
}

// NotifyUpdating informs any currently connected controller over the control
// DataChannel that this host is about to disconnect briefly to install an update
// and restart, allowing the controller to automatically reconnect once back online.
func (d *Desktop) NotifyUpdating(version string) {
	d.mu.Lock()
	var listener *host
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
	}
	d.mu.Unlock()
	if listener == nil {
		return
	}
	listener.mu.Lock()
	active := listener.active
	listener.mu.Unlock()
	if active == nil {
		return
	}
	if ch := active.controlDC.Load(); ch != nil {
		payload, _ := json.Marshal(struct {
			Type    string `json:"type"`
			Version string `json:"version,omitempty"`
		}{"host-updating", version})
		_ = ch.SendText(string(payload))
		log.Printf("[update] 已通知当前主控端：本机即将安装 v%s 并自动重启", version)
	}
}

// QueryPeerUpdates fetches GET /update concurrently from all discovered LAN peers.
func (d *Desktop) QueryPeerUpdates(ctx context.Context) []PeerUpdateResult {
	return d.syncPeerUpdates(ctx, nil, http.MethodGet, false)
}

// TriggerPeerUpdates sends POST /update concurrently to the specified peer IDs
// (or all discovered LAN peers when targetIDs is empty).
func (d *Desktop) TriggerPeerUpdates(ctx context.Context, targetIDs []string, install bool) []PeerUpdateResult {
	return d.syncPeerUpdates(ctx, targetIDs, http.MethodPost, install)
}

// TriggerLocalServiceUpdate asks the locally running LocalSystem LinzhuoService
// (discovered via ProgramData\Linzhuo\service-status.json) to check, download,
// verify, and install the latest signed release + refresh firewall rules with
// zero UAC prompts.
func (d *Desktop) TriggerLocalServiceUpdate(ctx context.Context) (UpdateStatus, error) {
	snap, ok := readServiceStatusSnapshot()
	if !ok || snap.Invite == "" {
		return UpdateStatus{}, errors.New("未读取到本地无人值守服务连接信息")
	}
	inv, err := pairing.Parse(snap.Invite)
	if err != nil {
		return UpdateStatus{}, fmt.Errorf("解析本地服务连接信息失败：%w", err)
	}
	return FetchPeerUpdate(ctx, inv, http.MethodPost, true)
}

func (d *Desktop) syncPeerUpdates(ctx context.Context, targetIDs []string, method string, install bool) []PeerUpdateResult {
	devices := d.discoveredDevices()
	if len(devices) == 0 {
		return []PeerUpdateResult{}
	}

	var want map[string]bool
	if len(targetIDs) > 0 {
		want = make(map[string]bool, len(targetIDs))
		for _, id := range targetIDs {
			want[id] = true
		}
	}

	var selected []discovery.Device
	for _, dev := range devices {
		if want == nil || want[dev.ID] {
			selected = append(selected, dev)
		}
	}

	results := make([]PeerUpdateResult, len(selected))
	var wg sync.WaitGroup
	for i, dev := range selected {
		wg.Add(1)
		go func(idx int, device discovery.Device) {
			defer wg.Done()
			res := PeerUpdateResult{
				ID:      device.ID,
				Name:    device.Name,
				Address: device.Address,
			}
			inv, err := diag.PeerInvite(device.Address, device.Fingerprint)
			if err != nil {
				res.Error = err.Error()
				results[idx] = res
				return
			}
			st, err := FetchPeerUpdate(ctx, inv, method, install)
			if err != nil {
				res.Error = err.Error()
				results[idx] = res
				return
			}
			res.Status = &st
			results[idx] = res
		}(i, dev)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		if results[i].Name == results[j].Name {
			return results[i].Address < results[j].Address
		}
		return results[i].Name < results[j].Name
	})
	return results
}

// FetchPeerUpdate calls GET /update or POST /update on a LAN peer over TLS 1.3
// with certificate SHA-256 fingerprint pinning.
func FetchPeerUpdate(ctx context.Context, peer pairing.Invite, method string, install bool) (UpdateStatus, error) {
	if method != http.MethodPost {
		method = http.MethodGet
	}
	var body io.Reader
	if method == http.MethodPost {
		data, _ := json.Marshal(struct {
			Install bool `json:"install"`
		}{Install: install})
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+peer.Address.String()+"/update", body)
	if err != nil {
		return UpdateStatus{}, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSClientConfig:     peer.TLSConfig(),
		TLSHandshakeTimeout: 3 * time.Second,
		DisableKeepAlives:   true,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return UpdateStatus{}, errors.New("设备证书指纹已变化，可能正在重启")
		}
		return UpdateStatus{}, fmt.Errorf("无法连接该设备：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return UpdateStatus{}, errors.New("该设备版本低于 v0.5.8，需在该机升级一次后才支持远端同步更新")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return UpdateStatus{}, err
	}
	if resp.StatusCode != http.StatusOK {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errPayload) == nil && errPayload.Error != "" {
			return UpdateStatus{}, errors.New(errPayload.Error)
		}
		return UpdateStatus{}, fmt.Errorf("同步更新请求失败 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var status UpdateStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return UpdateStatus{}, fmt.Errorf("解析更新状态失败：%w", err)
	}
	return status, nil
}
