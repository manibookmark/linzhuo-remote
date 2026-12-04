package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	webview "github.com/jchv/go-webview2"

	"lanremote/internal/update"
)

const downloadPageURL = "https://lz.zj-ai.cn/"

type updateStatus struct {
	State          string `json:"state"`
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version,omitempty"`
	Notes          string `json:"notes,omitempty"`
	Message        string `json:"message,omitempty"`
	ReceivedBytes  int64  `json:"receivedBytes"`
	TotalBytes     int64  `json:"totalBytes"`
	CanReveal      bool   `json:"canReveal,omitempty"`
}

type desktopUpdater struct {
	ctx       context.Context
	cancel    context.CancelFunc
	client    *update.Client
	window    webview.WebView
	base      string
	key       string
	mu        sync.Mutex
	downloads sync.WaitGroup
	status    updateStatus
	release   *update.Release
	stage     *update.Stage
}

func bindUpdate(ctx context.Context, window webview.WebView, launchURL string) (func(), error) {
	base, key, ok := strings.Cut(launchURL, "#desktop=")
	if !ok || key == "" {
		return nil, errors.New("无法初始化邻桌更新")
	}
	ctx, cancel := context.WithCancel(ctx)
	updater := &desktopUpdater{
		ctx: ctx, cancel: cancel, window: window, base: strings.TrimSuffix(base, "/"), key: key,
		status: updateStatus{State: "unconfigured", CurrentVersion: update.BuildVersion},
	}
	if client, err := update.NewClient(); err == nil {
		updater.client = client
		updater.status = updateStatus{State: "idle", CurrentVersion: client.Version()}
	}
	if err := window.Bind("linzhuoUpdate", updater.action); err != nil {
		cancel()
		return nil, err
	}
	if updater.client != nil {
		go updater.schedule()
	}
	return updater.close, nil
}

func (u *desktopUpdater) action(action, capability string) (updateStatus, error) {
	if subtle.ConstantTimeCompare([]byte(u.key), []byte(capability)) != 1 {
		return updateStatus{}, errors.New("请在当前邻桌窗口检查更新")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return updateStatus{}, errors.New("邻桌正在关闭")
	}
	switch action {
	case "status":
	case "check":
		u.checkLocked()
	case "install":
		switch u.status.State {
		case "available":
			u.status.State, u.status.Message = "connecting", ""
			u.status.ReceivedBytes, u.status.TotalBytes = 0, u.release.Size()
			u.downloads.Add(1)
			go u.download(u.release)
		case "ready":
			u.status.State, u.status.Message = "installing", ""
			go u.restart()
		}
	case "reveal":
		if u.stage == nil {
			return u.status, errors.New("尚未下载安装包")
		}
		if err := u.stage.Reveal(); err != nil {
			return u.status, err
		}
	case "open-downloads":
		if err := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", downloadPageURL).Start(); err != nil {
			return u.status, fmt.Errorf("无法打开下载页面：%w", err)
		}
	default:
		return updateStatus{}, errors.New("更新操作无效")
	}
	return u.status, nil
}

func (u *desktopUpdater) schedule() {
	// Even an offline LAN should reach the app without waiting for the release server.
	select {
	case <-u.ctx.Done():
		return
	case <-time.After(time.Second):
	}
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		u.mu.Lock()
		u.checkLocked()
		u.mu.Unlock()
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (u *desktopUpdater) checkLocked() {
	switch u.status.State {
	case "idle", "current", "available", "error":
		u.status.State, u.status.Message = "checking", ""
		u.status.ReceivedBytes, u.status.TotalBytes = 0, 0
		go u.check()
	}
}

func (u *desktopUpdater) check() {
	release, err := u.client.Check(u.ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		return
	}
	if err != nil {
		u.status.State, u.status.Message = "error", fmt.Sprintf("暂时无法检查更新：%v", err)
		return
	}
	u.release = release
	if release == nil {
		u.status.State, u.status.Version, u.status.Notes = "current", "", ""
		return
	}
	u.status.Version, u.status.Notes = release.Version(), release.Notes()
	// Automatically download and verify the signed installer in the background
	// so it is immediately ready for one-click silent installation.
	u.status.State, u.status.Message = "connecting", ""
	u.status.ReceivedBytes, u.status.TotalBytes = 0, release.Size()
	u.downloads.Add(1)
	go u.download(release)
}

func (u *desktopUpdater) download(release *update.Release) {
	defer u.downloads.Done()
	stage, err := u.client.Stage(u.ctx, release, func(progress update.DownloadProgress) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.status.State = string(progress.Phase)
		u.status.ReceivedBytes, u.status.TotalBytes = progress.Received, progress.Total
	})
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil {
		if stage != nil {
			_ = stage.Close()
		}
		return
	}
	if err != nil {
		u.status.State = "available"
		switch {
		case errors.Is(err, update.ErrDownloadStalled):
			u.status.Message = "下载长时间没有收到数据，请检查网络后重试。"
		case errors.Is(err, context.DeadlineExceeded):
			u.status.Message = "下载超时，请检查网络后重试。"
		default:
			u.status.Message = fmt.Sprintf("更新下载失败：%v", err)
		}
		return
	}
	if u.stage != nil {
		_ = u.stage.Close()
	}
	u.stage = stage
	u.status.State = "ready"
	u.status.CanReveal = true
}

func (u *desktopUpdater) restart() {
	ctx, cancel := context.WithTimeout(u.ctx, 2*time.Second)
	defer cancel()
	err := u.canRestart(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.stage == nil {
		return
	}
	if err == nil {
		err = u.stage.Start()
	}
	if err != nil {
		u.status.State, u.status.Message = "ready", err.Error()+"。你也可以打开安装包目录手动双击安装。"
		u.status.CanReveal = true
		return
	}
	// Keep the staged installer on disk until Inno Setup finishes; CleanupOldStages will remove it on next launch.
	u.stage = nil
	quitApp(uintptr(u.window.Window()))
}

func (u *desktopUpdater) canRestart(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.base+"/api/host/status", nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-LanRemote-Desktop", u.key)
	client := &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("无法确认当前远控状态，请稍后重试")
	}
	defer response.Body.Close()
	var status struct {
		State   string
		Request *json.RawMessage
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4*1024*1024)).Decode(&status) != nil {
		return errors.New("无法确认当前远控状态，请稍后重试")
	}
	if status.Request != nil || (status.State != "idle" && status.State != "waiting") {
		return errors.New("请先结束当前远控或连接请求，再安装更新")
	}
	return nil
}

func (u *desktopUpdater) close() {
	u.mu.Lock()
	u.cancel()
	stage := u.stage
	u.stage = nil
	u.mu.Unlock()
	u.downloads.Wait()
	if stage != nil {
		_ = stage.Close()
	}
}
