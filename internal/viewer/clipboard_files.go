package viewer

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"lanremote/internal/host"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
	"lanremote/internal/transfer"
)

type clipboardFileItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (d *desktopEndpoints) clipboardPasteFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite  string `json:"invite"`
		Session string `json:"session"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 {
		signaling.Error(w, http.StatusBadRequest, "远控会话信息无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	device, err := input.New()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法读取本机剪贴板")
		return
	}
	paths, err := device.ClipboardReadFiles(r.Context())
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(paths) == 0 {
		signaling.JSON(w, http.StatusOK, struct {
			Empty bool `json:"empty"`
		}{Empty: true})
		return
	}

	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(transfer.Timeout))

	client := peerClient(invite, transfer.Timeout)
	ids := make([]string, 0, len(paths))
	for _, path := range paths {
		id, uploadErr := uploadLocalClipboardFile(r, client, invite, req.Session, path)
		if uploadErr != nil {
			signaling.Error(w, http.StatusBadGateway, uploadErr.Error())
			return
		}
		ids = append(ids, id)
	}
	signaling.JSON(w, http.StatusOK, struct {
		Files []string `json:"files"`
		Count int      `json:"count"`
		Seq   uint64   `json:"seq"`
	}{Files: ids, Count: len(ids), Seq: device.ClipboardSeq()})
}

func uploadLocalClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("无法读取本机文件 %s", filepath.Base(path))
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("无法读取本机文件 %s", filepath.Base(path))
	}
	if info.Size() > transfer.MaxFileBytes {
		return "", fmt.Errorf("文件 %s 超过 512 MiB 上限", filepath.Base(path))
	}
	encodedName := url.PathEscape(filepath.Base(path))
	if _, err := transfer.ParseName(encodedName); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://"+invite.Address.String()+host.ClipboardUploadPath, file)
	if err != nil {
		return "", errors.New("被控端地址无效")
	}
	req.ContentLength = info.Size()
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set("Content-Type", fileContentType)
	req.Header.Set(transfer.SessionHeader, sessionID)
	req.Header.Set(transfer.NameHeader, encodedName)

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return "", pairing.ErrFingerprint
		}
		return "", errors.New("剪贴板文件传输中断，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
		if errBody.Error != "" {
			return "", errors.New(errBody.Error)
		}
		return "", errors.New("对方未能接收剪贴板文件")
	}
	var meta clipboardFileItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&meta); err != nil || meta.ID == "" {
		return "", errors.New("对方返回的文件响应无效")
	}
	return meta.ID, nil
}

func (d *desktopEndpoints) clipboardPullFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite      string              `json:"invite"`
		Session     string              `json:"session"`
		Files       []clipboardFileItem `json:"files"`
		ExpectedSeq uint64              `json:"expectedSeq,omitempty"`
	}
	if err := signaling.ReadJSON(w, r, &req); err != nil || req.Session == "" || len(req.Session) > 128 || len(req.Files) == 0 || len(req.Files) > 20 {
		signaling.Error(w, http.StatusBadRequest, "剪贴板文件请求无效")
		return
	}
	invite, err := pairing.Parse(req.Invite)
	if err != nil {
		signaling.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	device, err := input.New()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法访问本机剪贴板")
		return
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法定位本机缓存目录")
		return
	}
	batchDir := filepath.Join(cache, "Linzhuo", "ClipboardPull", rand.Text())
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		signaling.Error(w, http.StatusInternalServerError, "无法创建本机剪贴板缓存目录")
		return
	}

	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(transfer.Timeout))

	client := peerClient(invite, transfer.Timeout)
	localPaths := make([]string, 0, len(req.Files))
	for _, item := range req.Files {
		safeName, err := transfer.ParseName(url.PathEscape(filepath.Base(item.Name)))
		if err != nil {
			_ = os.RemoveAll(batchDir)
			signaling.Error(w, http.StatusBadRequest, "远端文件名无效")
			return
		}
		target := filepath.Join(batchDir, safeName)
		if err := downloadRemoteClipboardFile(r, client, invite, req.Session, item.ID, target); err != nil {
			_ = os.RemoveAll(batchDir)
			signaling.Error(w, http.StatusBadGateway, err.Error())
			return
		}
		localPaths = append(localPaths, target)
	}
	if req.ExpectedSeq != 0 && device.ClipboardSeq() != req.ExpectedSeq {
		_ = os.RemoveAll(batchDir)
		signaling.JSON(w, http.StatusOK, struct {
			Count   int    `json:"count"`
			Skipped bool   `json:"skipped"`
			Seq     uint64 `json:"seq"`
		}{Count: 0, Skipped: true, Seq: device.ClipboardSeq()})
		return
	}
	if err := device.ClipboardWriteFiles(r.Context(), localPaths); err != nil {
		_ = os.RemoveAll(batchDir)
		signaling.Error(w, http.StatusInternalServerError, "无法将文件写入本机剪贴板")
		return
	}
	signaling.JSON(w, http.StatusOK, struct {
		Count int    `json:"count"`
		Seq   uint64 `json:"seq"`
	}{Count: len(localPaths), Seq: device.ClipboardSeq()})
}

func downloadRemoteClipboardFile(r *http.Request, client *http.Client, invite pairing.Invite, sessionID, fileID, target string) error {
	endpoint := "https://" + invite.Address.String() + host.ClipboardDownloadPath + "?id=" + url.QueryEscape(fileID)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		return errors.New("被控端地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+invite.Token)
	req.Header.Set(transfer.SessionHeader, sessionID)

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, pairing.ErrFingerprint) {
			return pairing.ErrFingerprint
		}
		return errors.New("拉取远端剪贴板文件失败，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
		if errBody.Error != "" {
			return errors.New(errBody.Error)
		}
		return errors.New("无法下载远端剪贴板文件")
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("无法在本机保存剪贴板文件")
	}
	_, copyErr := io.Copy(out, io.LimitReader(resp.Body, transfer.MaxFileBytes+1))
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return errors.New("写入本机剪贴板文件失败")
	}
	return nil
}
