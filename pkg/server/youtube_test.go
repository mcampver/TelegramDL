package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tgdown/pkg/config"
	"tgdown/pkg/youtube"
)

func youtubeTestServer(svc *youtube.Service) *http.ServeMux {
	s := &Server{config: config.DefaultConfig()}
	s.SetYouTube(svc)
	mux := http.NewServeMux()
	s.registerYouTubeRoutes(mux)
	return mux
}

func doJSON(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestYouTubeRoutesWithoutService(t *testing.T) {
	mux := youtubeTestServer(nil)
	if rec := doJSON(mux, http.MethodGet, "/api/youtube/status", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status without service = %d", rec.Code)
	}
}

func TestYouTubeRoutesValidation(t *testing.T) {
	// Servicio sin yt-dlp en su carpeta: lo que llega hasta él responde 412.
	svc := youtube.New(t.TempDir(), t.TempDir(), nil, nil, nil)
	mux := youtubeTestServer(svc)

	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/youtube/status", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/youtube/probe", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/youtube/download", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/youtube/install", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/youtube/probe", "{bad", http.StatusUnprocessableEntity},
		{http.MethodPost, "/api/youtube/probe", `{"url":"https://vimeo.com/1"}`, http.StatusUnprocessableEntity},
		{http.MethodPost, "/api/youtube/download", `{"url":"--exec calc","format_id":"18"}`, http.StatusUnprocessableEntity},
		{http.MethodPost, "/api/youtube/log?id=x", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/youtube/log", "", http.StatusUnprocessableEntity},
		// Sin registro todavía: 200 con la vista vacía (el panel no parpadea).
		{http.MethodGet, "/api/youtube/log?id=abc&lines=50", "", http.StatusOK},
		{http.MethodGet, "/api/youtube/log?id=../../etc", "", http.StatusOK},
	}
	for _, c := range cases {
		if rec := doJSON(mux, c.method, c.path, c.body); rec.Code != c.want {
			t.Errorf("%s %s %s = %d, want %d (%s)", c.method, c.path, c.body, rec.Code, c.want, rec.Body.String())
		}
	}

	rec := doJSON(mux, http.MethodGet, "/api/youtube/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var b youtube.Binaries
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
}

func TestYouTubeStatusCodes(t *testing.T) {
	cases := map[error]int{
		youtube.ErrInvalidURL:                              http.StatusUnprocessableEntity,
		youtube.ErrUnknownFormat:                           http.StatusUnprocessableEntity,
		fmt.Errorf("wrap: %w", youtube.ErrInvalidPartSize): http.StatusUnprocessableEntity,
		youtube.ErrQueueFull:                               http.StatusTooManyRequests,
		youtube.ErrNotInstalled:                            http.StatusPreconditionFailed,
		youtube.ErrFFmpegMissing:                           http.StatusPreconditionFailed,
		youtube.ErrBotCheck:                                http.StatusBadGateway,
		errors.New("[youtube] x: HTTP Error 503"):          http.StatusBadGateway,
	}
	for err, want := range cases {
		if got := youtubeStatus(err); got != want {
			t.Errorf("youtubeStatus(%v) = %d, want %d", err, got, want)
		}
	}
}
