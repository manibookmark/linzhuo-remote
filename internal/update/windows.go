//go:build windows

package update

import (
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	stagePrefix         = ".linzhuo-update-"
	defaultInstallerExe = "Linzhuo-setup.exe"
	manifestName        = "manifest.json"
)

var silentInstallerArgs = []string{
	"/SILENT",
	"/SUPPRESSMSGBOXES",
	"/NORESTART",
	"/CLOSEAPPLICATIONS",
	"/RESTARTAPPLICATIONS",
	"/SP-",
}

// Stage is a signed and hash-verified Windows installer stored in the user's local cache directory.
type Stage struct {
	dir     string
	exeName string
	client  *Client
}

func updatesRoot() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("无法定位本机更新缓存目录：%w", err)
	}
	// Under Windows LocalSystem, UserCacheDir points inside C:\Windows\system32\config\systemprofile,
	// which breaks 32-bit child processes via WOW64 System32 -> SysWOW64 redirection.
	// Stage under ProgramData\Linzhuo\Updates instead.
	if strings.Contains(strings.ToLower(cache), `\system32\`) {
		progData := strings.TrimSpace(os.Getenv("ProgramData"))
		if progData == "" {
			progData = `C:\ProgramData`
		}
		root := filepath.Join(progData, "Linzhuo", "Updates")
		if err := os.MkdirAll(root, 0755); err == nil {
			return root, nil
		}
	}
	root := filepath.Join(cache, "Linzhuo", "Updates")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", fmt.Errorf("无法创建更新缓存目录：%w", err)
	}
	return root, nil
}

func safeInstallerName(release *Release) string {
	name := strings.TrimSpace(release.AssetName())
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:*?"<>|`) || !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return defaultInstallerExe
	}
	return name
}

// Stage downloads, verifies, and stores the signed installer on disk.
func (c *Client) Stage(ctx context.Context, release *Release, progress func(DownloadProgress)) (*Stage, error) {
	root, err := updatesRoot()
	if err != nil {
		return nil, err
	}
	if c.win7Arch != "" {
		root = filepath.Join(root, "Windows7-"+c.win7Arch)
		if err := os.MkdirAll(root, 0700); err != nil {
			return nil, err
		}
	}
	return c.stageIn(ctx, root, release, progress)
}

// A running installer still needs its stage after the viewer has exited.
func (c *Client) CleanupWindows7Stages() {
	root, err := updatesRoot()
	if err != nil || c.win7Arch == "" {
		return
	}
	root = filepath.Join(root, "Windows7-"+c.win7Arch)
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), stagePrefix) {
			info, err := entry.Info()
			if err == nil && time.Since(info.ModTime()) > 48*time.Hour {
				_ = os.RemoveAll(filepath.Join(root, entry.Name()))
			}
		}
	}
}

func (c *Client) stageIn(ctx context.Context, root string, release *Release, progress func(DownloadProgress)) (*Stage, error) {
	if release == nil {
		return nil, errors.New("没有可下载的签名更新")
	}
	directory, err := os.MkdirTemp(root, stagePrefix)
	if err != nil {
		return nil, fmt.Errorf("无法创建更新暂存目录：%w", err)
	}
	stage := &Stage{
		dir:     directory,
		exeName: safeInstallerName(release),
		client:  c,
	}
	if err := c.fillStage(ctx, stage, release, progress); err != nil {
		_ = stage.Close()
		return nil, err
	}
	return stage, nil
}

func (c *Client) fillStage(ctx context.Context, stage *Stage, release *Release, progress func(DownloadProgress)) error {
	file, err := os.OpenFile(stage.Path(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	if err := writeSynced(file, func(w io.Writer) error { return c.download(ctx, release, w, progress) }); err != nil {
		return err
	}
	if err := checkWindowsExecutable(stage.Path()); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stage.dir, manifestName), release.envelope, 0600)
}

// Path returns the full path to the staged installer executable.
func (s *Stage) Path() string {
	return filepath.Join(s.dir, s.exeName)
}

