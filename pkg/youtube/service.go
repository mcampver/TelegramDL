package youtube

// Servicio de YouTube: lee las calidades de un vídeo, encola su descarga (en
// una pieza o en partes por tiempo) en el motor de descargas y ejecuta cada
// tarea con yt-dlp cuando el motor le da turno.
//
// Contrato con el resto de la app:
//   - Probe / Queue / Status / Install los llaman la API REST y los bindings
//     de Wails.
//   - Execute lo llama el motor (downloader.ExternalExecutor) para las tareas
//     con Source == "youtube".
//   - Los parámetros de cada tarea viven en storage.external_tasks como JSON.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tgdown/pkg/config"
	"tgdown/pkg/downloader"
	"tgdown/pkg/i18n"
	"tgdown/pkg/logbus"
	"tgdown/pkg/storage"
)

// Source es el valor de DownloadItem.Source para las tareas de YouTube.
const Source = "youtube"

// SubFolder es la carpeta (dentro de la de descargas) donde caen los vídeos.
const SubFolder = "YouTube"

// MinPartSizeMB es el tamaño mínimo de parte que se acepta.
const MinPartSizeMB = 10

// probeCacheTTL es cuánto vale la información leída de un vídeo. Las URL de
// los formatos caducan a las pocas horas, pero aquí solo se guardan las
// calidades y la duración, que no cambian.
const probeCacheTTL = 15 * time.Minute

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

// Errores de cara al usuario.
var (
	ErrNotInstalled  = errors.New("yt-dlp is not installed")
	ErrFFmpegMissing = errors.New("ffmpeg is required for this quality or to split into parts")
	ErrUnknownFormat = errors.New("the selected quality is not available for this video")
	ErrQueueFull     = errors.New("download queue is full")
	// ErrStalled: la tarea pasó stallTimeout sin recibir ni un byte. Es
	// reintentable: el motor la vuelve a lanzar.
	ErrStalled = errors.New("download stalled: no data received")
)

// stallTimeout es cuánto se espera sin que crezcan los bytes antes de dar la
// tarea por colgada. ffmpeg ya reintenta solo con -rw_timeout de 30 s (ver
// ffmpegInputArgs); esto es la red de seguridad si ni así se recupera. Es una
// variable para que los tests la acorten.
var stallTimeout = 3 * time.Minute

type cachedInfo struct {
	info VideoInfo
	at   time.Time
}

// Service es el servicio de YouTube.
type Service struct {
	binDir   string
	cacheDir string
	store    TaskStore
	queue    Queuer
	cookies  func() string

	// command crea el proceso de yt-dlp; los tests lo sustituyen por un
	// proceso de ayuda que imita a yt-dlp.
	command func(ctx context.Context, name string, args ...string) *exec.Cmd
	// httpClient se usa para instalar yt-dlp.
	httpClient *http.Client

	mu        sync.Mutex
	cache     map[string]cachedInfo
	installMu sync.Mutex

	// logs guarda la salida de yt-dlp de cada tarea (tasklog.go).
	logs taskLogs
}

// New crea el servicio. binDir es la carpeta gestionada de ejecutables,
// cacheDir la de los JSON de vídeo (infocache.go) y cookies devuelve el
// navegador elegido en Ajustes para las cookies de YouTube ("" sin cookies).
func New(binDir, cacheDir string, store TaskStore, queue Queuer, cookies func() string) *Service {
	if cookies == nil {
		cookies = func() string { return "" }
	}
	s := &Service{
		binDir:   binDir,
		cacheDir: cacheDir,
		store:    store,
		queue:    queue,
		cookies:  cookies,
		command:  exec.CommandContext,
		cache:    map[string]cachedInfo{},
	}
	// Los registros por tarea van junto a los del programa: cacheDir es
	// <datos>/youtube-cache, así que su padre es la carpeta de datos.
	if cacheDir != "" {
		s.logs.dir = filepath.Join(filepath.Dir(cacheDir), "logs", "youtube")
	}
	return s
}

