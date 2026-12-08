package directdl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/downloader"
	"tgdown/pkg/storage"
)

// El enlace real que trajo el usuario (8-dic-2026), con los tokens cambiados.
const realLink = "https://files.workercdn.com/w/CVw3rkHNZ2M/1796553438809466/1f901045613a7a44eb1ed936e3dc2013?token=1796756284_x&_m=3.218.101.235&_ms=y&_a=14618&_u=1ccfb9908f43&_l=z&fn=YTSave.to_YouTube_Media_CVw3rkHNZ2M_LOS-DESAPARECIDOS-DE-PORT-GELLHORN-%EF%B8%8F-Grand-Theft-Auto-VI-9_002_720p.mp4"

func TestFileName(t *testing.T) {
	u, _ := url.Parse(realLink)
	if got := FileName(u, "", "video/mp4"); got != "YTSave.to_YouTube_Media_CVw3rkHNZ2M_LOS-DESAPARECIDOS-DE-PORT-GELLHORN-️-Grand-Theft-Auto-VI-9_002_720p.mp4" {
		t.Errorf("fn param: %q", got)
	}
	cases := []struct {
		url, disposition, ctype, want string
	}{
		{"https://x.com/a/b/video.mkv?x=1", "", "", "video.mkv"},
		{"https://x.com/dl/123", `attachment; filename="Peli final.mp4"`, "", "Peli final.mp4"},
		{"https://x.com/dl/123", `attachment; filename*=UTF-8''Le%C3%B3n%20%C3%B1.mp4`, "", "León ñ.mp4"},
		{"https://x.com/dl/123", "", "video/webm", "123.webm"},
		{"https://x.com/", "", "", "descarga"},
		{"https://x.com/get?filename=..%2F..%2Fevil.exe", "", "", "evil.exe"},
		{"https://x.com/f", `attachment; filename="a:b?.mp4"`, "", "a_b_.mp4"},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.url)
		if got := FileName(u, c.disposition, c.ctype); got != c.want {
			t.Errorf("FileName(%q, %q, %q) = %q, want %q", c.url, c.disposition, c.ctype, got, c.want)
		}
	}
}

func TestIsDirectURL(t *testing.T) {
	for raw, want := range map[string]bool{
		realLink:                           true,
		"http://example.com/file.zip":      true,
		"https://t.me/canal/123":           false,
		"https://telegram.me/canal/1":      false,
		"t.me/canal/123":                   false,
		"@canal":                           false,
		"ftp://example.com/a":              false,
		"telegramdl://proxy?server=x":      false,
		"https://":                         false,
		"https://web.telegram.org/a/#1234": true, // no es un enlace de mensaje
	} {
		if got := IsDirectURL(raw); got != want {
			t.Errorf("IsDirectURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestBlockedIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.1.2.3": true, "192.168.1.1": true,
		"172.16.0.5": true, "169.254.169.254": true, "100.100.1.1": true,
		"0.0.0.0": true, "fe80::1": true, "fd00::1": true, "::ffff:127.0.0.1": true,
		"3.218.101.235": false, "8.8.8.8": false, "2606:4700::1111": false,
	} {
		if got := blockedIP(netip.MustParseAddr(ip)); got != want {
			t.Errorf("blockedIP(%s) = %v, want %v", ip, got, want)
		}
	}
}

// Con el cliente real, un enlace al propio equipo se rechaza al conectar.
func TestGuardBlocksLocalhost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the request must never reach a local server")
	}))
	defer srv.Close()
	s := New(nil, nil)
	_, err := s.Queue(context.Background(), srv.URL+"/f.mp4")
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("got %v, want ErrBlockedAddress", err)
	}
	if !strings.Contains(UserMessage(err), "red local") && !strings.Contains(UserMessage(err), "local network") {
		t.Fatalf("message = %q", UserMessage(err))
	}
}

// fileServer sirve content con soporte de Range y comportamientos de fallo.
type fileServer struct {
	content []byte
	mu      sync.Mutex
	hits    int
	ranges  []string
	// cutFirst: la primera petición manda solo esta cantidad y corta.
	cutFirst int
	// stallFirst: la primera petición manda esta cantidad y se queda callada.
	stallFirst  int
	ignoreRange bool
	status      int
	statusBody  string
	html        bool
}

