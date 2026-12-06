//go:build windows

package capture

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/moutend/go-wca/pkg/wca"
	"golang.org/x/sys/windows"
)

const (
	vbCableMirrorURL   = "https://yl.zj-ai.cn/linzhuo/runtime/VBCABLE_Driver_Pack46.zip"
	vbCableDownloadURL = "https://download.vb-audio.com/Download_CABLE/VBCABLE_Driver_Pack46.zip"
	vbCableZIPSHA256   = "bc44e8974191a5a2427d6c979e2dab08dbb09925f3f435dfa2f0ba3e45b6eb90"
	vbCableMaxBytes    = 10 << 20 // 10 MiB safety limit
)

var (
	shell32Install  = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteExW = shell32Install.NewProc("ShellExecuteExW")
)

type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       windows.Handle
}

// InstallVBCable downloads the official WHQL-signed VB-Audio Virtual Cable
// package directly from VB-Audio's HTTPS server, verifies its SHA-256 hash,
// extracts it safely, runs VBCABLE_Setup_x64.exe -i -h with UAC elevation,
// and restores the user's previous default Windows playback/recording devices
// if driver installation changed them.
func InstallVBCable(ctx context.Context) error {
	if _, ok := FindVirtualMic(); ok {
		return nil
	}

	// Snapshot the user's current default audio endpoints so installing the
	// virtual cable does not silently hijack normal speakers or microphone.
	var prevRenderConsole, prevRenderMedia, prevRenderComm string
	var prevCapConsole, prevCapMedia, prevCapComm string
	onCOMThread(func(en *wca.IMMDeviceEnumerator) {
		prevRenderConsole = defaultEndpointID(en, wca.ERender, wca.EConsole)
		prevRenderMedia = defaultEndpointID(en, wca.ERender, wca.EMultimedia)
		prevRenderComm = defaultEndpointID(en, wca.ERender, wca.ECommunications)
		prevCapConsole = defaultEndpointID(en, wca.ECapture, wca.EConsole)
		prevCapMedia = defaultEndpointID(en, wca.ECapture, wca.EMultimedia)
		prevCapComm = defaultEndpointID(en, wca.ECapture, wca.ECommunications)
	})

	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法定位本机缓存目录：%w", err)
	}
	baseDir := filepath.Join(cache, "Linzhuo")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return fmt.Errorf("无法准备临时目录：%w", err)
	}
	workDir, err := os.MkdirTemp(baseDir, "vbcable-*")
	if err != nil {
		return fmt.Errorf("无法创建驱动安装目录：%w", err)
	}
	defer os.RemoveAll(workDir)

	zipPath := filepath.Join(workDir, "VBCABLE_Driver_Pack.zip")
	log.Printf("[mic-install] 正在下载虚拟声卡驱动...")
	if err := downloadVerifiedVBCableWithFallback(ctx, []string{vbCableMirrorURL, vbCableDownloadURL}, vbCableZIPSHA256, zipPath); err != nil {
		return err
	}

	extractDir := filepath.Join(workDir, "pack")
	if err := extractSafeZip(zipPath, extractDir); err != nil {
		return fmt.Errorf("解压驱动安装包失败：%w", err)
	}
	setupExe := filepath.Join(extractDir, "VBCABLE_Setup_x64.exe")
	if _, err := os.Stat(setupExe); err != nil {
		return errors.New("驱动安装包缺少 VBCABLE_Setup_x64.exe，请改用官网手动下载")
	}

	log.Printf("[mic-install] 正在启动官方驱动安装程序（等待管理员确认）...")
	if err := runElevatedSetup(ctx, setupExe, "-i -h", extractDir); err != nil {
		return err
	}

	// Wait briefly for Windows Audio to register the new virtual cable endpoints.
	deadline := time.Now().Add(8 * time.Second)
	detected := false
	var cableInfo VirtualMicInfo
	for time.Now().Before(deadline) {
		if info, ok := FindVirtualMic(); ok {
			detected = true
			cableInfo = info
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}

	// Put the user's normal speakers & mic back if VB-Cable setup took over defaults.
	if detected {
		onCOMThread(func(en *wca.IMMDeviceEnumerator) {
			if prevRenderConsole != "" && strings.EqualFold(defaultEndpointID(en, wca.ERender, wca.EConsole), cableInfo.RenderID) {
				_ = setDefaultEndpointRoles(prevRenderConsole, wca.EConsole)
			}
			if prevRenderMedia != "" && strings.EqualFold(defaultEndpointID(en, wca.ERender, wca.EMultimedia), cableInfo.RenderID) {
				_ = setDefaultEndpointRoles(prevRenderMedia, wca.EMultimedia)
			}
			if prevRenderComm != "" && strings.EqualFold(defaultEndpointID(en, wca.ERender, wca.ECommunications), cableInfo.RenderID) {
				_ = setDefaultEndpointRoles(prevRenderComm, wca.ECommunications)
			}
			if prevCapConsole != "" && strings.EqualFold(defaultEndpointID(en, wca.ECapture, wca.EConsole), cableInfo.CaptureID) {
				_ = setDefaultEndpointRoles(prevCapConsole, wca.EConsole)
			}
			if prevCapMedia != "" && strings.EqualFold(defaultEndpointID(en, wca.ECapture, wca.EMultimedia), cableInfo.CaptureID) {
				_ = setDefaultEndpointRoles(prevCapMedia, wca.EMultimedia)
			}
			if prevCapComm != "" && strings.EqualFold(defaultEndpointID(en, wca.ECapture, wca.ECommunications), cableInfo.CaptureID) {
				_ = setDefaultEndpointRoles(prevCapComm, wca.ECommunications)
			}
		})
		log.Printf("[mic-install] 虚拟麦克风安装成功并已检测到 %s，原默认音频设备已保持不变", cableInfo.Name)
		return nil
	}

	log.Printf("[mic-install] 安装程序已退出，但系统尚未枚举出新音频设备（可能需要重启电脑）")
	return errors.New("驱动安装程序已执行完成；若状态未自动变为「已就绪」，重启一次电脑即可生效")
}