// Status devuelve lo que hay instalado.
func (s *Service) Status(ctx context.Context) Binaries {
	return Detect(ctx, s.binDir)
}

// Install descarga (o actualiza) yt-dlp en la carpeta gestionada.
func (s *Service) Install(ctx context.Context) (Binaries, error) {
	s.installMu.Lock()
	defer s.installMu.Unlock()
	path, err := Install(ctx, s.httpClient, s.binDir)
	if err != nil {
		logbus.Error(logbus.CatDownloads, i18n.T("youtube.installFailed"), err.Error())
		return Detect(ctx, s.binDir), err
	}
	b := Detect(ctx, s.binDir)
	logbus.Info(logbus.CatDownloads, i18n.T("youtube.installed", b.YtDlpVersion), path)
	return b, nil
}

func (s *Service) runOptions(destDir string) RunOptions {
	flag, _ := detectJSRuntime(s.binDir)
	ffmpeg, _ := locate(s.binDir, "ffmpeg")
	o := RunOptions{DestDir: destDir, JSRuntime: flag, CookiesBrowser: s.cookies()}
	if ffmpeg != "" {
		o.FFmpegDir = filepath.Dir(ffmpeg)
	}
	return o
}

// Probe lee las calidades de un vídeo. Es lo que hace «Ver calidades» y
// siempre pregunta a YouTube: los enlaces que devuelve van atados a la IP de
// ese momento, y reutilizar unos leídos antes de activar o desactivar la VPN
// daba 403 en todas las partes.
func (s *Service) Probe(ctx context.Context, rawURL string) (VideoInfo, error) {
	return s.probe(ctx, rawURL, false)
}

// probe lee las calidades; con useCache reutiliza las leídas hace menos de
// probeCacheTTL (lo usa Queue justo después de «Ver calidades»).
func (s *Service) probe(ctx context.Context, rawURL string, useCache bool) (VideoInfo, error) {
	id, err := ParseVideoURL(rawURL)
	if err != nil {
		return VideoInfo{}, err
	}
	s.mu.Lock()
	if c, ok := s.cache[id]; ok && useCache && time.Since(c.at) < probeCacheTTL {
		s.mu.Unlock()
		return c.info, nil
	}
	s.mu.Unlock()

	ytdlp, _ := locate(s.binDir, "yt-dlp")
	if ytdlp == "" {
		return VideoInfo{}, ErrNotInstalled
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := s.command(pctx, ytdlp, ProbeArgs(id, s.runOptions(""))...)
	hideWindow(cmd)
	prepareKill(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &limitedBuffer{limit: 64 << 10, buf: &stderr}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return VideoInfo{}, ctx.Err()
		}
		msg := ExtractError(stderr.String())
		classified := ClassifyError(msg)
		// «Requested format is not available» al leer calidades (sin -f)
		// significa que YouTube no dio ningún formato de vídeo, solo
		// imágenes: suele arreglarse actualizando yt-dlp.
		if strings.Contains(strings.ToLower(msg), "requested format is not available") {
			classified = ErrNoFormats
		}
		// Si la API del reproductor respondió 403, la causa es la IP (VPN o
		// servidor en la nube marcado por YouTube) y no yt-dlp: el «solo
		// imágenes» o el «no eres un bot» que vienen después son consecuencia.
		if ipBlocked(stderr.String()) {
			classified = ErrIPBlocked
		}
		// Queda en el registro con los avisos de yt-dlp: es lo único que
		// explica por qué falló.
		logbus.Warn(logbus.CatDownloads, i18n.T("youtube.probeFailed", id, UserMessage(classified)), logDetail(probeDiagnostics(stderr.String())))
		return VideoInfo{}, classified
	}
	info, err := ParseInfo(stdout.Bytes())
	if err != nil {
		return VideoInfo{}, err
	}
	if info.ID == "" {
		info.ID = id
	}
	// Los avisos de yt-dlp explican, por ejemplo, por qué YouTube solo dio
	// 360p: van al panel y, si los hay, al registro.
	if diag := probeDiagnostics(stderr.String()); diag != "" {
		info.Warnings = strings.Split(diag, "\n")
		logbus.Info(logbus.CatDownloads, i18n.T("youtube.probeWarnings", id, len(info.Warnings)), logDetail(diag))
	}
	s.saveInfo(id, stdout.Bytes())
	s.mu.Lock()
	s.cache[id] = cachedInfo{info: info, at: time.Now()}
	s.mu.Unlock()
	return info, nil
}

