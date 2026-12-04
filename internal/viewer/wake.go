package viewer

import (
	"errors"
	"net/http"

	"lanremote/internal/discovery"
	"lanremote/internal/host"
	"lanremote/internal/signaling"
)

func writeDesktopStatus(w http.ResponseWriter, status host.DesktopStatus) {
	signaling.JSON(w, http.StatusOK, struct {
		host.DesktopStatus
		Wake bool `json:"wake"`
	}{DesktopStatus: status, Wake: true})
}

func (d *desktopEndpoints) wake(w http.ResponseWriter, r *http.Request) {
	var request struct {
		MAC     string `json:"mac"`
		Address string `json:"address"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil {
		signaling.Error(w, http.StatusBadRequest, "唤醒请求内容无效")
		return
	}
	err := discovery.Wake(r.Context(), request.MAC, request.Address)
	if r.Context().Err() != nil {
		return
	}
	switch {
	case err == nil:
		signaling.JSON(w, http.StatusOK, struct {
			Sent bool `json:"sent"`
		}{Sent: true})
	case errors.Is(err, discovery.ErrWakeMAC):
		signaling.Error(w, http.StatusBadRequest, "请输入有效的设备 MAC 地址，例如 02:11:22:33:44:55")
	case errors.Is(err, discovery.ErrWakeAddress):
		signaling.Error(w, http.StatusBadRequest, "设备地址不在当前直连的局域网网段内")
	default:
		signaling.Error(w, http.StatusServiceUnavailable, "无法发送唤醒包，请检查本机的局域网连接")
	}
}
