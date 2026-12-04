package viewer

import (
	"errors"
	"net/http"
	"time"

	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

const (
	inviteHeader    = "X-LanRemote-Invite"
	fileContentType = "application/octet-stream"
)

func uploadFile(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 || r.ContentLength > transfer.MaxFileBytes {
		signaling.Error(w, http.StatusRequestEntityTooLarge, "请选择不超过 512 MiB 的非空文件")
		return
	}
	name, session := r.Header.Get(transfer.NameHeader), r.Header.Get(transfer.SessionHeader)
	if _, err := transfer.ParseName(name); err != nil || session == "" || len(session) > 128 || r.Header.Get("Content-Type") != fileContentType {
		signaling.Error(w, http.StatusBadRequest, "文件名或远控会话无效")
		return
	}
	invite, err := pairing.Parse(r.Header.Get(inviteHeader))
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	deadline := time.Now().Add(transfer.Timeout)
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(deadline) != nil || controller.SetWriteDeadline(deadline) != nil {
		signaling.Error(w, http.StatusServiceUnavailable, "无法建立文件传输，请重新连接")
		return
	}
	body := http.MaxBytesReader(w, r.Body, transfer.MaxFileBytes)
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://"+invite.Address.String()+transfer.UploadPath, body)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, "被控端地址无效")
		return
	}
	request.ContentLength = r.ContentLength
	request.Header.Set("Authorization", "Bearer "+invite.Token)
	request.Header.Set("Content-Type", fileContentType)
	request.Header.Set(transfer.SessionHeader, session)
	request.Header.Set(transfer.NameHeader, name)
	response, err := peerClient(invite, transfer.Timeout).Do(request)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			signaling.Error(w, http.StatusBadGateway, pairing.ErrFingerprint.Error())
			return
		}
		signaling.Error(w, http.StatusBadGateway, "文件传输中断，请保持远控连接后重试")
		return
	}
	writePeerResponse(w, response)
}
