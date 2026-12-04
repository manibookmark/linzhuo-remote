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
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	ApplyArg       = "--linzhuo-apply-update"
	CleanupArg     = "--linzhuo-cleanup-update"
	stagePrefix    = ".linzhuo-update-"
	appExeName     = "Linzhuo.exe"
	updateExeName  = "linzhuo-update.exe"
	manifestName   = "manifest.json"
	replaceExeName = "replacement.exe"
)

// Stage is a signed and hash-verified update stored on the same drive as the app.
type Stage struct {
	dir    string
	target string
}

func (c *Client) Stage(ctx context.Context, release *Release, progress func(DownloadProgress)) (*Stage, error) {
	if release == nil {
		return nil, errors.New("没有可下载的签名更新")
	}
	target, err := currentInstall()
	if err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp(filepath.Dir(target), stagePrefix)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, errors.New("邻桌所在目录无法写入。请使用官网安装包，或将便携版移到可写目录后重试")
		}
		return nil, fmt.Errorf("无法在邻桌目录中暂存更新：%w", err)
	}
	stage := &Stage{dir: directory, target: target}
	if err := c.fillStage(ctx, stage, release, progress); err != nil {
		_ = stage.Close()
		return nil, err
	}
	return stage, nil
}

func (c *Client) fillStage(ctx context.Context, stage *Stage, release *Release, progress func(DownloadProgress)) error {
	file, err := os.OpenFile(stage.exe(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	if err := writeSynced(file, func(w io.Writer) error { return c.download(ctx, release, w, progress) }); err != nil {
		return err
	}
	if err := checkWindowsExecutable(stage.exe()); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stage.dir, manifestName), release.envelope, 0600)
}

func (s *Stage) exe() string { return filepath.Join(s.dir, updateExeName) }

// Start transfers the stage to a helper that waits on the current process handle.
func (s *Stage) Start() error {
	_, client, release, err := verifyStage(s.target, filepath.Base(s.dir))
	if err != nil {
		return err
	}
	if !release.version.newerThan(client.current) {
		return errors.New("无法安装相同或更早版本的邻桌")
	}
	helper, err := lockExecutable(s.exe())
	if err != nil {
		return err
	}
	defer helper.Close()
	// Check the actual file immediately before CreateProcess, and keep its write
	// and delete sharing disabled until the operating system has opened it.
	if err := release.copyAndVerify(io.Discard, helper, nil); err != nil {
		return err
	}
	var parent windows.Handle
	process := windows.CurrentProcess()
	if err := windows.DuplicateHandle(process, process, process, &parent,
		windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, true, 0); err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	cmd := exec.Command(s.exe(), ApplyArg, strconv.FormatUint(uint64(parent), 10))
	cmd.Dir = filepath.Dir(s.target)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:                 true,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(parent)},
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动签名更新程序：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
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

func (s *Stage) Close() error {
	var failure error
	for _, name := range []string{updateExeName, replaceExeName, manifestName} {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failure = errors.Join(failure, err)
		}
	}
	if err := os.Remove(s.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		failure = errors.Join(failure, err)
	}
	return failure
}

