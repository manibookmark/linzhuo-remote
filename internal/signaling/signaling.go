package signaling

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/pion/webrtc/v4"
)

const MaxBody = 128 << 10

type Offer struct {
	Preset string                    `json:"preset"`
	Offer  webrtc.SessionDescription `json:"offer"`
}

type Answer struct {
	Session string                    `json:"session"`
	Answer  webrtc.SessionDescription `json:"answer"`
}

type Disconnect struct {
	Session string `json:"session"`
}

func ReadJSON(w http.ResponseWriter, r *http.Request, value any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("请求须使用 JSON 格式")
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return errors.New("请求内容无效")
	}
	return nil
}

func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, struct {
		Error string `json:"error"`
	}{Error: message})
}

func Server(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
}
