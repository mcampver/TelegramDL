package youtube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/downloader"
	"tgdown/pkg/storage"
)

// TestMain convierte el binario de test en un yt-dlp falso cuando se lanza
// con YT_FAKE=1. Así Execute ejecuta un proceso de verdad (tubería de salida,
// código de salida, muerte del proceso al pausar) sin red ni yt-dlp real.
func TestMain(m *testing.M) {
	if os.Getenv("YT_FAKE") == "1" {
		os.Exit(fakeYtDlp(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeYtDlp imita lo justo de yt-dlp:
//   - "-J": imprime el JSON de YT_FIXTURE.
//   - descarga: anota la sección en YT_LOG, falla si existe YT_STATE/fail-<sección>,
//     se cuelga si existe YT_STATE/hang-<sección>, y si no escribe progreso y crea
//     el archivo final según -o.
func fakeYtDlp(args []string) int {
	val := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	for _, a := range args {
		if a == "-J" {
			if e := os.Getenv("YT_FAKE_PROBE_STDERR"); e != "" {
				fmt.Fprint(os.Stderr, e)
				return 1
			}
			if w := os.Getenv("YT_FAKE_PROBE_WARN"); w != "" {
				fmt.Fprint(os.Stderr, w)
			}
			data, err := os.ReadFile(os.Getenv("YT_FIXTURE"))
			if err != nil {
				fmt.Fprintln(os.Stderr, "ERROR:", err)
				return 1
			}
			os.Stdout.Write(data)
			return 0
		}
	}
	section := val("--download-sections")
	if section == "" {
		section = "whole"
	}
	key := strings.NewReplacer("*", "", ".", "_", ":", "_").Replace(section)
	state := os.Getenv("YT_STATE")
	if f, err := os.OpenFile(filepath.Join(state, "calls.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, key)
		f.Close()
	}
	// modes.log anota si arrancó con el JSON guardado o preguntando a YouTube,
	// y con qué cookies.
	mode := "url"
	if info := val("--load-info-json"); info != "" {
		mode = "info"
		if _, err := os.Stat(info); err != nil {
			fmt.Fprintln(os.Stderr, "ERROR: info json missing:", err)
			return 1
		}
	}
	if f, err := os.OpenFile(filepath.Join(state, "modes.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "%s:%s:%s\n", key, mode, val("--cookies-from-browser"))
		f.Close()
	}
	if mode == "info" {
		if _, err := os.Stat(filepath.Join(state, "expired")); err == nil {
			// Salida real de yt-dlp + ffmpeg con un enlace atado a otra IP.
			fmt.Fprint(os.Stderr, realForbiddenStderr)
			return 1
		}
	}
	if _, err := os.Stat(filepath.Join(state, "fail-"+key)); err == nil {
		fmt.Fprintln(os.Stderr, "ERROR: [youtube] boom: HTTP Error 503")
		return 1
	}
	format := val("-f")
	fmt.Printf("[tgdl] %s 0 1000 NA\n", strings.Split(format, "+")[0])
	// stall-once: se queda colgado sin bajar nada (conexión muerta) y borra
	// la marca, así que el siguiente intento ya funciona.
	if _, err := os.Stat(filepath.Join(state, "stall-once-"+key)); err == nil {
		os.Remove(filepath.Join(state, "stall-once-"+key))
		time.Sleep(time.Minute)
		return 1
	}
	if _, err := os.Stat(filepath.Join(state, "hang-"+key)); err == nil {
		time.Sleep(time.Minute)
		return 1
	}
	fmt.Printf("[tgdl] %s 1000 1000 NA\n", strings.Split(format, "+")[0])
	ext := val("--merge-output-format")
	if ext == "" {
		ext = "mp4"
	}
	out := strings.ReplaceAll(strings.ReplaceAll(val("-o"), "%(ext)s", ext), "%%", "%")
	if err := os.WriteFile(out, []byte("video:"+section), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		return 1
	}
	return 0
}

type harness struct {
	svc     *Service
	eng     *downloader.Engine
	st      *storage.Storage
	state   string
	dest    string
	cookies string
}

func (h *harness) modes(t *testing.T) []string {
	data, _ := os.ReadFile(filepath.Join(h.state, "modes.log"))
	return strings.Fields(string(data))
}

func newHarness(t *testing.T, withFFmpeg bool) *harness {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"yt-dlp", "ffmpeg"} {
		if name == "ffmpeg" && !withFFmpeg {
			continue
		}
		if err := os.WriteFile(filepath.Join(bin, exeName(name)), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Sin ffmpeg ni yt-dlp del sistema: solo cuenta la carpeta gestionada.
	prevLook := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = prevLook })

	st, err := storage.NewStorage(filepath.Join(t.TempDir(), "yt.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.DownloadFolder = t.TempDir()
	cfg.MaxConcurrentDownloads = 3
	cfg.MinFreeSpace = config.SpeedLimit{}
	eng := downloader.NewEngine(nil, st, cfg)
	t.Cleanup(func() {
		_ = eng.Shutdown(context.Background())
		_ = st.Close()
	})

	state := t.TempDir()
	fixture, _ := filepath.Abs("testdata/info_sample.json")
	svc := New(bin, t.TempDir(), st, eng, nil)
	svc.command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Env = append(os.Environ(), "YT_FAKE=1", "YT_FIXTURE="+fixture, "YT_STATE="+state)
		return cmd
	}
	eng.RegisterExternalExecutor(Source, svc)
	h := &harness{svc: svc, eng: eng, st: st, state: state, dest: cfg.DownloadFolder}
	svc.cookies = func() string { return h.cookies }
	return h
}

func (h *harness) calls(t *testing.T) []string {
	data, _ := os.ReadFile(filepath.Join(h.state, "calls.log"))
	return strings.Fields(string(data))
}

func (h *harness) wait(t *testing.T, id, want string) storage.DownloadItem {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if it, ok := h.eng.GetItem(id); ok && it.Status == want {
			return *it
		}
		time.Sleep(20 * time.Millisecond)
	}
	it, _ := h.eng.GetItem(id)
	t.Fatalf("%s: want %q, got %+v", id, want, it)
	return storage.DownloadItem{}
}

func countOf(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

func TestProbeParsesAndCaches(t *testing.T) {
	h := newHarness(t, true)
	info, err := h.svc.Probe(context.Background(), "https://youtu.be/aBcDeFgHiJk")
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != "Concierto completo 4K" || len(info.Options) == 0 {
		t.Fatalf("info: %+v", info)
	}
	// Encolar justo después reutiliza lo leído: si se lanzara el proceso,
	// fallaría.
	working := h.svc.command
	h.svc.command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "this-binary-does-not-exist")
	}
	if _, err := h.svc.probe(context.Background(), "https://www.youtube.com/watch?v=aBcDeFgHiJk", true); err != nil {
		t.Fatalf("cached probe: %v", err)
	}
	// «Ver calidades» siempre vuelve a preguntar (la red pudo cambiar).
	if _, err := h.svc.Probe(context.Background(), "https://www.youtube.com/watch?v=aBcDeFgHiJk"); err == nil {
		t.Fatal("explicit Probe must not be served from the cache")
	}
	h.svc.command = working
	if _, err := h.svc.Probe(context.Background(), "https://vimeo.com/1"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("invalid url: %v", err)
	}
}

func TestProbeWithoutYtDlp(t *testing.T) {
	h := newHarness(t, true)
	os.Remove(filepath.Join(h.svc.binDir, exeName("yt-dlp")))
	if _, err := h.svc.Probe(context.Background(), "https://youtu.be/aBcDeFgHiJk"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("got %v", err)
	}
}

func TestQueueWholeVideoDownloads(t *testing.T) {
	h := newHarness(t, true)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "137+140"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.IDs) != 1 || res.Parts != 1 {
		t.Fatalf("result: %+v", res)
	}
	it := h.wait(t, res.IDs[0], "completed")
	want := filepath.Join(h.dest, SubFolder, "Concierto completo 4K [aBcDeFgHiJk].mp4")
	if it.FilePath != want {
		t.Fatalf("FilePath = %q, want %q", it.FilePath, want)
	}
	if data, _ := os.ReadFile(want); string(data) != "video:whole" {
		t.Fatalf("content = %q", data)
	}
	if it.Source != Source || it.JobID != res.JobID || it.Kind != "video" {
		t.Fatalf("item: %+v", it)
	}
}

// El caso que pidió el usuario: un vídeo en partes, cada una una tarea con su
// propio archivo reproducible. Una parte falla; las demás terminan; reanudar
// la fallida solo vuelve a lanzar esa parte.
func TestQueueSplitPartsResumeIndependently(t *testing.T) {
	h := newHarness(t, true)
	// 137+140 ≈ 1.73 GiB; partes de 600 MB → 3 partes de 1200 s.
	info, _ := h.svc.Probe(context.Background(), "https://youtu.be/aBcDeFgHiJk")
	opt, _ := info.FindOption("137+140")
	parts, _ := PlanParts(info.Duration, opt.Size, 600<<20)
	if len(parts) != 3 {
		t.Fatalf("fixture changed: %d parts", len(parts))
	}
	// La parte 2 falla con un error transitorio (el motor la reintenta una vez).
	failKey := "1200_000-2400_000"
	os.WriteFile(filepath.Join(h.state, "fail-"+failKey), nil, 0o644)

	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "137+140", Split: true, PartSizeMB: 600})
	if err != nil {
		t.Fatal(err)
	}
	if res.Parts != 3 || len(res.IDs) != 3 {
		t.Fatalf("result: %+v", res)
	}
	p1 := h.wait(t, res.IDs[0], "completed")
	p3 := h.wait(t, res.IDs[2], "completed")
	p2 := h.wait(t, res.IDs[1], "failed")
	if !strings.Contains(p2.Error, "503") {
		t.Fatalf("part 2 error = %q", p2.Error)
	}
	dir := filepath.Join(h.dest, SubFolder, "Concierto completo 4K [aBcDeFgHiJk]")
	if want := filepath.Join(dir, "Concierto completo 4K [aBcDeFgHiJk] - parte 1 de 3.mp4"); p1.FilePath != want {
		t.Fatalf("part 1 path = %q, want %q", p1.FilePath, want)
	}
	if data, _ := os.ReadFile(p3.FilePath); string(data) != "video:*2400.000-inf" {
		t.Fatalf("part 3 content = %q", data)
	}

	os.Remove(filepath.Join(h.state, "fail-"+failKey))
	if err := h.eng.ResumeDownload(context.Background(), res.IDs[1]); err != nil {
		t.Fatal(err)
	}
	p2 = h.wait(t, res.IDs[1], "completed")
	if data, _ := os.ReadFile(p2.FilePath); string(data) != "video:*1200.000-2400.000" {
		t.Fatalf("part 2 content = %q", data)
	}
	calls := h.calls(t)
	if countOf(calls, "0_000-1200_000") != 1 || countOf(calls, "2400_000-inf") != 1 {
		t.Fatalf("finished parts must run once: %v", calls)
	}
	// 2 intentos automáticos + la reanudación manual.
	if countOf(calls, failKey) != 3 {
		t.Fatalf("failed part runs = %d, want 3: %v", countOf(calls, failKey), calls)
	}
}

// Pausar una parte mata el proceso (y sus hijos) y la deja en pausa; al
// reanudar vuelve a ejecutarse y termina.
func TestPauseKillsProcessAndResumeFinishes(t *testing.T) {
	h := newHarness(t, true)
	os.WriteFile(filepath.Join(h.state, "hang-whole"), nil, 0o644)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.IDs[0]
	h.wait(t, id, "downloading")
	// Espera a que el proceso esté vivo y colgado.
	deadline := time.Now().Add(10 * time.Second)
	for countOf(h.calls(t), "whole") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	if err := h.eng.PauseDownload(id); err != nil {
		t.Fatal(err)
	}
	h.wait(t, id, "paused")
	os.Remove(filepath.Join(h.state, "hang-whole"))
	if err := h.eng.ResumeDownload(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	h.wait(t, id, "completed")
	if time.Since(start) > 30*time.Second {
		t.Fatal("pause did not kill the hung process")
	}
}

func TestQueueRejections(t *testing.T) {
	h := newHarness(t, false) // sin ffmpeg
	ctx := context.Background()
	url := "https://youtu.be/aBcDeFgHiJk"
	if _, err := h.svc.Queue(ctx, QueueRequest{URL: url, FormatID: "137+140"}); !errors.Is(err, ErrFFmpegMissing) {
		t.Errorf("merge without ffmpeg: %v", err)
	}
	if _, err := h.svc.Queue(ctx, QueueRequest{URL: url, FormatID: "18", Split: true, PartSizeMB: 100}); !errors.Is(err, ErrFFmpegMissing) {
		t.Errorf("split without ffmpeg: %v", err)
	}
	if _, err := h.svc.Queue(ctx, QueueRequest{URL: url, FormatID: "bestvideo --exec calc"}); !errors.Is(err, ErrUnknownFormat) {
		t.Errorf("arbitrary format string: %v", err)
	}
	// El combinado "18" sí se puede bajar sin ffmpeg.
	res, err := h.svc.Queue(ctx, QueueRequest{URL: url, FormatID: "18"})
	if err != nil {
		t.Fatalf("muxed without ffmpeg: %v", err)
	}
	h.wait(t, res.IDs[0], "completed")

	h2 := newHarness(t, true)
	if _, err := h2.svc.Queue(ctx, QueueRequest{URL: url, FormatID: "18", Split: true, PartSizeMB: 1}); !errors.Is(err, ErrInvalidPartSize) {
		t.Errorf("tiny part size: %v", err)
	}
}

// Reanudar una tarea completada (forzar re-descarga) sobrescribe; sin forzar,
// un archivo que ya existe acaba como duplicado.
func TestExistingFileIsDuplicate(t *testing.T) {
	h := newHarness(t, true)
	dir := filepath.Join(h.dest, SubFolder)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Concierto completo 4K [aBcDeFgHiJk].mp4"), []byte("old"), 0o644)
	res, err := h.svc.Queue(context.Background(), QueueRequest{URL: "https://youtu.be/aBcDeFgHiJk", FormatID: "18"})
	if err != nil {
		t.Fatal(err)
	}
	h.wait(t, res.IDs[0], "duplicate")
	if len(h.calls(t)) != 0 {
		t.Fatal("yt-dlp must not run for an existing file")
	}
	h.eng.ResumeDownload(context.Background(), res.IDs[0])
	it := h.wait(t, res.IDs[0], "completed")
	if data, _ := os.ReadFile(it.FilePath); string(data) != "video:whole" {
		t.Fatalf("forced re-download should overwrite, got %q", data)
	}
}

func TestInstallVerifiesChecksum(t *testing.T) {
	payload := []byte("fake yt-dlp binary")
	sum := sha256.Sum256(payload)
	good := hex.EncodeToString(sum[:])
	checksum := good
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "SHA2-256SUMS":
			fmt.Fprintf(w, "%s  %s\n", checksum, ytdlpAsset())
		case ytdlpAsset():
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prev := releaseBase
	releaseBase = srv.URL + "/"
	defer func() { releaseBase = prev }()

	dir := t.TempDir()
	path, err := Install(context.Background(), srv.Client(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != string(payload) {
		t.Fatal("installed content differs")
	}

	// Con un hash que no cuadra, no se instala nada y el anterior sigue.
	checksum = strings.Repeat("0", 64)
	if _, err := Install(context.Background(), srv.Client(), dir); !errors.Is(err, ErrChecksum) {
		t.Fatalf("got %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != string(payload) {
		t.Fatal("previous binary must survive a failed update")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}