// Start re-verifies the staged installer and launches it in silent upgrade mode.
func (s *Stage) Start() error {
	if s.client != nil && s.client.win7Arch != "" {
		args := append([]string{"/WIN7UPDATE"}, silentInstallerArgs...)
		return s.startWithArgs(args...)
	}
	return s.startWithArgs(silentInstallerArgs...)
}

func (s *Stage) startWithArgs(args ...string) error {
	release, err := s.verify()
	if err != nil {
		return err
	}
	client := s.client
	if client == nil {
		client, err = NewClient()
		if err != nil {
			return err
		}
	}
	if !release.version.newerThan(client.current) {
		return errors.New("无法安装相同或更早版本的邻桌")
	}
	installerFile, err := lockExecutable(s.Path())
	if err != nil {
		return err
	}
	defer installerFile.Close()
	if err := release.copyAndVerify(io.Discard, installerFile, nil); err != nil {
		return err
	}
	cmd := exec.Command(s.Path(), args...)
	cmd.Dir = s.dir
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动安装程序：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

// Reveal opens Windows Explorer with the staged installer selected so the user can run it manually.
func (s *Stage) Reveal() error {
	if err := regularFile(s.Path()); err != nil {
		return errors.New("未找到已下载的安装包，请重新下载")
	}
	cmd := exec.Command("explorer.exe", "/select,"+s.Path())
	return cmd.Start()
}

// Close removes the staged installer and its temporary directory.
func (s *Stage) Close() error {
	var failure error
	for _, name := range []string{s.exeName, manifestName} {
		if name == "" {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failure = errors.Join(failure, err)
		}
	}
	if err := os.Remove(s.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		failure = errors.Join(failure, err)
	}
	return failure
}

// CleanupOldStages removes leftover staged installers from previous update runs.
func CleanupOldStages() {
	root, err := updatesRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), stagePrefix) {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

func (s *Stage) verify() (*Release, error) {
	resolved, err := filepath.EvalSymlinks(s.dir)
	if err != nil || !strings.EqualFold(filepath.Clean(resolved), filepath.Clean(s.dir)) {
		return nil, errors.New("更新暂存目录不可访问")
	}
	if err := regularFile(s.Path()); err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(s.dir, manifestName)
	if err := regularFile(manifestPath); err != nil {
		return nil, err
	}
	file, err := os.Open(manifestPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	client := s.client
	if client == nil {
		client, err = NewClient()
		if err != nil {
			return nil, err
		}
	}
	return client.verify(data)
}

func lockExecutable(filename string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(filename)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		_ = windows.CloseHandle(handle)
		return nil, errors.New("更新程序路径不是普通文件")
	}
	return os.NewFile(uintptr(handle), filename), nil
}

func regularFile(filename string) error {
	info, err := os.Lstat(filename)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("更新路径不是普通文件")
	}
	return nil
}

func checkWindowsExecutable(filename string) error {
	file, err := pe.Open(filename)
	if err != nil {
		return fmt.Errorf("签名更新不是有效的 Windows 安装程序：%w", err)
	}
	defer file.Close()
	var machine uint16
	switch runtime.GOARCH {
	case "amd64":
		machine = pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		machine = pe.IMAGE_FILE_MACHINE_ARM64
	case "386":
		machine = pe.IMAGE_FILE_MACHINE_I386
	}
	// Inno Setup installers are 32-bit x86 stubs even when installing 64-bit applications.
	validArch := file.FileHeader.Machine == machine ||
		(runtime.GOARCH == "amd64" && file.FileHeader.Machine == pe.IMAGE_FILE_MACHINE_I386)
	if !validArch || file.FileHeader.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 ||
		file.FileHeader.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return errors.New("签名更新不适用于此 Windows 架构")
	}
	return nil
}

func writeSynced(file *os.File, write func(io.Writer) error) error {
	if err := write(file); err != nil {
		_ = file.Close()
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
