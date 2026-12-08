// Package directdl descarga archivos por HTTP(S) a partir de un enlace
// directo (por ejemplo, el que genera una web de descarga de YouTube) dentro
// del motor de descargas de tgdown: cola, progreso, pausa y reintentos.
//
// Pensado para redes lentas o con cortes:
//   - reanuda por bytes (Range) desde el .part si el servidor lo admite;
//   - reconecta solo tras un corte, sin perder lo bajado;
//   - si pasa idleTimeout sin recibir datos, corta la conexión y reconecta.
//
// Contrato: Queue lo llaman la API y el panel; Execute lo llama el motor
// (downloader.ExternalExecutor) para las tareas con Source == "direct".
package directdl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/downloader"
	"tgdown/pkg/i18n"
	"tgdown/pkg/logbus"
	"tgdown/pkg/storage"
)

// Source es el DownloadItem.Source de las descargas directas.
const Source = "direct"

var (
	// ErrInvalidURL: no es un enlace http(s) válido.
	ErrInvalidURL = errors.New("not a valid http(s) link")
	// ErrForbidden: el servidor rechaza el enlace (401/403/410). Los enlaces
	// de las webs de descarga caducan y suelen ir atados a la IP con la que
	// se generaron.
	ErrForbidden = errors.New("the server refused the link")
	// ErrStalled: idleTimeout sin datos en todos los reintentos.
	ErrStalled = errors.New("no data received")
	// ErrQueueFull: la cola del motor está llena.
	ErrQueueFull = errors.New("download queue is full")
	// ErrNotFile: el enlace devuelve una página web, no un archivo.
	ErrNotFile = errors.New("the link returns a web page, not a file")
	// ErrExpired: el enlace ya no existe (404/410). Las webs de descarga
	// los hacen caducar pronto o de un solo uso.
	ErrExpired = errors.New("the link has expired")
)

// userAgent: algunos CDN rechazan el «Go-http-client» por defecto.
const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0 Safari/537.36"

// serverError es un error HTTP con el texto corto que mandó el servidor
// (p. ej. «This download link has expired.»), para enseñarlo al usuario.
type serverError struct {
	err  error
	text string
}

func (e serverError) Error() string { return e.err.Error() + ": " + e.text }
func (e serverError) Unwrap() error { return e.err }

// withServerText añade al error el cuerpo de la respuesta si es un texto
// corto (los servidores explican así por qué rechazan un enlace).
func withServerText(err error, resp *http.Response) error {
	if err == nil || resp == nil {
		return err
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "text/plain") && !strings.Contains(ct, "json") {
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 301))
	text := strings.TrimSpace(string(body))
	if text == "" || len(body) > 300 || strings.ContainsAny(text, "<>") {
		return err
	}
	return serverError{err: err, text: text}
}

// Parámetros de red; variables para que los tests los acorten.
var (
	idleTimeout   = time.Minute
	probeTimeout  = 30 * time.Second
	maxReconnects = 30
	backoffBase   = 2 * time.Second
	backoffMax    = 30 * time.Second
)

// TaskStore guarda los parámetros de cada tarea (storage.Storage lo cumple).
type TaskStore interface {
	SaveExternalTask(downloadID, source, payload string) error
	LoadExternalTask(downloadID string) (string, error)
	DeleteExternalTask(downloadID string) error
}

// Queuer encola descargas (downloader.Engine lo cumple).
type Queuer interface {
	QueueItem(item storage.DownloadItem) string
}

