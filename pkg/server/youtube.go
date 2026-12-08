package server

// Endpoints de YouTube. La lógica vive en pkg/youtube; aquí solo se traduce
// HTTP ⇄ servicio. Todas las rutas pasan por el mismo middleware de token que
// el resto de /api.
//
//	GET  /api/youtube/status   → ejecutables instalados (yt-dlp, ffmpeg, JS)
//	POST /api/youtube/install  → instala o actualiza yt-dlp
//	POST /api/youtube/probe    {url} → título, duración y calidades
//	POST /api/youtube/download {url, format_id, split, part_size_mb} → IDs encolados
//	GET  /api/youtube/log?id=…&lines=… → últimas líneas de yt-dlp de una descarga

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"tgdown/pkg/directdl"
	"tgdown/pkg/i18n"
	"tgdown/pkg/youtube"
)

// SetDirect conecta el servicio de descargas directas (enlaces http(s)).
func (s *Server) SetDirect(svc *directdl.Service) {
	s.mu.Lock()
	s.direct = svc
	s.mu.Unlock()
}

func (s *Server) directService() *directdl.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.direct
}

// SetYouTube conecta el servicio de YouTube. Sin él, las rutas responden 503.
func (s *Server) SetYouTube(svc *youtube.Service) {
	s.mu.Lock()
	s.youtube = svc
	s.mu.Unlock()
}

func (s *Server) youtubeService(w http.ResponseWriter) *youtube.Service {
	s.mu.RLock()
	svc := s.youtube
	s.mu.RUnlock()
	if svc == nil {
		s.errorResponse(w, http.StatusServiceUnavailable, i18n.T("youtube.errNotInstalled"))
	}
	return svc
}

func (s *Server) registerYouTubeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/youtube/status", s.handleYouTubeStatus)
	mux.HandleFunc("/api/youtube/install", s.handleYouTubeInstall)
	mux.HandleFunc("/api/youtube/probe", s.handleYouTubeProbe)
	mux.HandleFunc("/api/youtube/download", s.handleYouTubeDownload)
	mux.HandleFunc("/api/youtube/log", s.handleYouTubeLog)
}

func (s *Server) handleYouTubeLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.errorResponse(w, http.StatusMethodNotAllowed, i18n.T("server.methodNotAllowed"))
		return
	}
	svc := s.youtubeService(w)
	if svc == nil {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		s.errorResponse(w, http.StatusUnprocessableEntity, i18n.T("server.idRequired"))
		return
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	// Sin registro todavía se responde vacío y no con error, para que el
	// panel no parpadee mientras la tarea espera turno.
	view, _ := svc.TaskLog(id, lines)
	s.jsonResponse(w, http.StatusOK, view)
}

func (s *Server) handleYouTubeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.errorResponse(w, http.StatusMethodNotAllowed, i18n.T("server.methodNotAllowed"))
		return
	}
	svc := s.youtubeService(w)
	if svc == nil {
		return
	}
	s.jsonResponse(w, http.StatusOK, svc.Status(r.Context()))
}

func (s *Server) handleYouTubeInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.errorResponse(w, http.StatusMethodNotAllowed, i18n.T("server.methodNotAllowed"))
		return
	}
	svc := s.youtubeService(w)
	if svc == nil {
		return
	}
	b, err := svc.Install(r.Context())
	if err != nil {
		s.errorResponse(w, http.StatusBadGateway, youtube.UserMessage(err))
		return
	}
	s.jsonResponse(w, http.StatusOK, b)
}

func (s *Server) handleYouTubeProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.errorResponse(w, http.StatusMethodNotAllowed, i18n.T("server.methodNotAllowed"))
		return
	}
	svc := s.youtubeService(w)
	if svc == nil {
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		s.errorResponse(w, http.StatusUnprocessableEntity, i18n.T("youtube.errInvalidURL"))
		return
	}
	info, err := svc.Probe(r.Context(), body.URL)
	if err != nil {
		s.errorResponse(w, youtubeStatus(err), youtube.UserMessage(err))
		return
	}
	s.jsonResponse(w, http.StatusOK, info)
}

func (s *Server) handleYouTubeDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.errorResponse(w, http.StatusMethodNotAllowed, i18n.T("server.methodNotAllowed"))
		return
	}
	svc := s.youtubeService(w)
	if svc == nil {
		return
	}
	var req youtube.QueueRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		s.errorResponse(w, http.StatusUnprocessableEntity, i18n.T("youtube.errInvalidURL"))
		return
	}
	res, err := svc.Queue(r.Context(), req)
	if err != nil {
		s.errorResponse(w, youtubeStatus(err), youtube.UserMessage(err))
		return
	}
	s.jsonResponse(w, http.StatusOK, res)
}

// youtubeStatus elige el código HTTP de un error del servicio.
func youtubeStatus(err error) int {
	switch {
	case errors.Is(err, youtube.ErrInvalidURL), errors.Is(err, youtube.ErrUnknownFormat),
		errors.Is(err, youtube.ErrInvalidPartSize), errors.Is(err, youtube.ErrLive),
		errors.Is(err, youtube.ErrUnknownDuration), errors.Is(err, youtube.ErrUnknownSize):
		return http.StatusUnprocessableEntity
	case errors.Is(err, youtube.ErrQueueFull):
		return http.StatusTooManyRequests
	case errors.Is(err, youtube.ErrNotInstalled), errors.Is(err, youtube.ErrFFmpegMissing):
		return http.StatusPreconditionFailed
	default:
		return http.StatusBadGateway
	}
}
