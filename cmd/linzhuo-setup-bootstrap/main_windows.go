//go:build windows && linzhuo_bootstrap

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

//go:embed payload/setup-inner.exe
var embeddedSetup []byte

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	exePath, _ := os.Executable()
	inSystemProfile := strings.Contains(strings.ToLower(exePath), `\system32\`) ||
		strings.Contains(strings.ToLower(os.TempDir()), `\system32\`)

	isSilent := false
	isAllUsers := false
	hasNoRedir := false
	for _, a := range args {
		up := strings.ToUpper(a)
		if up == "/SILENT" || up == "/VERYSILENT" {
			isSilent = true
		}
		if up == "/ALLUSERS" {
			isAllUsers = true
		}
		if up == "/NOREDIRECTIONGUARD" {
			hasNoRedir = true
		}
	}

	// Pick a staging temp directory strictly OUTSIDE C:\Windows\System32 so
	// 32-bit Inno Setup (SetupLdr / setup.tmp) is never broken by WOW64
	// System32 -> SysWOW64 filesystem redirection under LocalSystem.
	tempDir := os.TempDir()
	if inSystemProfile || isAllUsers {
		progData := strings.TrimSpace(os.Getenv("ProgramData"))
		if progData == "" {
			progData = `C:\ProgramData`
		}
		candidate := filepath.Join(progData, "Linzhuo", "Temp")
		if err := os.MkdirAll(candidate, 0o755); err == nil {
			tempDir = candidate
		} else {
			sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
			if sysRoot == "" {
				sysRoot = `C:\Windows`
			}
			fallback := filepath.Join(sysRoot, "Temp")
			_ = os.MkdirAll(fallback, 0o755)
			tempDir = fallback
		}
	} else {
		_ = os.MkdirAll(tempDir, 0o700)
	}

	innerPath := filepath.Join(tempDir, fmt.Sprintf("Linzhuo-setup-inner-%d.exe", os.Getpid()))
	if err := os.WriteFile(innerPath, embeddedSetup, 0o700); err != nil {
		return 1
	}
	defer os.Remove(innerPath)

	childArgs := append([]string(nil), args...)
	if (inSystemProfile || isAllUsers) && !hasNoRedir {
		childArgs = append(childArgs, "/NOREDIRECTIONGUARD")
	}

	cmd := exec.Command(innerPath, childArgs...)
	cmd.Dir = tempDir
	if inSystemProfile || isAllUsers {
		cmd.Env = replaceEnvVars(os.Environ(), map[string]string{
			"TEMP": tempDir,
			"TMP":  tempDir,
		})
	}
	if isSilent {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}

func replaceEnvVars(env []string, overrides map[string]string) []string {
	out := make([]string, 0, len(env)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			up := strings.ToUpper(k)
			if v, exists := overrides[up]; exists {
				out = append(out, up+"="+v)
				seen[up] = true
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		if !seen[k] {
			out = append(out, k+"="+v)
		}
	}
	return out
}
