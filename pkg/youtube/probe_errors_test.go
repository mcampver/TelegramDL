package youtube

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Regresión (8-dic-2026, yt-dlp 2026.11.23 con cookies de Firefox): leer las
// calidades fallaba con «Requested format is not available» y el panel
// mostraba el texto crudo de yt-dlp, sin nada en el registro.
func TestProbeNoFormatsIsExplainedAndLogged(t *testing.T) {
	h := newHarness(t, true)
	h.svc.command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Env = append(os.Environ(), "YT_FAKE=1", "YT_FAKE_PROBE_STDERR="+
			"WARNING: [youtube] CVw3rkHNZ2M: Only images are available for download. use --list-formats to see them\n"+
			"ERROR: [youtube] CVw3rkHNZ2M: Requested format is not available. Use --list-formats for a list of available formats\n")
		return cmd
	}
	_, err := h.svc.Probe(context.Background(), "https://www.youtube.com/watch?v=CVw3rkHNZ2M")
	if !errors.Is(err, ErrNoFormats) {
		t.Fatalf("got %v, want ErrNoFormats", err)
	}
	if msg := UserMessage(err); !strings.Contains(msg, "yt-dlp") {
		t.Fatalf("message must suggest updating yt-dlp: %q", msg)
	}
}

// Caso real (8-dic-2026, VPN con IP de AWS): la API del reproductor da 403 y
// el resto («solo imágenes», «no eres un bot») es consecuencia. El mensaje
// debe apuntar a la IP, no a actualizar yt-dlp.
func TestProbeAPI403IsIPBlocked(t *testing.T) {
	h := newHarness(t, true)
	h.svc.command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Env = append(os.Environ(), "YT_FAKE=1", "YT_FAKE_PROBE_STDERR="+
			"WARNING: [youtube] CVw3rkHNZ2M: Unable to download API page: HTTP Error 403: Forbidden (caused by <HTTPError 403: Forbidden>)\n"+
			"WARNING: Only images are available for download. use --list-formats to see them\n"+
			"ERROR: [youtube] CVw3rkHNZ2M: Requested format is not available. Use --list-formats for a list of available formats\n")
		return cmd
	}
	_, err := h.svc.Probe(context.Background(), "https://www.youtube.com/watch?v=CVw3rkHNZ2M")
	if !errors.Is(err, ErrIPBlocked) {
		t.Fatalf("got %v, want ErrIPBlocked", err)
	}
	if msg := UserMessage(err); !strings.Contains(msg, "VPN") || strings.Contains(msg, "Actualizar yt-dlp") {
		t.Fatalf("message = %q", msg)
	}
}

func TestLogDetailHasNoNewlines(t *testing.T) {
	if got := logDetail("WARNING: a\nERROR: b"); got != "WARNING: a | ERROR: b" {
		t.Fatalf("got %q", got)
	}
}

func TestProbeArgsKeepWarnings(t *testing.T) {
	if slices.Contains(ProbeArgs("CVw3rkHNZ2M", RunOptions{}), "--no-warnings") {
		t.Fatal("probe must keep yt-dlp warnings: they explain failures in the log")
	}
}

func TestProbeDiagnostics(t *testing.T) {
	in := "[youtube] CVw3rkHNZ2M: Downloading webpage\n" +
		"WARNING: [youtube] Only images are available for download\n" +
		"WARNING: see https://" + strings.Repeat("x", 200) + "\n" +
		"ERROR: [youtube] CVw3rkHNZ2M: Requested format is not available\n"
	got := probeDiagnostics(in)
	if strings.Contains(got, "Downloading webpage") || !strings.Contains(got, "Only images") || !strings.Contains(got, "Requested format") {
		t.Fatalf("diagnostics = %q", got)
	}
	if strings.Contains(got, strings.Repeat("x", 100)) {
		t.Fatal("long URLs must be shortened")
	}
}
