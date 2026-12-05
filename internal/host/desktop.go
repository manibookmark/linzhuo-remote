package host

import (
	"context"
	"encoding/hex"
	"errors"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/discovery"
	"lanremote/internal/input"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
)

type DesktopStatus struct {
	Available       bool                     `json:"available"`
	State           string                   `json:"state"`
	Invite          string                   `json:"invite,omitempty"`
	Error           string                   `json:"error,omitempty"`
	Detail          string                   `json:"detail,omitempty"`
	RuntimeProgress *capture.RuntimeProgress `json:"runtimeProgress,omitempty"`
	Address         string                   `json:"address,omitempty"`
	Name            string                   `json:"name"`
	Devices         []discovery.Device       `json:"devices"`
	Request         *ApprovalRequest         `json:"request,omitempty"`
	DiscoveryError  string                   `json:"discoveryError,omitempty"`
	MicDevice       string                   `json:"micDevice,omitempty"`
	MicProblem      string                   `json:"micProblem,omitempty"`
}

// Desktop manages the discoverable host listener and its current session.
type Desktop struct {
	ctx        context.Context
	cancel     context.CancelFunc
	name       string
	mu            sync.Mutex
	run           *desktopRun
	status        DesktopStatus
	updater       UpdateController
	micInstalling bool
	micChecked    time.Time
	micDevice     string
	micProblem    string
}

type desktopRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	host   *host
	search *discovery.Service
}

func NewDesktop(ctx context.Context) *Desktop {
	ctx, cancel := context.WithCancel(ctx)
	d := &Desktop{ctx: ctx, cancel: cancel, name: computerName()}
	d.status = d.statusFor("idle")
	// Undo speaker/default-device changes left by a session that was killed.
	go capture.RestorePendingAudioRouting()
	return d
}

func (d *Desktop) Status() DesktopStatus {
	d.mu.Lock()
	status := d.status
	var listener *host
	var search *discovery.Service
	if d.run != nil && d.run.ctx.Err() == nil {
		listener, search = d.run.host, d.run.search
	}
	needMicRefresh := d.micChecked.IsZero() || time.Since(d.micChecked) >= 5*time.Second
	micDevice, micProblem := d.micDevice, d.micProblem
	d.mu.Unlock()
	if needMicRefresh {
		micDevice, micProblem = capture.MicStatus()
		d.mu.Lock()
		d.micDevice, d.micProblem = micDevice, micProblem
		d.micChecked = time.Now()
		d.mu.Unlock()
	}
	status.MicDevice, status.MicProblem = micDevice, micProblem
	if search != nil {
		status.Devices = search.Devices()
	}
	if listener != nil {
		status.Request = listener.pendingRequest()
	}
	return status
}

func (d *Desktop) Start() DesktopStatus {
	d.mu.Lock()
	if d.run == nil && d.ctx.Err() == nil {
		ctx, cancel := context.WithCancel(d.ctx)
		run := &desktopRun{ctx: ctx, cancel: cancel, done: make(chan struct{})}
		d.run = run
		d.status = d.statusFor("starting")
		go d.serve(run)
	}
	d.mu.Unlock()
	return d.Status()
}

func (d *Desktop) Stop() DesktopStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil {
		d.status = d.statusFor("stopping")
		d.run.cancel()
	} else {
		d.status.Error = ""
	}
	return d.status
}

func (d *Desktop) Approve(id string, allow bool) error {
	d.mu.Lock()
	var listener *host
	if d.run != nil && d.run.ctx.Err() == nil {
		listener = d.run.host
	}
	d.mu.Unlock()
	if listener == nil {
		return errors.New("本机已停止接受连接")
	}
	return listener.approve(id, allow)
}

// InstallVirtualMic downloads and installs the official VB-Audio Virtual Cable
// driver on this Windows host, then refreshes cached microphone status.
func (d *Desktop) InstallVirtualMic(ctx context.Context) (DesktopStatus, error) {
	d.mu.Lock()
	if d.micInstalling {
		d.mu.Unlock()
		return d.Status(), errors.New("虚拟麦克风驱动正在安装中，请稍候")
	}
	d.micInstalling = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.micInstalling = false
		d.micChecked = time.Time{} // Force fresh WASAPI probe on next Status().
		d.mu.Unlock()
	}()
	err := capture.InstallVBCable(ctx)
	return d.Status(), err
}

func (d *Desktop) statusFor(state string) DesktopStatus {
	return DesktopStatus{Available: true, State: state, Name: d.name, Devices: []discovery.Device{}}
}

func (d *Desktop) Close() {
	d.cancel()
	d.mu.Lock()
	run := d.run
	d.mu.Unlock()
	if run != nil {
		<-run.done
	}
}

func (d *Desktop) serve(run *desktopRun) {
	defer run.cancel()
	problem := d.runHost(run)
	d.mu.Lock()
	defer d.mu.Unlock()
	if run.ctx.Err() != nil {
		problem = ""
	}
	d.status = d.statusFor("idle")
	d.status.Error = problem
	d.run = nil
	close(run.done)
}