func downloadVerifiedVBCableWithFallback(ctx context.Context, urls []string, expectedSHA256, destPath string) error {
	var lastErr error
	for i, rawURL := range urls {
		if err := downloadVerifiedVBCable(ctx, rawURL, expectedSHA256, destPath); err == nil {
			return nil
		} else {
			lastErr = err
			if ctx.Err() != nil {
				return err
			}
			if i+1 < len(urls) {
				log.Printf("[mic-install] 主镜像下载失败，自动切换官方备用源重试: %v", err)
			}
		}
	}
	return lastErr
}

func downloadVerifiedVBCable(ctx context.Context, rawURL, expectedSHA256, destPath string) error {
	dlCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !isAllowedVBCableHost(next.URL) {
				return errors.New("下载跳转到了非信任域名")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("无法下载官方驱动包，请检查网络或点击官网手动下载：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("官方驱动下载返回 HTTP %d，请改用官网手动下载", resp.StatusCode)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, vbCableMaxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("下载官方驱动包中断：%w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 || n > vbCableMaxBytes {
		return errors.New("下载的驱动包大小异常，请改用官网手动下载")
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA256) {
		return errors.New("官方驱动包版本已更新（校验和变化），请点击「官网手动下载」获取最新版")
	}
	return nil
}

func isAllowedVBCableHost(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	if strings.EqualFold(u.Hostname(), "yl.zj-ai.cn") {
		return strings.HasPrefix(u.Path, "/linzhuo/runtime/")
	}
	return isOfficialVBAudioHost(u)
}

func isOfficialVBAudioHost(u *url.URL) bool {
	if u == nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "vb-audio.com" || strings.HasSuffix(host, ".vb-audio.com")
}

func extractSafeZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(destDir) + string(os.PathSeparator)
	var totalBytes int64
	for _, entry := range zr.File {
		if entry.Mode()&os.ModeSymlink != 0 {
			continue
		}
		target := filepath.Clean(filepath.Join(destDir, entry.Name))
		if !strings.HasPrefix(strings.ToLower(target), strings.ToLower(cleanRoot)) {
			return errors.New("压缩包包含非法路径")
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, vbCableMaxBytes+1))
		totalBytes += n
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if totalBytes > vbCableMaxBytes*2 {
			return errors.New("解压体积超出限制")
		}
	}
	return nil
}

func runElevatedSetup(ctx context.Context, exePath, params, workDir string) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	paramPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}
	const (
		seeMaskNoCloseProcess = 0x00000040
		swHide                = 0
		errCancelled          = syscall.Errno(1223)
	)
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramPtr,
		lpDirectory:  dirPtr,
		nShow:        swHide,
	}
	r1, _, callErr := shellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if errors.Is(callErr, errCancelled) {
			return errors.New("已取消管理员授权，未安装虚拟麦克风驱动")
		}
		return fmt.Errorf("无法以管理员权限启动驱动安装程序：%w", callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(sei.hProcess)

	done := make(chan error, 1)
	go func() {
		event, err := windows.WaitForSingleObject(sei.hProcess, 60_000)
		if err != nil {
			done <- err
			return
		}
		if event == uint32(windows.WAIT_TIMEOUT) {
			done <- errors.New("驱动安装程序等待超时，请稍后重新检查状态")
			return
		}
		var code uint32
		if err := windows.GetExitCodeProcess(sei.hProcess, &code); err == nil && code != 0 && code != 3010 {
			// 3010 = ERROR_SUCCESS_REBOOT_REQUIRED (driver installed, reboot optional).
			done <- fmt.Errorf("驱动安装程序返回退出码 %d", code)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
