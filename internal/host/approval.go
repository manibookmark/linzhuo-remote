package host

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/signaling"
)

const (
	approvalWait = 22 * time.Second
	grantWindow  = 15 * time.Second
)

type ApprovalRequest struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

type pendingApproval struct {
	info     ApprovalRequest
	source   netip.Addr
	deadline time.Time
	canceled <-chan struct{}
	result   chan approvalResult
}

type approvalResult struct {
	token    string
	occupied bool
}

type approvalGrant struct {
	requestID string
	token     string
	source    netip.Addr
	expires   time.Time
}

// validGrant is called with the host mutex held.
func (h *host) validGrant(source netip.Addr, token string) bool {
	return h.grant != nil && h.grant.source == source && time.Now().Before(h.grant.expires) && tokenEqual(token, h.grant.token)
}

func (h *host) pendingRequest() *ApprovalRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	if pending := h.pending; h.ctx.Err() == nil && pending != nil && pending.valid() {
		info := pending.info
		return &info
	}
	return nil
}

func (p *pendingApproval) valid() bool {
	select {
	case <-p.canceled:
		return false
	default:
		return time.Now().Before(p.deadline)
	}
}

func (h *host) approve(id string, allow bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.pending
	if h.ctx.Err() != nil || pending == nil || pending.info.ID != id || !pending.valid() {
		return errors.New("该连接请求已失效，请让主控设备重新发起请求")
	}
	var result approvalResult
	if allow {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return errors.New("无法生成配对授权，请重试")
		}
		result.token = base64.RawURLEncoding.EncodeToString(secret)
		h.grant = &approvalGrant{requestID: id, token: result.token, source: pending.source, expires: time.Now().Add(grantWindow)}
	}
	h.pending = nil
	pending.result <- result
	return nil
}

func (h *host) requestApproval(w http.ResponseWriter, r *http.Request) {
	source, ok := localRequester(w, r)
	if !ok {
		return
	}
	var request struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || !validComputerName(request.Name) {
		signaling.Error(w, http.StatusBadRequest, "请求中的设备名称无效")
		return
	}
	requestCtx := r.Context()
	pending := &pendingApproval{
		info:     ApprovalRequest{ID: rand.Text(), Name: request.Name, Address: source.String()},
		source:   source,
		deadline: time.Now().Add(approvalWait),
		canceled: requestCtx.Done(),
		result:   make(chan approvalResult, 1),
	}
	h.mu.Lock()
	if h.ctx.Err() != nil {
		h.mu.Unlock()
		signaling.Error(w, http.StatusServiceUnavailable, "对方设备已停止接受连接")
		return
	}
	if h.active != nil || (h.pending != nil && h.pending.valid()) || (h.grant != nil && time.Now().Before(h.grant.expires)) {
		h.mu.Unlock()
		signaling.Error(w, http.StatusConflict, "对方设备正在处理另一项连接，请稍后重试")
		return
	}
	h.pending = pending
	h.mu.Unlock()

	delivered := false
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.pending == pending {
			h.pending = nil
		}
		if !delivered && h.grant != nil && h.grant.requestID == pending.info.ID {
			h.grant = nil
		}
	}()
	timer := time.NewTimer(time.Until(pending.deadline))
	defer timer.Stop()
	select {
	case result := <-pending.result:
		if requestCtx.Err() != nil {
			return
		}
		if h.ctx.Err() != nil {
			signaling.Error(w, http.StatusServiceUnavailable, "对方设备已停止接受连接")
			return
		}
		if result.occupied {
			signaling.Error(w, http.StatusConflict, "对方设备已接入另一台主控设备")
			return
		}
		if result.token == "" {
			signaling.Error(w, http.StatusForbidden, "对方拒绝了连接请求")
			return
		}
		invite := h.invite
		invite.Token = result.token
		signaling.JSON(w, http.StatusOK, struct {
			Invite string `json:"invite"`
		}{Invite: invite.String()})
		delivered = true
	case <-requestCtx.Done():
	case <-h.ctx.Done():
		signaling.Error(w, http.StatusServiceUnavailable, "对方设备已停止接受连接")
	case <-timer.C:
		signaling.Error(w, http.StatusRequestTimeout, "对方未在规定时间内确认连接，请重试")
	}
}

func validComputerName(name string) bool {
	if name == "" || len(name) > 128 || strings.TrimSpace(name) != name || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return false
	}
	for _, character := range name {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return false
		}
	}
	return true
}
