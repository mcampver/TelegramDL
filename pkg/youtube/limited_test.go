package youtube

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// Caso real (8-dic-2026, VPN + cookies de Firefox): YouTube solo devolvió el
// formato combinado 18 y storyboards. El panel tiene que decir por qué solo
// sale 360p en vez de dejar al usuario adivinando.
func TestOnlyFormat18IsLimited(t *testing.T) {
	info, err := ParseInfo([]byte(`{"id":"CVw3rkHNZ2M","title":"x","duration":22230,"formats":[
		{"format_id":"sb0","ext":"mhtml","vcodec":"none","acodec":"none"},
		{"format_id":"18","ext":"mp4","vcodec":"avc1.42001E","acodec":"mp4a.40.2","height":360,"fps":25,"tbr":400,"protocol":"https"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !info.Limited || len(info.Options) != 1 {
		t.Fatalf("limited=%v options=%d", info.Limited, len(info.Options))
	}
	if loadSample(t).Limited {
		t.Fatal("a video with 2160p options is not limited")
	}
}

func TestProbeReturnsWarningsOnSuccess(t *testing.T) {
	h := newHarness(t, true)
	working := h.svc.command
	h.svc.command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cmd := working(ctx, name, args...)
		cmd.Env = append(cmd.Env, "YT_FAKE_PROBE_WARN=WARNING: [youtube] aBcDeFgHiJk: Some web client https formats have been skipped as they require a GVS PO Token\n")
		return cmd
	}
	info, err := h.svc.Probe(context.Background(), "https://youtu.be/aBcDeFgHiJk")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "PO Token") {
		t.Fatalf("warnings = %q", info.Warnings)
	}
}
