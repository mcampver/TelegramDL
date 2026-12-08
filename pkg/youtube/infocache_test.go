package youtube

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Leer las calidades pregunta a YouTube una vez; las partes arrancan con el
// JSON guardado (--load-info-json) y no vuelven a preguntar. Era la causa del
// «not a bot» al dividir: una consulta por parte, varias a la vez.
func TestPartsReuseProbeInfo(t *testing.T) {
	h := newHarness(t, true)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "137+140", Split: true, PartSizeMB: 600})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range res.IDs {
		h.wait(t, id, "completed")
	}
	modes := h.modes(t)
	if len(modes) != 3 {
		t.Fatalf("modes = %v", modes)
	}
	for _, m := range modes {
		if !strings.Contains(m, ":info:") {
			t.Fatalf("every part must start from the saved info JSON: %v", modes)
		}
	}
}

// Si las URL del JSON guardado caducaron (403), se descarta y el reintento
// automático vuelve a preguntar a YouTube y termina.
func TestExpiredInfoFallsBackToFreshExtraction(t *testing.T) {
	h := newHarness(t, true)
	os.WriteFile(filepath.Join(h.state, "expired"), nil, 0o644)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "completed")
	modes := h.modes(t)
	if len(modes) != 2 || !strings.Contains(modes[0], ":info:") || !strings.Contains(modes[1], ":url:") {
		t.Fatalf("want info then url, got %v", modes)
	}
	if h.svc.freshInfo("aBcDeFgHiJk") != "" {
		t.Fatal("expired info JSON must be dropped")
	}
}

// Un JSON de hace más de infoMaxAge no se reutiliza: se pregunta a YouTube.
func TestStaleInfoIsNotUsed(t *testing.T) {
	h := newHarness(t, true)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "completed")
	path := h.svc.infoPath("aBcDeFgHiJk")
	old := time.Now().Add(-infoMaxAge - time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if h.svc.freshInfo("aBcDeFgHiJk") != "" {
		t.Fatal("info older than infoMaxAge must not be reused")
	}
	h.eng.ResumeDownload(context.Background(), res.IDs[0])
	h.wait(t, res.IDs[0], "completed")
	modes := h.modes(t)
	if last := modes[len(modes)-1]; !strings.Contains(last, ":url:") {
		t.Fatalf("stale info reused: %v", modes)
	}
}

// El navegador de cookies elegido llega a yt-dlp, al leer calidades y al
// descargar; uno fuera de la lista no llega nunca.
func TestCookiesBrowserReachesYtDlp(t *testing.T) {
	h := newHarness(t, true)
	h.cookies = "firefox"
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "completed")
	if m := h.modes(t); len(m) != 1 || !strings.HasSuffix(m[0], ":firefox") {
		t.Fatalf("modes = %v", m)
	}
	if got := ProbeArgs("aBcDeFgHiJk", h.svc.runOptions("")); !strings.Contains(strings.Join(got, " "), "--cookies-from-browser firefox") {
		t.Fatalf("probe args = %v", got)
	}
	h.cookies = "firefox --exec calc"
	got := strings.Join(BuildArgs(Task{VideoID: "aBcDeFgHiJk", FormatID: "18", Container: "mp4", BaseName: "x"}, h.svc.runOptions("d")), " ")
	if strings.Contains(got, "cookies") {
		t.Fatalf("invalid browser leaked: %s", got)
	}
}

func TestBotCheckAndCookieErrors(t *testing.T) {
	err := ClassifyError("[youtube] x: Sign in to confirm you’re not a bot")
	if !errors.Is(err, ErrBotCheck) {
		t.Fatal(err)
	}
	if msg := permanent(err).Error(); !strings.Contains(msg, "Firefox") {
		t.Fatalf("message must point to the cookies option: %q", msg)
	}
	for _, m := range []string{"Failed to decrypt with DPAPI", "Could not copy Chrome cookie database. See https://github.com/yt-dlp/yt-dlp/issues/7271"} {
		if !errors.Is(ClassifyError(m), ErrCookies) {
			t.Errorf("%q not recognised as a cookie error", m)
		}
	}
}

func TestBuildArgsWithInfoJSON(t *testing.T) {
	args := BuildArgs(Task{VideoID: "dQw4w9WgXcQ", FormatID: "18", Container: "mp4", BaseName: "x"},
		RunOptions{DestDir: "d", InfoJSON: "C:/cache/dQw4w9WgXcQ.info.json", CookiesBrowser: "edge"})
	n := len(args)
	if args[n-2] != "--load-info-json" || args[n-1] != "C:/cache/dQw4w9WgXcQ.info.json" {
		t.Fatalf("tail = %v", args[n-2:])
	}
	if slices.Contains(args, "--") || slices.Contains(args, CanonicalURL("dQw4w9WgXcQ")) {
		t.Fatal("with info JSON the URL must not be passed (it would query YouTube again)")
	}
	if got, _ := argValue(args, "--cookies-from-browser"); got != "edge" {
		t.Fatalf("cookies = %q", got)
	}
}

func TestLooksExpired(t *testing.T) {
	cases := map[string]bool{
		"unable to download video data: HTTP Error 403: Forbidden": true,
		"HTTP Error 410: Gone":                true,
		"[youtube] x: Video unavailable":      false,
		"Sign in to confirm you’re not a bot": false,
	}
	for msg, want := range cases {
		if looksExpired(msg) != want {
			t.Errorf("looksExpired(%q) != %v", msg, want)
		}
	}
}
