//go:build darwin

package capture

import (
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
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	blackHoleMirrorURL   = "https://yl.zj-ai.cn/linzhuo/runtime/BlackHole2ch-0.7.1.pkg"
	blackHoleDownloadURL = "https://existential.audio/downloads/BlackHole2ch-0.7.1.pkg"
	blackHolePKGSHA256   = "57b540f27a3e29c37e310e01bee0fdfab76733087e47f997ef9dccf851400dcf"
	blackHoleMaxBytes    = 5 << 20
)

// InstallVBCable installs the signed & notarized universal BlackHole 2ch virtual
// audio loopback driver on macOS (mirror-first with official upstream fallback),
// prompts via native macOS administrator authorization, reloads coreaudiod, and
// preserves the user's original default speaker and microphone.
func InstallVBCable(ctx context.Context) error {
	if _, ok := FindVirtualMic(); ok {
		return nil
	}

	prevOut := caGetDefaultOutputDevice()
	prevIn := caGetDefaultInputDevice()

	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("无法定位本机缓存目录：%w", err)
	}
	baseDir := filepath.Join(cache, "Linzhuo")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return fmt.Errorf("无法准备临时目录：%w", err)
	}
	workDir, err := os.MkdirTemp(baseDir, "blackhole-*")
	if err != nil {
		return fmt.Errorf("无法创建驱动安装目录：%w", err)
	}
	defer os.RemoveAll(workDir)

	pkgPath := filepath.Join(workDir, "BlackHole2ch-0.7.1.pkg")
	log.Printf("[mic-install] 正在下载 BlackHole 2ch 虚拟声卡驱动...")
	if err := downloadVerifiedBlackHole(ctx, []string{blackHoleMirrorURL, blackHoleDownloadURL}, blackHolePKGSHA256, pkgPath); err != nil {
		return err
	}

	log.Printf("[mic-install] 正在请求 macOS 管理员授权安装 BlackHole 2ch...")
	// Escape single quotes cleanly for sh inside AppleScript do shell script.
	safePkg := strings.ReplaceAll(pkgPath, "'", `'\''`)
	shellCmd := fmt.Sprintf("/usr/sbin/installer -pkg '%s' -target / && (/usr/bin/killall -9 coreaudiod || true)", safePkg)
	appleScript := fmt.Sprintf(`do shell script %q with administrator privileges`, shellCmd)
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", appleScript)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "user canceled") || strings.Contains(msg, "-128") {
			return errors.New("已取消管理员授权，未安装虚拟麦克风驱动")
		}
		if msg != "" {
			return fmt.Errorf("安装 BlackHole 2ch 失败：%s", msg)
		}
		return fmt.Errorf("安装 BlackHole 2ch 失败：%w", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := FindVirtualMic(); ok {
			if prevOut != 0 && caGetDefaultOutputDevice() == info.deviceID {
				caSetDefaultOutputDevice(prevOut)
			}
			if prevIn != 0 && caGetDefaultInputDevice() == info.deviceID {
				caSetDefaultInputDevice(prevIn)
			}
			log.Printf("[mic-install] 虚拟麦克风安装成功并已检测到 %s", info.Name)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return errors.New("BlackHole 2ch 已安装完成；若状态未自动变为「已就绪」，稍等片刻或重启一次邻桌即可生效")
}

func downloadVerifiedBlackHole(ctx context.Context, urls []string, expectedSHA256, destPath string) error {
	var lastErr error
	for i, rawURL := range urls {
		if err := downloadSingleBlackHole(ctx, rawURL, expectedSHA256, destPath); err == nil {
			return nil
		} else {
			lastErr = err
			if ctx.Err() != nil {
				return err
			}
			if i+1 < len(urls) {
				log.Printf("[mic-install] 主镜像下载失败，切换官方源重试: %v", err)
			}
		}
	}
	return lastErr
}

func downloadSingleBlackHole(ctx context.Context, rawURL, expectedSHA256, destPath string) error {
	dlCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 || !isAllowedBlackHoleHost(next.URL) {
				return errors.New("下载跳转到了非信任域名")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("无法下载 BlackHole 2ch 驱动包：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("驱动下载返回 HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, blackHoleMaxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("下载驱动包中断：%w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 || n > blackHoleMaxBytes {
		return errors.New("下载的驱动包大小异常")
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedSHA256) {
		return errors.New("驱动包 SHA-256 校验未通过")
	}
	return nil
}

func isAllowedBlackHoleHost(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "yl.zj-ai.cn" {
		return strings.HasPrefix(u.Path, "/linzhuo/runtime/")
	}
	return host == "existential.audio" || strings.HasSuffix(host, ".existential.audio")
}