// QueueRequest es lo que manda el panel para encolar una descarga.
type QueueRequest struct {
	URL      string `json:"url"`
	FormatID string `json:"format_id"`
	Split    bool   `json:"split"`
	// PartSizeMB es el tamaño aproximado de cada parte en MB (1 MB = 1024²).
	PartSizeMB int64 `json:"part_size_mb"`
}

// QueueResult es la respuesta al encolar.
type QueueResult struct {
	JobID string   `json:"job_id"`
	IDs   []string `json:"ids"`
	Parts int      `json:"parts"`
}

// Queue encola la descarga de un vídeo, entera o en partes.
func (s *Service) Queue(ctx context.Context, req QueueRequest) (QueueResult, error) {
	info, err := s.probe(ctx, req.URL, true)
	if err != nil {
		return QueueResult{}, err
	}
	opt, ok := info.FindOption(strings.TrimSpace(req.FormatID))
	if !ok {
		return QueueResult{}, ErrUnknownFormat
	}
	ffmpeg, _ := locate(s.binDir, "ffmpeg")
	if ffmpeg == "" && (opt.NeedsMerge || req.Split) {
		return QueueResult{}, ErrFFmpegMissing
	}

	tasks, err := PlanTasks(info, opt, req.Split, req.PartSizeMB)
	if err != nil {
		return QueueResult{}, err
	}

	jobID := config.NewID()
	now := float64(time.Now().UnixNano()) / 1e9
	result := QueueResult{JobID: jobID, Parts: len(tasks)}
	kind := "video"
	if opt.AudioOnly {
		kind = "audio"
	}
	sub := SubFolder
	if len(tasks) > 1 {
		sub = SubFolder + "/" + downloader.SanitizeFileName(shortTitle(info.Title)+" ["+info.ID+"]")
	}

	for i, t := range tasks {
		payload, _ := json.Marshal(t)
		id := config.NewID()
		// La tarea se guarda ANTES de encolar: el motor puede arrancarla en
		// cuanto entra en la cola y Execute tiene que encontrarla.
		if err := s.store.SaveExternalTask(id, Source, string(payload)); err != nil {
			return result, err
		}
		item := storage.DownloadItem{
			ID:               id,
			JobID:            jobID,
			FileName:         t.FileName(),
			OriginalFileName: info.Title,
			Kind:             kind,
			Source:           Source,
			SubFolder:        sub,
			TotalBytes:       t.EstBytes,
			TotalStr:         config.FormatBytes(float64(t.EstBytes)),
			// Un milisegundo entre partes: la cola ordena por CreatedAt y
			// así las partes salen en orden.
			CreatedAt: now + float64(i)*1e-3,
		}
		if got := s.queue.QueueItem(item); got == "" {
			_ = s.store.DeleteExternalTask(id)
			if len(result.IDs) == 0 {
				return result, ErrQueueFull
			}
			break
		}
		result.IDs = append(result.IDs, id)
	}
	if len(tasks) > 1 {
		logbus.Info(logbus.CatDownloads, i18n.T("youtube.queuedParts", info.Title, len(result.IDs)), opt.FormatID)
	} else {
		logbus.Info(logbus.CatDownloads, i18n.T("youtube.queued", info.Title), opt.FormatID)
	}
	return result, nil
}

// maxTitleRunes acota el título en los nombres de archivo para que el nombre
// completo (con ID, número de parte y extensión) quepa en el límite.
const maxTitleRunes = 120

func shortTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "video"
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		r := []rune(title)
		title = strings.TrimSpace(string(r[:maxTitleRunes]))
	}
	return title
}

