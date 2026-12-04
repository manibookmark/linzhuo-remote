package host

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	FileInboxPath    = "/files/inbox"
	FileDownloadPath = "/files/download"
	sharedMediaType  = "application/octet-stream"
)

type sharedFileInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type sharedFile struct {
	info        sharedFileInfo
	file        *os.File
	stopCleanup func() bool
}

type fileShare struct {
	mu          sync.Mutex
	pending     *sharedFile
	staging     bool
	downloading bool
}

type sharedFileResponse struct {
	File *sharedFileInfo `json:"file,omitempty"`
}

// ShareFile stages only the bytes explicitly selected on the target desktop.
// Its route is guarded by the loopback desktop capability.
func (d *Desktop) ShareFile(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	var h *host
	if d.run != nil && d.run.ctx.Err() == nil {
		h = d.run.host
	}
	d.mu.Unlock()
	if h == nil {
		signaling.Error(w, http.StatusConflict, "请在远控连接建立后再分享文件")
		return
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if !requireShareConnection(w, s) {
		return
	}
	if r.ContentLength < 0 {
		signaling.Error(w, http.StatusLengthRequired, "无法确定所选文件的大小")
		return
	}
	if r.ContentLength > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件超过 512 MiB 上限")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != sharedMediaType {
		signaling.Error(w, http.StatusUnsupportedMediaType, "文件分享请求格式无效")
		return
	}
	name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.shared.beginStage() {
		signaling.Error(w, http.StatusConflict, "已有文件等待下载，请下载完成后再分享")
		return
	}
	defer s.shared.endStage()
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(transfer.Timeout)
	if controller.SetReadDeadline(deadline) != nil || controller.SetWriteDeadline(deadline) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件分享")
		return
	}
	defer interruptFileIO(s.ctx, controller.SetReadDeadline)()
	file, err := s.shared.stage(s.ctx, r.Context(), name, http.MaxBytesReader(w, r.Body, transfer.MaxFileBytes), r.ContentLength)
	if err != nil {
		switch {
		case s.ctx.Err() != nil || r.Context().Err() != nil:
			signaling.Error(w, http.StatusConflict, "远控会话或分享已取消")
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			signaling.Error(w, http.StatusBadRequest, "文件分享未完成，请重新选择")
		default:
			signaling.Error(w, http.StatusInternalServerError, "无法暂存文件，请检查磁盘空间后重试")
		}
		return
	}
	signaling.JSON(w, http.StatusOK, sharedFileResponse{File: &file})
}

func (h *host) fileInbox(w http.ResponseWriter, r *http.Request) {
	s := h.shareSession(w, r)
	if s != nil {
		signaling.JSON(w, http.StatusOK, sharedFileResponse{File: s.shared.info()})
	}
}

func (h *host) fileDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		signaling.Error(w, http.StatusMethodNotAllowed, "文件下载须使用 GET")
		return
	}
	s := h.shareSession(w, r)
	if s == nil {
		return
	}
	file := s.shared.beginDownload(r.URL.Query().Get("id"))
	if file == nil {
		signaling.Error(w, http.StatusNotFound, "共享文件已下载、失效或正在传输")
		return
	}
	sent := false
	defer func() { s.shared.endDownload(file, sent) }()
	controller := http.NewResponseController(w)
	if controller.SetWriteDeadline(time.Now().Add(transfer.Timeout)) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法启动文件下载")
		return
	}
	defer interruptFileIO(s.ctx, controller.SetWriteDeadline)()
	if !requireShareConnection(w, s) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", sharedMediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(file.info.Size, 10))
	w.Header().Set(transfer.NameHeader, url.PathEscape(file.info.Name))
	w.WriteHeader(http.StatusOK)
	_, err := io.CopyN(w, io.NewSectionReader(file.file, 0, file.info.Size), file.info.Size)
	if err == nil {
		err = controller.Flush()
	}
	sent = err == nil && s.ctx.Err() == nil && r.Context().Err() == nil
}

func (h *host) shareSession(w http.ResponseWriter, r *http.Request) *session {
	source, ok := localRequester(w, r)
	if !ok {
		return nil
	}
	h.mu.Lock()
	s := h.active
	h.mu.Unlock()
	if s == nil || s.source != source || s.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), s.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中接收文件")
		return nil
	}
	if !requireShareConnection(w, s) {
		return nil
	}
	return s
}

func requireShareConnection(w http.ResponseWriter, s *session) bool {
	if s != nil && s.ctx.Err() == nil {
		select {
		case <-s.connected:
			return true
		default:
		}
	}
	signaling.Error(w, http.StatusConflict, "请在远控连接建立后再传输文件")
	return false
}

func interruptFileIO(ctx context.Context, setDeadline func(time.Time) error) func() {
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = setDeadline(time.Now())
	})
	return func() {
		if !stop() {
			<-interrupted
		}
	}
}

func (s *fileShare) beginStage() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending != nil || s.staging {
		return false
	}
	s.staging = true
	return true
}

func (s *fileShare) endStage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staging = false
}

func (s *fileShare) stage(session, request context.Context, name string, body io.Reader, size int64) (sharedFileInfo, error) {
	if err := errors.Join(session.Err(), request.Err()); err != nil {
		return sharedFileInfo{}, err
	}
	file, err := os.CreateTemp("", "lanremote-share-*.part")
	if err != nil {
		return sharedFileInfo{}, err
	}
	entry := &sharedFile{info: sharedFileInfo{ID: rand.Text(), Name: name, Size: size}, file: file}
	keep := false
	defer func() {
		if !keep {
			entry.remove()
		}
	}()
	if _, err := io.CopyN(file, body, size); err != nil {
		return sharedFileInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(session.Err(), request.Err()); err != nil {
		return sharedFileInfo{}, err
	}
	s.pending = entry
	entry.stopCleanup = context.AfterFunc(session, func() { s.endDownload(entry, true) })
	keep = true
	return entry.info, nil
}

func (s *fileShare) info() *sharedFileInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil || s.downloading {
		return nil
	}
	info := s.pending.info
	return &info
}

func (s *fileShare) beginDownload(id string) *sharedFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil || s.pending.info.ID != id || s.downloading {
		return nil
	}
	s.downloading = true
	return s.pending
}

func (s *fileShare) endDownload(file *sharedFile, remove bool) {
	s.mu.Lock()
	if s.pending != file {
		s.mu.Unlock()
		return
	}
	s.downloading = false
	if remove {
		s.pending = nil
	}
	s.mu.Unlock()
	if remove {
		file.stopCleanup()
		file.remove()
	}
}

func (f *sharedFile) remove() {
	_ = f.file.Close()
	_ = os.Remove(f.file.Name())
}
