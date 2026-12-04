package youtube

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func argValue(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func TestBuildArgsWholeVideo(t *testing.T) {
	task := Task{VideoID: "dQw4w9WgXcQ", FormatID: "137+140", Container: "mp4", NeedsMerge: true, BaseName: "100% real [dQw4w9WgXcQ]"}
	args := BuildArgs(task, RunOptions{DestDir: "D:/dl", FFmpegDir: "C:/ff", JSRuntime: "node:C:/node.exe", RateLimit: 1048576})

	checks := map[string]string{
		"-f":                    "137+140",
		"--merge-output-format": "mp4",
		"--ffmpeg-location":     "C:/ff",
		"--js-runtimes":         "node:C:/node.exe",
		"--limit-rate":          "1048576",
		"-o":                    filepath.Join("D:/dl", "100%% real [dQw4w9WgXcQ].%(ext)s"),
	}
	for flag, want := range checks {
		if got, ok := argValue(args, flag); !ok || got != want {
			t.Errorf("%s = %q, want %q", flag, got, want)
		}
	}
	for _, flag := range []string{"--ignore-config", "--no-playlist", "--continue", "--no-overwrites", "--newline"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	if slices.Contains(args, "--download-sections") {
		t.Errorf("unexpected flags: %v", args)
	}
	// El enlace va el último, canónico y detrás de "--".
	n := len(args)
	if args[n-2] != "--" || args[n-1] != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("tail = %v", args[n-2:])
	}
}

func TestBuildArgsPartAndOverwrite(t *testing.T) {
	p := Part{Index: 2, Count: 3, Start: 10, End: 20}
	task := Task{VideoID: "dQw4w9WgXcQ", FormatID: "18", Container: "mp4", BaseName: "x", Part: &p}
	args := BuildArgs(task, RunOptions{DestDir: "d", Overwrite: true})
	if got, _ := argValue(args, "--download-sections"); got != "*10.000-20.000" {
		t.Errorf("sections = %q", got)
	}
	if !slices.Contains(args, "--force-overwrites") || slices.Contains(args, "--no-overwrites") {
		t.Errorf("overwrite flags wrong: %v", args)
	}
	if slices.Contains(args, "--merge-output-format") || slices.Contains(args, "--limit-rate") {
		t.Errorf("unexpected flags: %v", args)
	}
}

func TestProbeArgs(t *testing.T) {
	args := ProbeArgs("dQw4w9WgXcQ", RunOptions{JSRuntime: "node"})
	want := []string{"--ignore-config", "--no-playlist", "--no-warnings", "-J", "--js-runtimes", "node",
		"--", "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}
	if !slices.Equal(args, want) {
		t.Fatalf("got %v", args)
	}
}

func TestParseProgress(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
		want ProgressLine
	}{
		{"[tgdl] 137 1048576 10485760 NA", true, ProgressLine{"137", 1048576, 10485760}},
		{"[tgdl] 140 2048.0 NA 4096.5", true, ProgressLine{"140", 2048, 4096}},
		{"  [tgdl] 18 0 NA NA  ", true, ProgressLine{"18", 0, 0}},
		{"[tgdl] 18 NA NA NA", false, ProgressLine{}},
		{"[download]  45.0% of 10.00MiB", false, ProgressLine{}},
		{"[tgdl] too few", false, ProgressLine{}},
	}
	for _, c := range cases {
		got, ok := ParseProgress(c.line)
		if ok != c.ok || got != c.want {
			t.Errorf("ParseProgress(%q) = %+v, %v", c.line, got, ok)
		}
	}
}

func TestProgressTrackerSumsVideoAndAudio(t *testing.T) {
	tr := NewProgressTracker(1000)
	if cur, total := tr.Add(ProgressLine{"137", 300, 800}); cur != 300 || total != 1000 {
		t.Fatalf("video only: %d/%d (estimate must win while larger)", cur, total)
	}
	tr.Add(ProgressLine{"137", 800, 800})
	if cur, total := tr.Add(ProgressLine{"140", 100, 300}); cur != 900 || total != 1100 {
		t.Fatalf("video done + audio: %d/%d", cur, total)
	}
	// Sin total conocido, el total va por delante de lo bajado (nunca 100 %
	// con la tarea en marcha).
	tr = NewProgressTracker(0)
	if cur, total := tr.Add(ProgressLine{"x", 500, 0}); cur != 500 || total <= 500 {
		t.Fatalf("unknown total: %d/%d", cur, total)
	}
}

// Regresión: la parte 2 pesó 2,09 GB con 1,88 GB estimados y el panel marcaba
// «1,91 GB / 1,91 GB · 100 %» mientras seguía bajando.
func TestDisplayTotalNeverReaches100WhileRunning(t *testing.T) {
	const est = int64(2025418762)
	for _, cur := range []int64{0, est / 2, est - 1, est, est + 1, 2095572164} {
		total := DisplayTotal(cur, est)
		if total <= cur {
			t.Errorf("cur=%d: total %d must stay ahead of downloaded bytes", cur, total)
		}
		if cur <= est*9/10 && total != est {
			t.Errorf("cur=%d well below estimate: total %d, want the estimate %d", cur, total, est)
		}
		if pct := float64(cur) / float64(total) * 100; pct >= 99.5 {
			t.Errorf("cur=%d shows %.1f%%, would round to 100%%", cur, pct)
		}
	}
}

func TestExtractAndClassifyError(t *testing.T) {
	stderr := "WARNING: something\r\nERROR: [youtube] abc: Sign in to confirm you’re not a bot. This helps protect our community.\r\n"
	msg := ExtractError(stderr)
	if !strings.HasPrefix(msg, "[youtube] abc: Sign in") {
		t.Fatalf("ExtractError = %q", msg)
	}
	if !errors.Is(ClassifyError(msg), ErrBotCheck) {
		t.Fatal("bot check not recognised")
	}
	if got := ExtractError("line one\nlast line\n\n"); got != "last line" {
		t.Fatalf("fallback = %q", got)
	}
	if err := ClassifyError("Video unavailable"); err.Error() != "Video unavailable" || !isPermanentMessage("ERROR: Private video") {
		t.Fatalf("plain error: %v", err)
	}
	if ClassifyError("").Error() == "" {
		t.Fatal("empty stderr must still give a message")
	}
}

func TestChecksumFor(t *testing.T) {
	sums := strings.Repeat("a", 64) + "  yt-dlp\n" + strings.Repeat("b", 64) + " *yt-dlp.exe\n"
	if got, err := checksumFor(sums, "yt-dlp.exe"); err != nil || got != strings.Repeat("b", 64) {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := checksumFor(sums, "yt-dlp_macos"); err == nil {
		t.Fatal("missing asset must fail")
	}
}