// PlanTasks convierte la elección del usuario en tareas: una sola, o una por
// parte si se pidió dividir y sale más de una.
func PlanTasks(info VideoInfo, opt Option, split bool, partSizeMB int64) ([]Task, error) {
	base := Task{
		VideoID:    info.ID,
		Title:      info.Title,
		FormatID:   opt.FormatID,
		Container:  opt.Container,
		NeedsMerge: opt.NeedsMerge,
		Duration:   info.Duration,
		EstBytes:   opt.Size,
	}
	stem := shortTitle(info.Title) + " [" + info.ID + "]"
	if !split {
		base.BaseName = downloader.SanitizeFileName(stem)
		return []Task{base}, nil
	}
	if partSizeMB < MinPartSizeMB {
		return nil, permanent(fmt.Errorf("%w (min %d MB)", ErrInvalidPartSize, MinPartSizeMB))
	}
	parts, err := PlanParts(info.Duration, opt.Size, partSizeMB<<20)
	if err != nil {
		return nil, err
	}
	if len(parts) == 1 {
		base.BaseName = downloader.SanitizeFileName(stem)
		return []Task{base}, nil
	}
	width := len(fmt.Sprint(len(parts)))
	tasks := make([]Task, len(parts))
	for i := range parts {
		p := parts[i]
		t := base
		t.Part = &p
		t.EstBytes = p.EstBytes
		t.BaseName = downloader.SanitizeFileName(i18n.T("youtube.partFileName",
			stem, fmt.Sprintf("%0*d", width, p.Index), fmt.Sprintf("%0*d", width, p.Count)))
		tasks[i] = t
	}
	return tasks, nil
}

