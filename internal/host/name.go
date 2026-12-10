package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/diag"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

type persistedDeviceSettings struct {
	DeviceName string `json:"deviceName"`
}

// SanitizeCustomDeviceName normalizes a user-provided custom device name.
// Returning ("", nil) means clear the custom name and revert to the OS hostname.
func SanitizeCustomDeviceName(raw string) (string, error) {
	cleaned := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, raw))
	if cleaned == "" {
		return "", nil
	}
	if utf8.RuneCountInString(cleaned) > 64 || len(cleaned) > 128 {
		return "", errors.New("设备名称过长，请控制在 64 个字符以内")
	}
	if !validComputerName(cleaned) {
		return "", errors.New("设备名称包含不支持的字符，请重新输入")
	}
	return cleaned, nil
}

func effectiveDeviceName(custom, fallback string) string {
	if custom != "" && validComputerName(custom) {
		return custom
	}
	if fallback != "" && validComputerName(fallback) {
		return fallback
	}
	return "Linzhuo"
}

func userDeviceSettingsPath() string {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return ""
	}
	return filepath.Join(cache, "Linzhuo", "settings.json")
}

func serviceDeviceSettingsPath() string {
	dir := diag.ServiceDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "settings.json")
}

func readDeviceNameFile(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cfg persistedDeviceSettings
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	name, err := SanitizeCustomDeviceName(cfg.DeviceName)
	if err != nil {
		return ""
	}
	return name
}

func writeDeviceNameFile(path, name string, mode os.FileMode) error {
	if path == "" {
		return errors.New("无法定位设备配置文件路径")
	}
	dirMode := os.FileMode(0o700)
	if mode&0o044 != 0 {
		dirMode = 0o755
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	data, err := json.MarshalIndent(persistedDeviceSettings{DeviceName: name}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, data, mode)
	}
	return nil
}

func loadCustomDeviceName(serviceMode bool) string {
	if serviceMode {
		return readDeviceNameFile(serviceDeviceSettingsPath())
	}
	if name := readDeviceNameFile(userDeviceSettingsPath()); name != "" {
		return name
	}
	return readDeviceNameFile(serviceDeviceSettingsPath())
}

// LoadUserDeviceName returns the user-saved custom device name (empty if default).
func LoadUserDeviceName() string {
	return loadCustomDeviceName(false)
}

// SaveServiceDeviceName writes the shared ProgramData device name configuration
// for LinzhuoService (used during elevated setup when migrating user settings).
func SaveServiceDeviceName(raw string) error {
	custom, err := SanitizeCustomDeviceName(raw)
	if err != nil {
		return err
	}
	return writeDeviceNameFile(serviceDeviceSettingsPath(), custom, 0o644)
}

// DeviceName returns the current effective advertised name of this desktop host.
func (d *Desktop) DeviceName() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.name
}

// CustomDeviceName returns the user-configured custom device name (empty if default).
func (d *Desktop) CustomDeviceName() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.customName
}

func (d *Desktop) applyLocalRename(custom string) string {
	d.mu.Lock()
	d.customName = custom
	effective := effectiveDeviceName(custom, d.defaultName)
	d.name = effective
	d.status.Name = effective
	d.status.CustomName = custom
	d.status.DefaultName = d.defaultName
	var listener *host
	var searchName func(string) bool
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
		if d.run.search != nil {
			searchName = d.run.search.SetName
		}
	}
	svcMode := d.serviceMode
	d.mu.Unlock()

	if svcMode {
		_ = writeDeviceNameFile(serviceDeviceSettingsPath(), custom, 0o644)
	} else {
		_ = writeDeviceNameFile(userDeviceSettingsPath(), custom, 0o600)
	}
	if listener != nil {
		listener.setDeviceName(effective)
	}
	if searchName != nil {
		searchName(effective)
	}
	log.Printf("[host] 本机设备名称已更新为 %q (custom=%q serviceMode=%v)", effective, custom, svcMode)
	return effective
}

// SetDeviceName persists and live-broadcasts a new device name (empty resets to
// the system hostname). When LinzhuoService manages this host, it forwards the
// rename over authenticated local TLS so the service updates immediately too.
func (d *Desktop) SetDeviceName(ctx context.Context, raw string) (DesktopStatus, error) {
	custom, err := SanitizeCustomDeviceName(raw)
	if err != nil {
		return d.Status(), err
	}

	d.mu.Lock()
	svcMode := d.serviceMode
	d.mu.Unlock()

	if svcMode {
		d.applyLocalRename(custom)
		return d.Status(), nil
	}

	if err := writeDeviceNameFile(userDeviceSettingsPath(), custom, 0o600); err != nil {
		return d.Status(), fmt.Errorf("保存设备名称失败：%w", err)
	}

	d.applyLocalRename(custom)

	if _, svcRunning := d.serviceState(); svcRunning {
		if snap, ok := readServiceStatusSnapshot(); ok && snap.Invite != "" {
			if err := forwardServiceRename(ctx, snap.Invite, custom); err != nil {
				log.Printf("[host] 同步设备名称到无人值守服务失败: %v", err)
				return d.Status(), fmt.Errorf("本机名称已保存，但同步到无人值守服务失败：%w", err)
			}
			// Give the service snapshot a brief moment to reflect the new name.
			time.Sleep(150 * time.Millisecond)
		}
	}
	return d.Status(), nil
}

func forwardServiceRename(ctx context.Context, inviteStr, custom string) error {
	inv, err := pairing.Parse(inviteStr)
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: custom})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Authority()+"/rename", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+inv.Token)
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:         inv.DialContext,
			TLSClientConfig:     inv.TLSConfig(),
			TLSHandshakeTimeout: 2 * time.Second,
			DisableKeepAlives:   true,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("服务返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func (h *host) currentDeviceName() string {
	h.mu.Lock()
	name := h.deviceName
	h.mu.Unlock()
	if name == "" {
		return computerName()
	}
	return name
}

func (h *host) setDeviceName(name string) {
	h.mu.Lock()
	h.deviceName = name
	h.mu.Unlock()
}

func (h *host) rename(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	local := requestLocalAddress(r)
	if !local.IsValid() {
		local = h.invite.Address
	}
	if !source.IsLoopback() && source != local.Addr() {
		signaling.Error(w, http.StatusForbidden, "只允许本机修改设备名称")
		return
	}
	if !tokenEqual(bearer(r), h.invite.Token) {
		pairingExpired(w)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil {
		signaling.Error(w, http.StatusBadRequest, "设备名称参数无效")
		return
	}
	custom, err := SanitizeCustomDeviceName(req.Name)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var effective string
	if h.options.onRename != nil {
		effective = h.options.onRename(custom)
	} else {
		effective = effectiveDeviceName(custom, computerName())
		h.setDeviceName(effective)
	}
	signaling.JSON(w, http.StatusOK, struct {
		Name string `json:"name"`
	}{Name: effective})
}
