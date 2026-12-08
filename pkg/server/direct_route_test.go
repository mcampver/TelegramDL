package server

import (
	"context"
	"strings"
	"testing"

	"tgdown/pkg/config"
	"tgdown/pkg/directdl"
	"tgdown/pkg/i18n"
)

// El cuadro de Descargas manda cada enlace a su sitio: YouTube a su vista,
// http(s) a la descarga directa y el resto al parser de Telegram.
func TestEnqueueURLRoutesDirectAndYouTubeLinks(t *testing.T) {
	s := &Server{config: config.DefaultConfig()}
	s.SetDirect(directdl.New(nil, nil))

	err := s.EnqueueURL(context.Background(), "https://www.youtube.com/watch?v=CVw3rkHNZ2M")
	if err == nil || err.Error() != i18n.T("direct.useYouTubeView") {
		t.Fatalf("YouTube link: %v", err)
	}

	// Un enlace http(s) va a directdl: a 127.0.0.1 lo frena la protección
	// de red, lo que demuestra que pasó por ahí y no por el parser de Telegram.
	err = s.EnqueueURL(context.Background(), "http://127.0.0.1:1/video.mp4")
	if err == nil || err.Error() != i18n.T("direct.errBlocked") {
		t.Fatalf("direct link: %v", err)
	}
	if strings.Contains(err.Error(), "parsing URL") {
		t.Fatal("http(s) links must not reach the Telegram parser")
	}
}