func (f *fileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits++
	hit := f.hits
	if r.Method == http.MethodGet {
		f.ranges = append(f.ranges, r.Header.Get("Range"))
	}
	f.mu.Unlock()
	if f.status != 0 {
		if f.statusBody != "" {
			w.Header().Set("Content-Type", "text/plain;charset=UTF-8")
		}
		w.WriteHeader(f.status)
		w.Write([]byte(f.statusBody))
		return
	}
	if f.html {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte("<html>login</html>"))
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	start := 0
	if rg := r.Header.Get("Range"); rg != "" && !f.ignoreRange {
		spec := strings.TrimPrefix(rg, "bytes=")
		from, to, _ := strings.Cut(spec, "-")
		start, _ = strconv.Atoi(from)
		end := len(f.content) - 1
		if to != "" {
			end, _ = strconv.Atoi(to)
		}
		if start >= len(f.content) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(f.content)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		if r.Method == http.MethodHead {
			return
		}
		f.write(w, f.content[start:end+1], hit)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(f.content)))
	if r.Method == http.MethodHead {
		return
	}
	f.write(w, f.content, hit)
}

// write manda body; en el primer GET con datos aplica el corte o el atasco.
func (f *fileServer) write(w http.ResponseWriter, body []byte, hit int) {
	f.mu.Lock()
	gets := len(f.ranges)
	f.mu.Unlock()
	first := gets == 1
	switch {
	case first && f.cutFirst > 0:
		w.Write(body[:f.cutFirst])
		w.(http.Flusher).Flush()
		// Cortar la conexión a mitad: el cliente recibe un EOF prematuro.
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, _ := hj.Hijack()
			conn.Close()
		}
	case first && f.stallFirst > 0:
		w.Write(body[:f.stallFirst])
		w.(http.Flusher).Flush()
		time.Sleep(2 * time.Second)
	default:
		w.Write(body)
	}
}

type harness struct {
	svc  *Service
	eng  *downloader.Engine
	dest string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	prevIdle, prevBackoff := idleTimeout, backoffBase
	idleTimeout, backoffBase = 300*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { idleTimeout, backoffBase = prevIdle, prevBackoff })

	st, err := storage.NewStorage(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.DownloadFolder = t.TempDir()
	cfg.MinFreeSpace = config.SpeedLimit{}
	eng := downloader.NewEngine(nil, st, cfg)
	t.Cleanup(func() {
		_ = eng.Shutdown(context.Background())
		_ = st.Close()
	})
	svc := New(st, eng)
	svc.client = newClient(true) // los servidores de test son 127.0.0.1
	eng.RegisterExternalExecutor(Source, svc)
	return &harness{svc: svc, eng: eng, dest: cfg.DownloadFolder}
}

func (h *harness) wait(t *testing.T, id, want string) storage.DownloadItem {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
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

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func (h *harness) queueAndWait(t *testing.T, srv *httptest.Server, want string) storage.DownloadItem {
	t.Helper()
	res, err := h.svc.Queue(context.Background(), srv.URL+"/w/abc?token=secret&fn=video_720p.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if res.FileName != "video_720p.mp4" {
		t.Fatalf("file name = %q", res.FileName)
	}
	return h.wait(t, res.ID, want)
}

func TestDownloadCompletes(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(300 << 10)}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	it := h.queueAndWait(t, srv, "completed")
	got, _ := os.ReadFile(it.FilePath)
	if !bytes.Equal(got, fs.content) {
		t.Fatalf("content differs: %d vs %d bytes", len(got), len(fs.content))
	}
	if it.Kind != "video" || it.TotalBytes != int64(len(fs.content)) {
		t.Fatalf("item: %+v", it)
	}
	if _, err := os.Stat(it.FilePath + ".part"); !os.IsNotExist(err) {
		t.Fatal(".part must be renamed")
	}
}

// Corte a mitad: el siguiente intento pide solo lo que falta (Range) y el
// archivo final es idéntico. Es el caso de la wifi/VPN que se cae.
func TestResumeAfterCut(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(500 << 10), cutFirst: 123456}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	it := h.queueAndWait(t, srv, "completed")
	got, _ := os.ReadFile(it.FilePath)
	if !bytes.Equal(got, fs.content) {
		t.Fatalf("content differs after resume: %d vs %d", len(got), len(fs.content))
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.ranges) < 2 || fs.ranges[len(fs.ranges)-1] != "bytes=123456-" {
		t.Fatalf("second GET must resume from the cut, ranges = %q", fs.ranges)
	}
}

// Un servidor que ignora Range devuelve 200 con todo: se empieza de cero y el
// archivo no queda duplicado.
func TestServerIgnoringRangeRestarts(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(200 << 10), cutFirst: 50000, ignoreRange: true}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	it := h.queueAndWait(t, srv, "completed")
	got, _ := os.ReadFile(it.FilePath)
	if !bytes.Equal(got, fs.content) {
		t.Fatalf("content differs: %d vs %d", len(got), len(fs.content))
	}
}

