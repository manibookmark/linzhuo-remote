package host

import (
	"crypto/rand"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/diag"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	ClipboardUploadPath   = "/files/clipboard/upload"
	ClipboardDownloadPath = "/files/clipboard/download"
	maxClipboardFileCount = 20
)

type clipboardFileMeta struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type copiedClipboardFile struct {
	meta clipboardFileMeta
	path string
}

type clipboardFileStore struct {
	mu     sync.Mutex
	pasted map[string]string
	copied map[string]copiedClipboardFile
}

func (s *clipboardFileStore) addPasted(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pasted == nil {
		s.pasted = make(map[string]string)
	}
	id := rand.Text()
	s.pasted[id] = path
	return id
}

func (s *clipboardFileStore) resolvePasted(ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > maxClipboardFileCount {
		return nil, errors.New("粘贴的文件数量无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		p, ok := s.pasted[id]
		if !ok {
			return nil, errors.New("待粘贴的文件已失效，请重新粘贴")
		}
		paths = append(paths, p)
	}
	return paths, nil
}

func (s *clipboardFileStore) registerCopied(paths []string) ([]clipboardFileMeta, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > maxClipboardFileCount {
		return nil, errors.New("一次最多跨设备复制 20 个文件")
	}
	metas := make([]clipboardFileMeta, 0, len(paths))
	entries := make(map[string]copiedClipboardFile, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > transfer.MaxFileBytes {
			return nil, errors.New("单个文件超过 512 MiB 上限，无法通过剪贴板复制")
		}
		id := rand.Text()
		meta := clipboardFileMeta{
			ID:   id,
			Name: filepath.Base(p),
			Size: info.Size(),
		}
		metas = append(metas, meta)
		entries[id] = copiedClipboardFile{meta: meta, path: p}
	}
	if len(metas) == 0 {
		return nil, errors.New("未找到可复制的普通文件")
	}
	s.mu.Lock()
	s.copied = entries
	s.mu.Unlock()
	return metas, nil
}

func (s *clipboardFileStore) getCopied(id string) (copiedClipboardFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.copied[id]
	return entry, ok
}

func clipboardPasteDir() (string, os.FileMode, error) {
	if capture.IsRunningAsSystem() {
		if svcDir := diag.ServiceDataDir(); svcDir != "" {
			dir := filepath.Join(svcDir, "ClipboardPaste", rand.Text())
			if err := os.MkdirAll(dir, 0o755); err == nil {
				return dir, 0o644, nil
			}
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", 0, err
	}
	dir := filepath.Join(cache, "Linzhuo", "ClipboardPaste", rand.Text())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	return dir, 0o600, nil
}

// CleanupClipboardCache removes old temporary clipboard paste/pull files on startup.
func CleanupClipboardCache() {
	if svcDir := diag.ServiceDataDir(); svcDir != "" && capture.IsRunningAsSystem() {
		_ = os.RemoveAll(filepath.Join(svcDir, "ClipboardPaste"))
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return
	}
	for _, sub := range []string{"ClipboardPaste", "ClipboardPull"} {
		_ = os.RemoveAll(filepath.Join(cache, "Linzhuo", sub))
	}
}

func (h *host) clipboardUpload(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || s.source != source || s.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), s.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中粘贴文件")
		return
	}
	select {
	case <-s.connected:
	default:
		signaling.Error(w, http.StatusConflict, "请等待远控连接建立后再粘贴文件")
		return
	}
	if r.ContentLength < 0 || r.ContentLength > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "单个文件超过 512 MiB 上限")
		return
	}
	contentType, _, typeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typeErr != nil || contentType != sharedMediaType {
		signaling.Error(w, http.StatusUnsupportedMediaType, "剪贴板文件传输请求格式无效")
		return
	}
	name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(transfer.Timeout)
	if controller.SetReadDeadline(deadline) != nil || controller.SetWriteDeadline(deadline) != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法启动剪贴板文件传输")
		return
	}
	defer interruptFileIO(s.ctx, controller.SetReadDeadline)()

	dir, fileMode, err := clipboardPasteDir()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法创建剪贴板文件暂存目录")
		return
	}
	target := filepath.Join(dir, name)
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法保存剪贴板文件")
		return
	}
	written, copyErr := io.CopyN(file, http.MaxBytesReader(w, r.Body, transfer.MaxFileBytes), r.ContentLength)
	if copyErr == nil {
		copyErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil || written != r.ContentLength {
		_ = os.RemoveAll(dir)
		signaling.Error(w, http.StatusBadRequest, "剪贴板文件传输未完成")
		return
	}
	id := s.clipFiles.addPasted(target)
	signaling.JSON(w, http.StatusOK, clipboardFileMeta{
		ID:   id,
		Name: name,
		Size: written,
	})
}

func (h *host) clipboardDownload(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || s.source != source || s.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), s.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中复制文件")
		return
	}
	id := r.URL.Query().Get("id")
	entry, found := s.clipFiles.getCopied(id)
	if !found {
		signaling.Error(w, http.StatusNotFound, "剪贴板文件已过期，请重新复制")
		return
	}
	file, err := os.Open(entry.path)
	if err != nil {
		signaling.Error(w, http.StatusNotFound, "无法读取被控端剪贴板文件")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusBadRequest, "文件状态已变化或超过 512 MiB 上限")
		return
	}
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(transfer.Timeout)
	if controller.SetWriteDeadline(deadline) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法发送剪贴板文件")
		return
	}
	defer interruptFileIO(s.ctx, controller.SetWriteDeadline)()

	w.Header().Set("Content-Type", sharedMediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, file, info.Size())
}