// ApplyWindows runs from the signed update executable after a user-requested restart.
func ApplyWindows(parentHandle string) error {
	value, err := strconv.ParseUint(parentHandle, 10, strconv.IntSize)
	if err != nil || value == 0 {
		return errors.New("无效的邻桌更新进程句柄")
	}
	parent := windows.Handle(value)
	defer windows.CloseHandle(parent)
	if pid, err := windows.GetProcessId(parent); err != nil || pid == uint32(os.Getpid()) {
		return errors.New("无法验证邻桌更新的父进程")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if filepath.Base(executable) != updateExeName {
		return errors.New("请从邻桌应用内重启安装更新")
	}
	dir := filepath.Dir(executable)
	target := filepath.Join(filepath.Dir(dir), appExeName)
	stage, client, release, err := verifyStage(target, filepath.Base(dir))
	if err != nil {
		return err
	}
	if release.version != client.current {
		return errors.New("签名清单的版本与更新程序不一致")
	}
	if err := waitForParent(parent, target); err != nil {
		return err
	}
	if err := stage.replace(release); err != nil {
		return err
	}
	// Hand off removal of the helper image, which Windows locks while it runs.
	cmd := exec.Command(target, CleanupArg, filepath.Base(dir))
	cmd.Dir = filepath.Dir(target)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("更新已安装，请重新打开 Linzhuo.exe：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func waitForParent(parent windows.Handle, target string) error {
	// The inherited handle identifies the exact old application instance. Do not
	// look up a PID after launch, as Windows can reuse process IDs.
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(parent, 0, &path[0], &size); err == nil {
		if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(path[:size])), target) {
			return errors.New("更新父进程与邻桌安装路径不一致")
		}
	}
	result, err := windows.WaitForSingleObject(parent, 60_000)
	if err != nil || result != windows.WAIT_OBJECT_0 {
		return errors.New("等待邻桌退出超时，请关闭应用后重试")
	}
	return nil
}

func (s *Stage) replace(release *Release) error {
	// Copy the running helper to a second verified file before the atomic move.
	input, err := os.Open(s.exe())
	if err != nil {
		return err
	}
	defer input.Close()
	replacement := filepath.Join(s.dir, replaceExeName)
	destination, err := os.OpenFile(replacement, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	defer os.Remove(replacement)
	if err := writeSynced(destination, func(w io.Writer) error { return release.copyAndVerify(w, input, nil) }); err != nil {
		return err
	}
	if err := regularFile(s.target); err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(replacement)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(s.target)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return fmt.Errorf("无法替换邻桌程序，旧版本仍可打开：%w", err)
	}
	return nil
}

// CleanupWindows removes the verified helper after it has started this version.
func CleanupWindows(ctx context.Context, directory string) {
	target, err := currentInstall()
	if err != nil {
		return
	}
	stage, client, release, err := verifyStage(target, directory)
	if err != nil || release.version != client.current {
		return
	}
	helper, err := os.Open(stage.exe())
	if err != nil {
		return
	}
	err = release.copyAndVerify(io.Discard, helper, nil)
	_ = helper.Close()
	if err != nil {
		return
	}
	for attempt := 0; attempt < 20; attempt++ {
		if err := os.Remove(stage.exe()); err == nil || errors.Is(err, os.ErrNotExist) {
			_ = stage.Close()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func verifyStage(target, directory string) (*Stage, *Client, *Release, error) {
	if filepath.Base(directory) != directory || !strings.HasPrefix(directory, stagePrefix) {
		return nil, nil, nil, errors.New("更新暂存目录无效")
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(directory, stagePrefix), 10, 64); err != nil {
		return nil, nil, nil, errors.New("更新暂存目录无效")
	}
	dir := filepath.Join(filepath.Dir(target), directory)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !strings.EqualFold(resolved, dir) {
		return nil, nil, nil, errors.New("更新暂存目录不可访问")
	}
	stage := &Stage{dir: dir, target: target}
	if err := regularFile(stage.exe()); err != nil {
		return nil, nil, nil, err
	}
	manifestPath := filepath.Join(dir, manifestName)
	if err := regularFile(manifestPath); err != nil {
		return nil, nil, nil, err
	}
	manifest, err := os.Open(manifestPath)
	if err != nil {
		return nil, nil, nil, err
	}
	defer manifest.Close()
	data, err := io.ReadAll(io.LimitReader(manifest, maxManifestBytes+1))
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := NewClient()
	if err != nil {
		return nil, nil, nil, err
	}
	release, err := client.verify(data)
	if err != nil {
		return nil, nil, nil, err
	}
	return stage, client, release, nil
}

func currentInstall() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Base(executable), appExeName) {
		return "", errors.New("请打开名称为 Linzhuo.exe 的邻桌程序后再更新")
	}
	return executable, regularFile(executable)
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
		return fmt.Errorf("签名更新不是有效的 Windows 程序：%w", err)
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
	if file.FileHeader.Machine != machine || file.FileHeader.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 ||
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