// Task son los parámetros de una descarga directa.
type Task struct {
	URL      string `json:"url"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
}

// Service es el servicio de descargas directas.
type Service struct {
	store  TaskStore
	queue  Queuer
	client *http.Client
}

// New crea el servicio.
func New(store TaskStore, queue Queuer) *Service {
	return &Service{store: store, queue: queue, client: newClient(false)}
}

// newClient crea el cliente HTTP. Sin allowPrivate, el dialer rechaza las
// direcciones locales y privadas (netguard.go). No usa el proxy del entorno:
// el destino real lo decidiría el proxy y la protección no serviría.
func newClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if !allowPrivate {
		dialer.Control = guardControl
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			MaxIdleConns:          4,
			IdleConnTimeout:       90 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return ErrInvalidURL
			}
			return nil
		},
	}
}

// IsDirectURL informa si el texto es un enlace http(s) que no es de
// Telegram (esos los resuelve el motor de Telegram).
func IsDirectURL(raw string) bool {
	u, err := parseURL(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, tg := range []string{"t.me", "telegram.me", "telegram.dog"} {
		if host == tg || strings.HasSuffix(host, "."+tg) {
			return false
		}
	}
	return true
}

func parseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 8<<10 {
		return nil, ErrInvalidURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, ErrInvalidURL
	}
	return u, nil
}

// headInfo es lo que se sabe del archivo antes de bajarlo.
type headInfo struct {
	size        int64
	disposition string
	contentType string
}

// probe pide la cabecera del archivo: primero HEAD y, si el servidor no lo
// admite, un GET del primer byte.
func (s *Service) probe(ctx context.Context, u *url.URL) (headInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	try := func(method string, rangeFirst bool) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		if rangeFirst {
			req.Header.Set("Range", "bytes=0-0")
		}
		return s.client.Do(req)
	}
	resp, err := try(http.MethodHead, false)
	if err != nil || resp.StatusCode >= 400 {
		if resp != nil {
			resp.Body.Close()
		}
		resp, err = try(http.MethodGet, true)
		if err != nil {
			return headInfo{}, err
		}
	}
	defer resp.Body.Close()
	if err := statusError(resp.StatusCode); err != nil {
		return headInfo{}, withServerText(err, resp)
	}
	h := headInfo{
		disposition: resp.Header.Get("Content-Disposition"),
		contentType: resp.Header.Get("Content-Type"),
		size:        resp.ContentLength,
	}
	if resp.StatusCode == http.StatusPartialContent {
		h.size = totalFromContentRange(resp.Header.Get("Content-Range"))
	}
	if h.size < 0 {
		h.size = 0
	}
	if strings.HasPrefix(strings.ToLower(h.contentType), "text/html") && h.disposition == "" {
		return h, ErrNotFile
	}
	return h, nil
}

// statusError traduce un código HTTP a error (nil si es 2xx).
func statusError(code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == 404 || code == 410:
		return ErrExpired
	case code == 401 || code == 403:
		return ErrForbidden
	default:
		return fmt.Errorf("HTTP %d", code)
	}
}

// totalFromContentRange lee el total de «bytes 0-0/12345»; 0 si es «*».
func totalFromContentRange(v string) int64 {
	if i := strings.LastIndexByte(v, '/'); i >= 0 {
		if n, err := strconv.ParseInt(strings.TrimSpace(v[i+1:]), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// startFromContentRange lee el inicio de «bytes 100-199/200»; -1 si no se
// puede leer.
func startFromContentRange(v string) int64 {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "bytes"))
	if i := strings.IndexByte(v, '-'); i > 0 {
		if n, err := strconv.ParseInt(strings.TrimSpace(v[:i]), 10, 64); err == nil {
			return n
		}
	}
	return -1
}

// QueueResult es la respuesta al encolar.
type QueueResult struct {
	ID       string `json:"id"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
}

// Queue comprueba el enlace y lo encola.
func (s *Service) Queue(ctx context.Context, raw string) (QueueResult, error) {
	u, err := parseURL(raw)
	if err != nil {
		return QueueResult{}, err
	}
	h, err := s.probe(ctx, u)
	if err != nil {
		return QueueResult{}, err
	}
	task := Task{URL: u.String(), FileName: FileName(u, h.disposition, h.contentType), Size: h.size}
	payload, _ := json.Marshal(task)
	id := config.NewID()
	// Antes de encolar: el motor puede arrancar la tarea en cuanto entra.
	if err := s.store.SaveExternalTask(id, Source, string(payload)); err != nil {
		return QueueResult{}, err
	}
	item := storage.DownloadItem{
		ID:         id,
		FileName:   task.FileName,
		Kind:       kindFor(task.FileName),
		Source:     Source,
		TotalBytes: task.Size,
	}
	if task.Size > 0 {
		item.TotalStr = config.FormatBytes(float64(task.Size))
	}
	if s.queue.QueueItem(item) == "" {
		_ = s.store.DeleteExternalTask(id)
		return QueueResult{}, ErrQueueFull
	}
	// El enlace lleva tokens: al registro solo va el servidor.
	logbus.Info(logbus.CatDownloads, i18n.T("direct.queued", task.FileName), u.Hostname())
	return QueueResult{ID: id, FileName: task.FileName, Size: task.Size}, nil
}

