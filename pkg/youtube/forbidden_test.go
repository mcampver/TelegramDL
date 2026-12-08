package youtube

import (
	"errors"
	"strings"
	"testing"
)

// realForbiddenStderr es la salida de error real (5-dic-2026) de una parte
// cuyos enlaces se leyeron sin VPN y se descargaron con la VPN activa. yt-dlp
// solo dice «ffmpeg exited with code …»; el motivo está más arriba.
const realForbiddenStderr = "[info] PvA-9_Ostqo: Downloading 1 format(s): 298+140\r\n" +
	"[info] PvA-9_Ostqo: Downloading 1 time ranges: 12626.0-12636.0\r\n" +
	"[download] Destination: C:\\tmp\\t.mp4\r\n" +
	"[https @ 000001aa197335c0] HTTP error 403 Forbidden\r\n" +
	"[in#0 @ 000001aa1972b100] Error opening input: Server returned 403 Forbidden (access denied)\r\n" +
	"Error opening input file https://rr1---sn-xuxjn5-i58l.googlevideo.com/videoplayback?expire=1796503020&ip=152.207.223.62&itag=298\r\n" +
	"Error opening input files: Server returned 403 Forbidden (access denied)\r\n" +
	"\r\n\r\n" +
	"ERROR: ffmpeg exited with code 3436169992\r\n"

func TestExtractErrorRescuesFFmpegCause(t *testing.T) {
	msg := ExtractError(realForbiddenStderr)
	if msg != "ffmpeg: Server returned 403 Forbidden (access denied)" {
		t.Fatalf("ExtractError = %q", msg)
	}
	if !errors.Is(ClassifyError(msg), ErrForbidden) {
		t.Fatal("403 must be classified as ErrForbidden")
	}
	if !strings.Contains(UserMessage(ErrForbidden), "VPN") {
		t.Fatal("the 403 message must point at the IP/VPN change")
	}
	// Sin línea de causa, se queda el mensaje de yt-dlp.
	if got := ExtractError("foo\nERROR: ffmpeg exited with code 1\n"); got != "ffmpeg exited with code 1" {
		t.Fatalf("fallback = %q", got)
	}
}

// El mensaje que acaba en el historial es el traducido, no el código de ffmpeg.
func TestLocalizedErrorKeepsSentinel(t *testing.T) {
	err := localized(ErrForbidden)
	if !errors.Is(err, ErrForbidden) || strings.Contains(err.Error(), "3436169992") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("localized = %q", err.Error())
	}
	var p interface{ Permanent() bool }
	if errors.As(err, &p) {
		t.Fatal("a 403 must stay retryable: the retry re-reads the links")
	}
}
