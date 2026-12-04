package youtube

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Regresión: una parte se quedó horas en 551 MB con ffmpeg esperando en una
// conexión muerta. Si pasa stallTimeout sin que crezcan los bytes, se corta el
// proceso y el motor reintenta la tarea, que esta vez termina.
func TestStalledDownloadIsKilledAndRetried(t *testing.T) {
	prev := stallTimeout
	stallTimeout = 500 * time.Millisecond
	t.Cleanup(func() { stallTimeout = prev })

	h := newHarness(t, true)
	os.WriteFile(filepath.Join(h.state, "stall-once-whole"), nil, 0o644)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	it := h.wait(t, res.IDs[0], "completed")
	if time.Since(start) > 15*time.Second {
		t.Fatal("stall was not detected in time")
	}
	if n := countOf(h.calls(t), "whole"); n != 2 {
		t.Fatalf("runs = %d, want 2 (stalled + retry)", n)
	}
	if data, _ := os.ReadFile(it.FilePath); string(data) != "video:whole" {
		t.Fatalf("content = %q", data)
	}
}

// Un proceso que sí avanza no se toca aunque tarde más que stallTimeout.
func TestSlowButMovingDownloadIsNotKilled(t *testing.T) {
	prev := stallTimeout
	stallTimeout = 500 * time.Millisecond
	t.Cleanup(func() { stallTimeout = prev })

	h := newHarness(t, true)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "completed")
	if n := countOf(h.calls(t), "whole"); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
}

func TestStalledMessage(t *testing.T) {
	if msg := UserMessage(ErrStalled); !strings.Contains(msg, "3") {
		t.Fatalf("message should state the timeout: %q", msg)
	}
}

// Las partes (ffmpeg) llevan tiempo de espera y reconexión; la descarga
// entera usa el descargador propio de yt-dlp y no los necesita.
func TestPartsGetFFmpegReconnectArgs(t *testing.T) {
	p := Part{Index: 1, Count: 2, Start: 0, End: 10}
	part := BuildArgs(Task{VideoID: "dQw4w9WgXcQ", FormatID: "18", Container: "mp4", BaseName: "x", Part: &p}, RunOptions{DestDir: "d"})
	got, ok := argValue(part, "--downloader-args")
	if !ok || !strings.HasPrefix(got, "ffmpeg_i:") || !strings.Contains(got, "-rw_timeout 30000000") || !strings.Contains(got, "-reconnect 1") {
		t.Fatalf("--downloader-args = %q", got)
	}
	whole := BuildArgs(Task{VideoID: "dQw4w9WgXcQ", FormatID: "18", Container: "mp4", BaseName: "x"}, RunOptions{DestDir: "d"})
	if slices.Contains(whole, "--downloader-args") {
		t.Fatal("whole downloads must not get ffmpeg input args")
	}
}