// Execute descarga una tarea. Lo llama el motor.
func (s *Service) Execute(ctx context.Context, job downloader.ExternalJob, progress downloader.ExternalProgressFunc) (string, error) {
	raw, err := s.store.LoadExternalTask(job.Item.ID)
	if err != nil {
		return "", permanent(err)
	}
	var task Task
	if err := json.Unmarshal([]byte(raw), &task); err != nil {
		return "", permanent(err)
	}
	if _, err := parseURL(task.URL); err != nil {
		return "", permanent(err)
	}
	final := filepath.Join(job.DestDir, task.FileName)
	part := final + ".part"
	if _, err := os.Stat(final); err == nil {
		if !job.Overwrite {
			return final, downloader.ErrAlreadyExists
		}
		_ = os.Remove(final)
		_ = os.Remove(part)
	}

	limiter := newRateLimiter(job.RateLimit)
	failures := 0
	for {
		var before int64
		if st, err := os.Stat(part); err == nil {
			before = st.Size()
		}
		got, total, err := s.fetch(ctx, task, part, progress, limiter)
		if err == nil {
			if total > 0 && got < total {
				err = io.ErrUnexpectedEOF // el servidor cortó antes de tiempo
			} else {
				break
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var pe permanentError
		if errors.As(err, &pe) {
			return "", err
		}
		// Si este intento avanzó, el contador de fallos vuelve a cero: lo que
		// cuenta es no avanzar, no el número total de cortes.
		if got > before {
			failures = 0
		}
		failures++
		if failures > maxReconnects {
			return "", localized(err)
		}
		wait := backoffBase * time.Duration(1<<min(failures-1, 4))
		if wait > backoffMax {
			wait = backoffMax
		}
		logbus.Debug(logbus.CatDownloads, i18n.T("direct.reconnecting", task.FileName, failures, maxReconnects), err.Error())
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
	_ = os.Remove(final) // Rename no sobrescribe en Windows
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	return final, nil
}

// fetch hace un intento: pide desde lo que ya hay en el .part y escribe hasta
// que termina, se corta o se queda sin datos idleTimeout. Devuelve los bytes
// que hay en disco y el total (0 si no se conoce).
func (s *Service) fetch(ctx context.Context, task Task, part string, progress downloader.ExternalProgressFunc, limiter *rateLimiter) (int64, int64, error) {
	var offset int64
	if st, err := os.Stat(part); err == nil {
		offset = st.Size()
	}
	total := task.Size
	if total > 0 && offset >= total {
		return offset, total, nil
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, task.URL, nil)
	if err != nil {
		return offset, total, permanent(err)
	}
	req.Header.Set("User-Agent", userAgent)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return offset, total, permanent(err)
		}
		return offset, total, err
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		if start := startFromContentRange(resp.Header.Get("Content-Range")); start != offset {
			// El servidor devolvió otro tramo: no se puede pegar; desde cero.
			_ = os.Remove(part)
			return 0, total, errors.New("unexpected Content-Range, restarting")
		}
		if t := totalFromContentRange(resp.Header.Get("Content-Range")); t > 0 {
			total = t
		}
	case resp.StatusCode == http.StatusOK:
		// Sin soporte de Range (o primera petición): se escribe desde cero.
		offset = 0
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if resp.ContentLength > 0 {
			total = resp.ContentLength
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		if total > 0 && offset >= total {
			return offset, total, nil
		}
		_ = os.Remove(part)
		return 0, total, errors.New("range not satisfiable, restarting")
	default:
		err := withServerText(statusError(resp.StatusCode), resp)
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrExpired) || (resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 && resp.StatusCode != 429) {
			return offset, total, permanent(err)
		}
		return offset, total, err // 5xx, 408, 429: se reintenta
	}

	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return offset, total, permanent(err)
	}
	defer f.Close()

	// Vigilante: si pasa idleTimeout sin un solo byte, se cancela la petición
	// y el bucle de Execute reconecta desde donde iba.
	idle := time.AfterFunc(idleTimeout, cancel)
	defer idle.Stop()

	buf := make([]byte, 64<<10)
	written := offset
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			idle.Reset(idleTimeout)
			if _, werr := f.Write(buf[:n]); werr != nil {
				return written, total, permanent(werr)
			}
			written += int64(n)
			if perr := progress(written, total); perr != nil {
				return written, total, permanent(perr)
			}
			if err := limiter.wait(ctx, n); err != nil {
				return written, total, err
			}
		}
		if rerr == io.EOF {
			return written, total, nil
		}
		if rerr != nil {
			if reqCtx.Err() != nil && ctx.Err() == nil {
				return written, total, ErrStalled
			}
			return written, total, rerr
		}
	}
}

// rateLimiter frena la escritura al límite de velocidad de Ajustes.
type rateLimiter struct {
	bps   int64
	start time.Time
	bytes int64
}

func newRateLimiter(bps int64) *rateLimiter { return &rateLimiter{bps: bps, start: time.Now()} }

func (r *rateLimiter) wait(ctx context.Context, n int) error {
	if r == nil || r.bps <= 0 {
		return nil
	}
	r.bytes += int64(n)
	expected := time.Duration(float64(r.bytes) / float64(r.bps) * float64(time.Second))
	if ahead := expected - time.Since(r.start); ahead > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ahead):
		}
	}
	return nil
}