// Execute descarga una tarea. Lo llama el motor de descargas.
func (s *Service) Execute(ctx context.Context, job downloader.ExternalJob, progress downloader.ExternalProgressFunc) (path string, err error) {
	tl := s.logs.open(job.Item.ID)
	name := job.Item.FileName
	defer func() {
		switch {
		case err == nil:
			tl.Line("✓ %s", i18n.T("youtube.tlDone", path))
		case errors.Is(err, context.Canceled):
			tl.Line("■ %s", i18n.T("youtube.tlStopped"))
		default:
			tl.Line("✗ %s", i18n.T("youtube.tlError", err.Error()))
		}
		tl.close()
	}()
	raw, err := s.store.LoadExternalTask(job.Item.ID)
	if err != nil {
		return "", permanent(err)
	}
	var task Task
	if err := json.Unmarshal([]byte(raw), &task); err != nil {
		return "", permanent(err)
	}
	if _, err := ParseVideoURL(CanonicalURL(task.VideoID)); err != nil {
		return "", permanent(err)
	}

	ytdlp, _ := locate(s.binDir, "yt-dlp")
	if ytdlp == "" {
		return "", permanent(ErrNotInstalled)
	}
	opts := s.runOptions(job.DestDir)
	opts.RateLimit = job.RateLimit
	opts.Overwrite = job.Overwrite
	opts.InfoJSON = s.freshInfo(task.VideoID)
	if opts.FFmpegDir == "" && (task.NeedsMerge || task.Part != nil) {
		return "", permanent(ErrFFmpegMissing)
	}

	final := filepath.Join(job.DestDir, task.FileName())
	if !job.Overwrite {
		if st, err := os.Stat(final); err == nil && !st.IsDir() {
			return final, downloader.ErrAlreadyExists
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := BuildArgs(task, opts)
	section := i18n.T("youtube.tlWhole")
	if task.Part != nil {
		section = i18n.T("youtube.tlPart", task.Part.Index, task.Part.Count, task.Part.SectionArg())
	}
	tl.Line("=== %s", name)
	tl.Line("%s", i18n.T("youtube.tlFormat", task.FormatID, task.Container, section, config.FormatBytes(float64(task.EstBytes))))
	tl.Line("%s", i18n.T("youtube.tlSetup", infoSource(opts.InfoJSON), orNone(opts.CookiesBrowser), rateText(opts.RateLimit)))
	tl.Line("$ yt-dlp %s", shortenURLs(strings.Join(args, " ")))
	cmd := s.command(runCtx, ytdlp, args...)
	hideWindow(cmd)
	prepareKill(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = io.MultiWriter(&limitedBuffer{limit: 64 << 10, buf: &stderr},
		&lineWriter{fn: func(l string) { tl.Line("! %s", shortenURLs(l)) }})
	if err := cmd.Start(); err != nil {
		return "", err
	}
	tl.Line("%s", i18n.T("youtube.tlStarted", cmd.Process.Pid))

	tracker := NewProgressTracker(task.EstBytes)
	var (
		progressMu   sync.Mutex
		progressErr  error
		lastProgress = time.Now()
		// Vigilante de atascos: lastActivity es la última vez que crecieron
		// los bytes (por línea de progreso o en disco). Repetir el mismo
		// número no cuenta como actividad.
		lastActivity = time.Now()
		maxSeen      int64
		stalled      bool
	)
	noteBytes := func(n int64) {
		progressMu.Lock()
		if n > maxSeen {
			maxSeen = n
			lastActivity = time.Now()
		}
		progressMu.Unlock()
	}
	// lastCur/lastTotal: lo último que se le pasó al motor, para la línea de
	// avance periódica.
	var lastCur, lastTotal int64
	report := func(cur, total int64) {
		progressMu.Lock()
		lastCur, lastTotal = cur, total
		progressMu.Unlock()
		if err := progress(cur, total); err != nil {
			progressMu.Lock()
			if progressErr == nil {
				progressErr = err
			}
			progressMu.Unlock()
			cancel()
		}
	}

	// Con partes, yt-dlp baja por ffmpeg y no siempre informa de bytes. Si
	// pasa un rato sin líneas de progreso, se mide lo que ocupa en disco.
	pollDone := make(chan struct{})
	go func() {
		defer close(pollDone)
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		lastLogAt := time.Now()
		var lastLogBytes int64
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				size := partialSize(job.DestDir, task.BaseName)
				noteBytes(size)
				progressMu.Lock()
				stale := time.Since(lastProgress) > 3*time.Second
				idle := time.Since(lastActivity)
				progressMu.Unlock()
				if idle > stallTimeout {
					// Conexión colgada (wifi, VPN): ffmpeg no tiene tiempo de
					// espera propio y esperaría para siempre. Se corta y el
					// motor reintenta la tarea.
					progressMu.Lock()
					stalled = true
					progressMu.Unlock()
					tl.Line("⚠ %s", i18n.T("youtube.logStalled", name, idle.Round(time.Second).String()))
					logbus.Warn(logbus.CatDownloads, i18n.T("youtube.logStalled", name, idle.Round(time.Second).String()), "")
					cancel()
					return
				}
				if stale && size > 0 {
					report(size, DisplayTotal(size, task.EstBytes))
				}
				// Avance periódico: al archivo de la tarea y a la vista Logs.
				if now := time.Now(); now.Sub(lastLogAt) >= progressLogEvery {
					progressMu.Lock()
					cur, total := lastCur, lastTotal
					progressMu.Unlock()
					speed := float64(cur-lastLogBytes) / now.Sub(lastLogAt).Seconds()
					if speed < 0 {
						speed = 0
					}
					summary := progressSummary(name, cur, total, speed)
					tl.Line("→ %s", summary)
					logbus.Info(logbus.CatDownloads, summary, "")
					lastLogAt, lastLogBytes = now, cur
				}
			}
		}
	}()

	buf := make([]byte, 0, 64<<10)
	// Un error de lectura acaba también en Wait, que es el que manda.
	_ = scanLines(stdout, buf, func(line string) {
		if pl, ok := ParseProgress(line); ok {
			progressMu.Lock()
			lastProgress = time.Now()
			progressMu.Unlock()
			cur, total := tracker.Add(pl)
			noteBytes(cur)
			report(cur, total)
			return
		}
		// El resto de la salida de yt-dlp ([info], [download], [Merger]…)
		// va al registro de la tarea; los cambios de fase, también a Logs.
		tl.Line("%s", shortenURLs(line))
		if ph := phaseOf(line); ph != "" {
			logPhase(name, ph)
		}
	})
	waitErr := cmd.Wait()
	cancel()
	<-pollDone

	progressMu.Lock()
	pErr := progressErr
	wasStalled := stalled
	progressMu.Unlock()
	if pErr != nil {
		return "", pErr
	}
	if wasStalled && ctx.Err() == nil {
		// Reintentable: el motor vuelve a lanzar la tarea.
		return "", ErrStalled
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if waitErr != nil {
		msg := ExtractError(stderr.String())
		classified := ClassifyError(msg)
		if opts.InfoJSON != "" && (looksExpired(msg) || errors.Is(classified, ErrForbidden)) {
			// Las URL del JSON guardado ya no valen (caducadas o atadas a otra
			// IP): se tira y el reintento del motor vuelve a preguntar a
			// YouTube con la conexión actual.
			s.dropInfo(task.VideoID)
			return "", localized(classified)
		}
		if errors.Is(classified, ErrBotCheck) || errors.Is(classified, ErrCookies) || isPermanentMessage(msg) {
			return "", permanent(classified)
		}
		return "", localized(classified)
	}

	if st, err := os.Stat(final); err == nil && !st.IsDir() {
		return final, nil
	}
	// yt-dlp pudo elegir otra extensión (p. ej. si el contenedor pedido no
	// admitía los códecs); se busca el archivo con el mismo nombre base.
	if alt := findOutput(job.DestDir, task.BaseName); alt != "" {
		return alt, nil
	}
	return "", fmt.Errorf("yt-dlp finished but %s was not created", task.FileName())
}

// isPermanentMessage reconoce errores de yt-dlp que no mejoran reintentando.
func isPermanentMessage(msg string) bool {
	lower := strings.ToLower(msg)
	for _, s := range []string{"private video", "video unavailable", "requested format is not available", "members-only", "confirm your age", "copyright"} {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// scanLines lee r y llama a fn por cada línea (separadas por \n o \r).
func scanLines(r io.Reader, buf []byte, fn func(string)) error {
	chunk := make([]byte, 4096)
	for {
		n, err := r.Read(chunk)
		for _, b := range chunk[:n] {
			if b == '\n' || b == '\r' {
				if len(buf) > 0 {
					fn(string(buf))
					buf = buf[:0]
				}
				continue
			}
			if len(buf) < cap(buf) {
				buf = append(buf, b)
			}
		}
		if err != nil {
			if len(buf) > 0 {
				fn(string(buf))
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// partialSize suma lo que ocupan en disco los archivos de una tarea a medias
// (los .part, los .fNNN de vídeo y audio por separado, el final).
func partialSize(dir, base string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), base+".") {
			continue
		}
		// os.Stat por ruta y no e.Info(): en Windows el tamaño del listado de
		// la carpeta no avanza mientras ffmpeg tiene el archivo abierto, y el
		// panel veía 0 B/s con la descarga en marcha.
		if info, err := os.Stat(filepath.Join(dir, e.Name())); err == nil {
			total += info.Size()
		}
	}
	return total
}

// findOutput busca el archivo final de una tarea con cualquier extensión,
// ignorando temporales.
func findOutput(dir, base string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best := ""
	var bestSize int64 = -1
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, base+".") {
			continue
		}
		rest := strings.TrimPrefix(name, base+".")
		if strings.Contains(rest, ".") || strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".ytdl") {
			continue // base.f137.mp4, base.mp4.part, base.temp.mp4...
		}
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Size() > bestSize {
			best, bestSize = filepath.Join(dir, name), info.Size()
		}
	}
	return best
}

// limitedBuffer guarda como mucho los últimos limit bytes escritos: la salida
// de error de yt-dlp en una descarga larga puede crecer sin fin.
type limitedBuffer struct {
	limit int
	buf   *bytes.Buffer
	mu    sync.Mutex
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	if over := l.buf.Len() - l.limit; over > 0 {
		l.buf.Next(over)
	}
	return len(p), nil
}
