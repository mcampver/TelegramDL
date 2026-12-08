package youtube

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLineWriterSplitsOnNewlineAndCR(t *testing.T) {
	var got []string
	w := &lineWriter{fn: func(l string) { got = append(got, l) }}
	fmt.Fprint(w, "uno\r\ndos\rtres")
	fmt.Fprint(w, " sigue\n\n")
	want := []string{"uno", "dos", "tres sigue"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

func TestShortenURLs(t *testing.T) {
	long := "https://rr1---sn-xuxjn5-i58l.googlevideo.com/videoplayback?expire=1796503020&ip=152.207.223.62&" + strings.Repeat("x", 300)
	got := shortenURLs("Error opening input file " + long + " end")
	if got != "Error opening input file https://rr1---sn-xuxjn5-i58l.googlevideo.com/… end" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "152.207") {
		t.Fatal("the IP inside the signed URL must not reach the log")
	}
	short := "see https://github.com/yt-dlp/yt-dlp/wiki/FAQ ok"
	if shortenURLs(short) != short {
		t.Fatal("short URLs must be kept")
	}
}

func TestTaskLogRingAndFile(t *testing.T) {
	logs := taskLogs{dir: t.TempDir()}
	l := logs.open("abc")
	for i := 0; i < taskLogRing+50; i++ {
		l.Line("línea %d", i)
	}
	v, err := logs.view("abc", 0)
	if err != nil || !v.Running || len(v.Lines) != 200 || !strings.HasSuffix(v.Lines[len(v.Lines)-1], fmt.Sprintf("línea %d", taskLogRing+49)) {
		t.Fatalf("view: running=%v lines=%d err=%v", v.Running, len(v.Lines), err)
	}
	l.close()

	// Tras reiniciar la app (memoria vacía) se lee del archivo.
	fresh := taskLogs{dir: logs.dir}
	v, err = fresh.view("abc", 5)
	if err != nil || v.Running || len(v.Lines) != 5 || !strings.Contains(v.Lines[4], fmt.Sprintf("línea %d", taskLogRing+49)) {
		t.Fatalf("file view: %+v %v", v, err)
	}
	if _, err := fresh.view("nope", 5); err != ErrNoTaskLog {
		t.Fatalf("missing log: %v", err)
	}
	if fresh.path("../evil") != "" {
		t.Fatal("ids with path separators must be rejected")
	}
}

// Una descarga deja en su registro la cabecera, la orden, la salida de yt-dlp
// y el resultado, y la vista Logs recibe el avance periódico.
func TestExecuteWritesTaskLog(t *testing.T) {
	prev := progressLogEvery
	progressLogEvery = 10 * time.Millisecond
	t.Cleanup(func() { progressLogEvery = prev })

	h := newHarness(t, true)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "137+140"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "completed")
	v, err := h.svc.TaskLog(res.IDs[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(v.Lines, "\n")
	for _, want := range []string{"=== ", "137+140", "$ yt-dlp ", "--load-info-json", "yt-dlp", "✓ "} {
		if !strings.Contains(all, want) {
			t.Errorf("log lacks %q:\n%s", want, all)
		}
	}
	if v.Running {
		t.Error("finished task must not show as running")
	}
	if _, err := os.Stat(v.Path); err != nil {
		t.Errorf("log file not written: %v", err)
	}
}
