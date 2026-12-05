package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/pion/webrtc/v4"
)

const clipboardMessageLimit = 60 << 10

type clipboardDevice interface {
	ClipboardAvailable() bool
	ClipboardPaste(ctx context.Context, text string) error
	ClipboardCopy(ctx context.Context) (string, error)
	ClipboardRead(ctx context.Context) (string, error)
}

type fileClipboardDevice interface {
	ClipboardPasteFiles(ctx context.Context, paths []string) error
	ClipboardCopyAny(ctx context.Context) (string, []string, error)
	ClipboardReadFiles(ctx context.Context) ([]string, error)
}

type clipboardResult struct {
	Type  string              `json:"type"`
	ID    string              `json:"id"`
	Text  *string             `json:"text,omitempty"`
	Files []clipboardFileMeta `json:"files,omitempty"`
	Error string              `json:"error,omitempty"`
}

// Pion runs the reliable control channel's callbacks in message order. Keep
// clipboard operations synchronous so subsequent clicks and typing cannot pass them.
func (s *session) handleClipboard(channel *webrtc.DataChannel, device clipboardDevice, header controlMessage, raw []byte) bool {
	switch header.Type {
	case "clipboard-paste", "clipboard-paste-files", "clipboard-copy", "clipboard-read":
	default:
		return false
	}
	if !validClipboardID(header.ID) || s.ctx.Err() != nil {
		return true
	}
	result := clipboardResult{Type: "clipboard-result", ID: header.ID}
	if len(raw) > clipboardMessageLimit {
		result.Error = "文本过长，剪贴板消息最多支持 60 KiB。"
	} else if device == nil || !device.ClipboardAvailable() {
		result.Error = "被控设备不支持剪贴板。"
	} else {
		s.runClipboard(device, header.Type, raw, &result)
	}
	if s.ctx.Err() == nil {
		payload := encodeClipboardResult(result)
		if len(payload) > clipboardMessageLimit {
			result.Text, result.Error = nil, "文本过长，剪贴板消息最多支持 60 KiB。"
			payload = encodeClipboardResult(result)
		}
		_ = channel.SendText(payload)
	}
	return true
}

func encodeClipboardResult(result clipboardResult) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(result)
	return buffer.String()
}

func (s *session) runClipboard(device clipboardDevice, action string, raw []byte, result *clipboardResult) {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	var err error
	var text string
	var files []string
	fileDev, hasFiles := device.(fileClipboardDevice)
	allowFiles := hasFiles && s.host != nil && s.host.options.approvals

	switch action {
	case "clipboard-paste":
		var request struct {
			Text *string `json:"text"`
		}
		if json.Unmarshal(raw, &request) != nil || request.Text == nil {
			result.Error = "请选择要粘贴的文本。"
			return
		}
		err = device.ClipboardPaste(ctx, *request.Text)
	case "clipboard-paste-files":
		if !allowFiles {
			result.Error = "被控设备不支持剪贴板粘贴文件。"
			return
		}
		var request struct {
			Files []string `json:"files"`
		}
		if json.Unmarshal(raw, &request) != nil || len(request.Files) == 0 {
			result.Error = "没有可粘贴的文件。"
			return
		}
		paths, resolveErr := s.clipFiles.resolvePasted(request.Files)
		if resolveErr != nil {
			result.Error = resolveErr.Error()
			return
		}
		err = fileDev.ClipboardPasteFiles(ctx, paths)
	case "clipboard-copy":
		if allowFiles {
			text, files, err = fileDev.ClipboardCopyAny(ctx)
		} else {
			text, err = device.ClipboardCopy(ctx)
		}
	case "clipboard-read":
		if allowFiles {
			files, err = fileDev.ClipboardReadFiles(ctx)
			if err == nil && len(files) == 0 {
				text, err = device.ClipboardRead(ctx)
			}
		} else {
			text, err = device.ClipboardRead(ctx)
		}
	}
	if err != nil {
		if s.host != nil && s.host.logger != nil {
			s.host.logger.Printf("[clipboard] 远端 %s 失败: %v", action, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Error = "等待剪贴板操作超时，请重试。"
		} else if errors.Is(err, context.Canceled) {
			result.Error = "剪贴板操作已取消。"
		} else {
			result.Error = err.Error()
		}
		return
	}
	if len(files) > 0 {
		metas, regErr := s.clipFiles.registerCopied(files)
		if regErr != nil {
			result.Error = regErr.Error()
			return
		}
		result.Files = metas
		return
	}
	if action != "clipboard-paste" && action != "clipboard-paste-files" {
		result.Text = &text
	}
}

func validClipboardID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, character := range id {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '-' || character == '_' || character == '.') {
			return false
		}
	}
	return true
}