func (d *Desktop) runHost(run *desktopRun) string {
	ctx := run.ctx
	if ctx.Err() != nil {
		return ""
	}
	ip, err := desktopAddress(ctx)
	if err != nil {
		log.Printf("选择局域网地址失败: %v", err)
		return "没有找到局域网 IPv4 地址。请连接 Wi-Fi 或网线后重试。"
	}
	ffmpeg, err := desktopFFmpeg(ctx, func(progress capture.RuntimeProgress) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if ctx.Err() == nil {
			p := progress
			d.status.RuntimeProgress = &p
			if progress.Phase == "extracting" {
				d.status.Detail = "下载完成，正在校验并解压 FFmpeg 视频组件…"
			} else {
				d.status.Detail = "首次运行正在下载 FFmpeg 精简视频组件（约 39 MiB），完成后自动开启远控。"
			}
		}
	})
	if err != nil {
		log.Printf("查找 FFmpeg 失败: %v", err)
		if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
			return "无法准备 FFmpeg。请检查 GitHub 网络连接并重试，也可以先在本机安装 FFmpeg。"
		}
		return "没有找到 FFmpeg。请在本机安装 FFmpeg 后重试。"
	}
	device, err := input.New()
	if err != nil {
		log.Printf("初始化键鼠控制失败: %v", err)
		return "无法初始化键鼠控制。请在已登录的桌面中启动应用，并检查系统权限。"
	}
	if ctx.Err() != nil {
		return ""
	}
	options := Options{
		Listen:     netip.AddrPortFrom(ip, 0),
		FFmpeg:     ffmpeg,
		Encoder:    "auto",
		approvals:  true,
		deviceName: d.name,
		peers: func() []diag.PeerInfo {
			d.mu.Lock()
			var search *discovery.Service
			if d.run != nil && d.run.ctx.Err() == nil {
				search = d.run.search
			}
			d.mu.Unlock()
			return discoveryPeers(search)
		},
		updater: func() UpdateController {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.updater
		},
		onSession: func(connected bool, problem string) {
			d.mu.Lock()
			defer d.mu.Unlock()
			if ctx.Err() == nil {
				d.status.State = "waiting"
				if connected {
					d.status.State = "connected"
				}
				d.status.Error = problem
			}
		},
	}
	var searchMu sync.Mutex
	var search *discovery.Service
	err = serve(ctx, options, device, capture.Start, log.Default(), func(invite pairing.Invite, listener *host) {
		localDev := discovery.Device{
			Name: d.name, Address: invite.Address.String(), Fingerprint: hex.EncodeToString(invite.Fingerprint[:]),
		}
		self := selfPeerInfo(d.name, invite.Address.String(), invite.Fingerprint)
		started, searchErr := discovery.Start(ctx, localDev)
		if searchErr == nil {
			searchMu.Lock()
			search = started
			searchMu.Unlock()
		}
		d.mu.Lock()
		if ctx.Err() == nil {
			run.host, run.search = listener, started
			d.status = d.statusFor("waiting")
			d.status.Invite, d.status.Address = invite.String(), invite.Address.String()
			if searchErr != nil {
				log.Printf("局域网自动发现启动失败（将在后台自动重试）: %v", searchErr)
				d.status.DiscoveryError = "正在重试开启局域网自动发现，也可先用配对链接连接。"
			} else {
				go d.syncPeersSnapshot(ctx, self, started)
			}
		}
		d.mu.Unlock()
		if searchErr != nil {
			go func() {
				for attempt := 1; attempt <= 5; attempt++ {
					select {
					case <-ctx.Done():
						return
					case <-time.After(1500 * time.Millisecond):
					}
					retry, retryErr := discovery.Start(ctx, localDev)
					if retryErr != nil {
						continue
					}
					searchMu.Lock()
					search = retry
					searchMu.Unlock()
					d.mu.Lock()
					if ctx.Err() == nil && d.run == run {
						run.search = retry
						d.status.DiscoveryError = ""
					}
					d.mu.Unlock()
					log.Printf("局域网自动发现已自动恢复（第 %d 次重试）", attempt)
					go d.syncPeersSnapshot(ctx, self, retry)
					return
				}
				d.mu.Lock()
				if ctx.Err() == nil && d.run == run {
					d.status.DiscoveryError = "无法开启自动发现，可通过配对链接手动连接。"
				}
				d.mu.Unlock()
			}()
		}
	})
	searchMu.Lock()
	activeSearch := search
	searchMu.Unlock()
	if activeSearch != nil {
		activeSearch.Close()
	}
	if err != nil {
		log.Printf("局域网被控端退出: %v", err)
		return "无法开启局域网被控端。请检查网络连接和专用网络防火墙，再重试。"
	}
	return ""
}

func computerName() string {
	name, _ := os.Hostname()
	name = strings.TrimSpace(strings.Map(func(character rune) rune {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return -1
		}
		return character
	}, name))
	if runes := []rune(name); len(runes) > 64 {
		name = strings.TrimSpace(string(runes[:64]))
	}
	for len(name) > 128 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	name = strings.TrimSpace(name)
	if !validComputerName(name) {
		return "Linzhuo"
	}
	return name
}

func desktopAddress(ctx context.Context) (netip.Addr, error) {
	choice, _ := netinfo.Preferred(ctx)
	if !choice.Addr.IsValid() {
		return netip.Addr{}, errors.New("no active private IPv4 address")
	}
	log.Printf("局域网地址 %s（%s，%s）", choice.Addr, choice.Name, choice.Link)
	return choice.Addr, nil
}

func desktopFFmpeg(ctx context.Context, onProgress func(capture.RuntimeProgress)) (string, error) {
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name = "ffmpeg.exe"
	}
	if executable, err := os.Executable(); err == nil {
		packaged := filepath.Join(filepath.Dir(executable), "runtime", name)
		if path, err := exec.LookPath(packaged); err == nil {
			return path, nil
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	return capture.InstallFFmpeg(ctx, onProgress)
}
