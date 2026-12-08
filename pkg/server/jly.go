package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"tgdown/pkg/config"
	"tgdown/pkg/downloader"
	"tgdown/pkg/i18n"
	"tgdown/pkg/jly"
	"tgdown/pkg/logbus"
	"tgdown/pkg/storage"
)

// maxJlyText es el límite de Telegram para un mensaje de texto.
const maxJlyText = 4096

// jlyRequestTimeout acota cada llamada a Telegram hecha desde un handler.
const jlyRequestTimeout = 30 * time.Second

// initJly crea el servicio de @JLySearch_bot y lo engancha a los updates de
// Telegram y al broadcast del panel.
func (s *Server) initJly() {
	s.jly = jly.NewService(jly.ClientTransport{CM: s.clientMgr}, s.enqueueJlyFile)
	s.jly.OnChange(s.triggerBroadcast)
	if s.clientMgr != nil {
		s.clientMgr.AddMessageObserver(s.jly.Observe)
		s.clientMgr.AddDeleteObserver(s.jly.ObserveDelete)
	}
}

func (s *Server) registerJlyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/jly/state", s.handleJlyState)
	mux.HandleFunc("/api/jly/refresh", s.handleJlyRefresh)
	mux.HandleFunc("/api/jly/send", s.handleJlySend)
	mux.HandleFunc("/api/jly/op", s.handleJlyOp)
	mux.HandleFunc("/api/jly/click", s.handleJlyClick)
	mux.HandleFunc("/api/jly/download", s.handleJlyDownload)
}

// enqueueJlyFile pone en la cola el archivo que mandó el bot. El motor ya sabe
// bajar de chats privados por ChatID+MessageID, así que no hace falta nada
// especial: es una descarga más con su reanudación y sus bloques en paralelo.
func (s *Server) enqueueJlyFile(botID int64, msg *tg.Message) (string, error) {
	info := downloader.ExtractMediaInfo(msg)
	if info == nil {
		return "", errors.New("message has no downloadable media")
	}
	now := float64(time.Now().UnixNano()) / 1e9
	item := storage.DownloadItem{
		ID:               fmt.Sprintf("jly:%d:%d", botID, msg.ID),
		JobID:            "jly",
		MessageID:        int64(msg.ID),
		ChatID:           botID,
		FileName:         info.FileName,
		OriginalFileName: info.OriginalFileName,
		CaptionFileName:  info.CaptionFileName,
		Status:           "queued",
		Kind:             string(info.Kind),
		TotalBytes:       info.FileSize,
		TotalStr:         config.FormatBytes(float64(info.FileSize)),
		Source:           "jly",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	id := s.downloader.QueueItem(item)
	if id == "" {
		return "", ErrQueueFull
	}
	logbus.Info(logbus.CatDownloads, i18n.T("jly.queued", info.FileName), "")
	s.triggerBroadcast()
	return id, nil
}

func jlyErrorMessage(err error) string {
	switch {
	case errors.Is(err, jly.ErrBadIndex):
		return i18n.T("jly.badIndex")
	case errors.Is(err, jly.ErrBadRange):
		return i18n.T("jly.badRange")
	case errors.Is(err, jly.ErrBadFolderName):
		return i18n.T("jly.badFolderName")
	case errors.Is(err, jly.ErrBadName):
		return i18n.T("jly.badName")
	case errors.Is(err, jly.ErrBadPassword):
		return i18n.T("jly.badPassword")
	case errors.Is(err, jly.ErrBadSize):
		return i18n.T("jly.badSize")
	case errors.Is(err, jly.ErrUnknownOp):
		return i18n.T("jly.unknownOp")
	}
	return err.Error()
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string, s *Server) bool {
	if r.Method != method {
		s.errorResponse(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

func (s *Server) jlyCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), jlyRequestTimeout)
}

// handleJlyState devuelve el chat y el último listado. La primera vez (bot sin
// resolver todavía) carga el historial antes de responder.
func (s *Server) handleJlyState(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet, s) {
		return
	}
	if !s.jly.State().Ready {
		ctx, cancel := s.jlyCtx(r)
		_ = s.jly.Refresh(ctx)
		cancel()
	}
	s.jsonResponse(w, http.StatusOK, s.jly.State())
}

func (s *Server) handleJlyRefresh(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, s) {
		return
	}
	ctx, cancel := s.jlyCtx(r)
	defer cancel()
	if err := s.jly.Refresh(ctx); err != nil {
		s.errorResponse(w, http.StatusBadGateway, err.Error())
		return
	}
	s.jsonResponse(w, http.StatusOK, s.jly.State())
}

func (s *Server) handleJlySend(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, s) {
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		s.errorResponse(w, http.StatusBadRequest, err.Error())
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		s.errorResponse(w, http.StatusBadRequest, i18n.T("jly.emptyText"))
		return
	}
	if utf8.RuneCountInString(text) > maxJlyText {
		s.errorResponse(w, http.StatusBadRequest, i18n.T("jly.textTooLong"))
		return
	}
	ctx, cancel := s.jlyCtx(r)
	defer cancel()
	if err := s.jly.Send(ctx, text); err != nil {
		s.errorResponse(w, http.StatusBadGateway, err.Error())
		return
	}
	logbus.Debug(logbus.CatTelegram, i18n.T("jly.sent", firstLine(text)), "")
	s.jsonResponse(w, http.StatusOK, s.jly.State())
}

func (s *Server) handleJlyOp(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, s) {
		return
	}
	var op jly.Op
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&op); err != nil {
		s.errorResponse(w, http.StatusBadRequest, err.Error())
		return
	}
	cmd, err := op.Build()
	if err != nil {
		s.errorResponse(w, http.StatusBadRequest, jlyErrorMessage(err))
		return
	}
	ctx, cancel := s.jlyCtx(r)
	defer cancel()
	if err := s.jly.Run(ctx, op); err != nil {
		s.errorResponse(w, http.StatusBadGateway, jlyErrorMessage(err))
		return
	}
	logbus.Debug(logbus.CatTelegram, i18n.T("jly.sent", cmd), "")
	s.jsonResponse(w, http.StatusOK, s.jly.State())
}

func (s *Server) handleJlyClick(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, s) {
		return
	}
	var body struct {
		MessageID int    `json:"message_id"`
		Data      []byte `json:"data"` // base64 en JSON
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil || body.MessageID <= 0 || len(body.Data) == 0 {
		s.errorResponse(w, http.StatusBadRequest, "message_id and data are required")
		return
	}
	ctx, cancel := s.jlyCtx(r)
	defer cancel()
	answer, err := s.jly.Click(ctx, body.MessageID, body.Data)
	if err != nil {
		s.errorResponse(w, http.StatusBadGateway, err.Error())
		return
	}
	s.jsonResponse(w, http.StatusOK, map[string]any{"answer": answer})
}

func (s *Server) handleJlyDownload(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost, s) {
		return
	}
	var body struct {
		MessageID int `json:"message_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.MessageID <= 0 {
		s.errorResponse(w, http.StatusBadRequest, "message_id is required")
		return
	}
	id, err := s.jly.Download(body.MessageID)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrQueueFull) {
			status = http.StatusTooManyRequests
		}
		s.errorResponse(w, status, err.Error())
		return
	}
	s.jsonResponse(w, http.StatusOK, map[string]any{"id": id})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if utf8.RuneCountInString(s) > 80 {
		s = string([]rune(s)[:80]) + "…"
	}
	return s
}