// Sin datos durante idleTimeout: se corta y se reconecta desde donde iba.
func TestStallReconnects(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(100 << 10), stallFirst: 40000}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	it := h.queueAndWait(t, srv, "completed")
	got, _ := os.ReadFile(it.FilePath)
	if !bytes.Equal(got, fs.content) {
		t.Fatal("content differs after stall")
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.ranges[len(fs.ranges)-1] != "bytes=40000-" {
		t.Fatalf("ranges = %q", fs.ranges)
	}
}

// 403 al encolar: mensaje claro y nada en la cola.
func TestForbiddenAtQueue(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(&fileServer{status: http.StatusForbidden})
	defer srv.Close()
	_, err := h.svc.Queue(context.Background(), srv.URL+"/f.mp4")
	if !errors.Is(err, ErrForbidden) || !strings.Contains(UserMessage(err), "IP") {
		t.Fatalf("got %v / %q", err, UserMessage(err))
	}
}

// Un enlace que deja de valer a mitad (403) falla sin reintentar en bucle.
func TestForbiddenDuringDownloadIsPermanent(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(100 << 10), cutFirst: 1000}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	res, err := h.svc.Queue(context.Background(), srv.URL+"/f.mp4")
	if err != nil {
		t.Fatal(err)
	}
	// Tras el primer corte, el servidor empieza a negar el enlace.
	go func() {
		for {
			fs.mu.Lock()
			n := len(fs.ranges)
			if n >= 1 {
				fs.status = http.StatusForbidden
			}
			fs.mu.Unlock()
			if n >= 1 {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	it := h.wait(t, res.ID, "failed")
	if !strings.Contains(it.Error, "IP") {
		t.Fatalf("error = %q", it.Error)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.hits > 6 {
		t.Fatalf("a 403 must not be retried in a loop: %d hits", fs.hits)
	}
}

// Caso real (8-dic-2026): el CDN de YTSave responde 404 con «This download
// link has expired.» aunque el token aún no había caducado (enlaces de un
// solo uso). El usuario debe ver qué pasa, no «HTTP 404».
func TestExpiredLinkShowsServerReason(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(&fileServer{status: http.StatusNotFound, statusBody: "This download link has expired."})
	defer srv.Close()
	_, err := h.svc.Queue(context.Background(), srv.URL+"/w/x?fn=v.mp4")
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v, want ErrExpired", err)
	}
	msg := UserMessage(err)
	if !strings.Contains(msg, "This download link has expired.") || strings.Contains(msg, "HTTP 404") {
		t.Fatalf("message = %q", msg)
	}
}

func TestBrowserUserAgent(t *testing.T) {
	h := newHarness(t)
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Header().Set("Content-Length", "3")
		w.Write([]byte("abc"))
	}))
	defer srv.Close()
	if _, err := h.svc.Queue(context.Background(), srv.URL+"/a.bin"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ua, "Mozilla/5.0") {
		t.Fatalf("User-Agent = %q", ua)
	}
}

func TestHTMLPageIsNotAFile(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(&fileServer{html: true})
	defer srv.Close()
	if _, err := h.svc.Queue(context.Background(), srv.URL+"/download?id=1"); !errors.Is(err, ErrNotFile) {
		t.Fatalf("got %v", err)
	}
}

// Reanudar una completada fuerza la descarga de nuevo; sin forzar, un archivo
// que ya existe queda como duplicado.
func TestExistingFileIsDuplicateThenOverwrite(t *testing.T) {
	h := newHarness(t)
	fs := &fileServer{content: payload(50 << 10)}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	os.WriteFile(filepath.Join(h.dest, "video_720p.mp4"), []byte("viejo"), 0o644)
	it := h.queueAndWait(t, srv, "duplicate")
	if err := h.eng.ResumeDownload(context.Background(), it.ID); err != nil {
		t.Fatal(err)
	}
	it = h.wait(t, it.ID, "completed")
	got, _ := os.ReadFile(filepath.Join(h.dest, "video_720p.mp4"))
	if !bytes.Equal(got, fs.content) {
		t.Fatal("forced re-download must overwrite")
	}
}

func TestContentRangeParsing(t *testing.T) {
	if totalFromContentRange("bytes 0-0/12345") != 12345 || totalFromContentRange("bytes 0-0/*") != 0 {
		t.Fatal("total")
	}
	if startFromContentRange("bytes 100-199/200") != 100 || startFromContentRange("garbage") != -1 {
		t.Fatal("start")
	}
}

func TestRateLimiter(t *testing.T) {
	r := newRateLimiter(100 << 10) // 100 KiB/s
	start := time.Now()
	for i := 0; i < 4; i++ {
		if err := r.wait(context.Background(), 10<<10); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 300*time.Millisecond {
		t.Fatalf("40 KiB at 100 KiB/s took %v, want ~400ms", el)
	}
}
