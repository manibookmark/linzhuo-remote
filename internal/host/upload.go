package host

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

func (h *host) upload(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	h.mu.Lock()
	session := h.active
	h.mu.Unlock()
	if session == nil || session.source != source || session.id != r.Header.Get(transfer.SessionHeader) || !tokenEqual(bearer(r), session.token) {
		signaling.Error(w, http.StatusUnauthorized, "请在当前远控会话中发送文件")
		return
	}
	select {
	case <-session.connected:
	default:
		signaling.Error(w, http.StatusConflict, "请等待远控连接建立后再发送文件")
		return
	}
	if r.ContentLength <= 0 {
		signaling.Error(w, http.StatusBadRequest, "请选择非空文件")
		return
	}
	if r.ContentLength > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "文件超过 512 MiB 上限")
		return
	}
	contentType, _, typeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typeErr != nil || contentType != "application/octet-stream" {
		signaling.Error(w, http.StatusUnsupportedMediaType, "文件传输请求格式无效")
		return
	}
	name, err := transfer.ParseName(r.Header.Get(transfer.NameHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !session.uploadMu.TryLock() {
		signaling.Error(w, http.StatusConflict, "当前已有文件正在传输")
		return
	}
	defer session.uploadMu.Unlock()
	if session.ctx.Err() != nil {
		signaling.Error(w, http.StatusConflict, "远控会话已断开，文件未保存")
		return
	}
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(transfer.Timeout)
	if controller.SetReadDeadline(deadline) != nil || controller.SetWriteDeadline(deadline) != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法启动文件传输")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(session.ctx, func() {
		defer close(interrupted)
		cancel()
		_ = controller.SetReadDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()

	downloads := h.options.downloads
	if downloads == "" {
		downloads, err = transfer.Downloads()
		if err != nil {
			signaling.Error(w, http.StatusInternalServerError, "无法打开被控设备的下载文件夹")
			return
		}
	}
	result, err := transfer.Receive(ctx, downloads, name, http.MaxBytesReader(w, r.Body, transfer.MaxFileBytes), r.ContentLength)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			signaling.Error(w, http.StatusConflict, "文件传输已取消，文件未保存")
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			signaling.Error(w, http.StatusBadRequest, "文件传输未完成，文件未保存")
		default:
			signaling.Error(w, http.StatusInternalServerError, "无法保存文件。请检查下载文件夹权限和剩余空间。")
		}
		return
	}
	signaling.JSON(w, http.StatusOK, result)
}
