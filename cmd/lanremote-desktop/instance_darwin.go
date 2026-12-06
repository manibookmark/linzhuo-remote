//go:build darwin

package main

import (
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var errAlreadyRunning = errors.New("already running")

type macInstanceGuard struct {
	lockFile *os.File
	sockPath string
	listener net.Listener
}

func acquireMacInstance(cacheDir string) (*macInstanceGuard, error) {
	dir := filepath.Join(cacheDir, "Linzhuo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, "linzhuo.lock")
	sockPath := filepath.Join(dir, "linzhuo.sock")

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		log.Printf("单实例锁打开失败: %v", err)
		return &macInstanceGuard{}, nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		// Another instance is already running; signal it to restore its window.
		if conn, dialErr := net.DialTimeout("unix", sockPath, 1500*time.Millisecond); dialErr == nil {
			_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
			_, _ = conn.Write([]byte("activate\n"))
			var ack [16]byte
			_, _ = conn.Read(ack[:])
			_ = conn.Close()
			return nil, errAlreadyRunning
		}
		return nil, errAlreadyRunning
	}

	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Printf("单实例激活通道创建失败: %v", err)
	}
	return &macInstanceGuard{lockFile: f, sockPath: sockPath, listener: ln}, nil
}

func (g *macInstanceGuard) watch(stop <-chan struct{}, restore, quit func()) {
	if g == nil || g.listener == nil {
		return
	}
	go func() {
		<-stop
		_ = g.listener.Close()
	}()
	go func() {
		for {
			conn, err := g.listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				raw, _ := io.ReadAll(io.LimitReader(c, 64))
				cmd := strings.TrimSpace(string(raw))
				switch cmd {
				case "quit":
					_, _ = c.Write([]byte("ok\n"))
					quit()
				default:
					restore()
					_, _ = c.Write([]byte("ok\n"))
				}
			}(conn)
		}
	}()
}

func (g *macInstanceGuard) release() {
	if g == nil {
		return
	}
	if g.listener != nil {
		_ = g.listener.Close()
	}
	if g.sockPath != "" {
		_ = os.Remove(g.sockPath)
	}
	if g.lockFile != nil {
		_ = syscall.Flock(int(g.lockFile.Fd()), syscall.LOCK_UN)
		_ = g.lockFile.Close()
	}
}
