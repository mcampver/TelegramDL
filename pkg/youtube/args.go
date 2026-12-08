package youtube

// Construcción de la línea de comandos de yt-dlp y lectura de su salida.
// Determinista y sin procesos: se prueba con tablas.

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"tgdown/pkg/config"
)

// Task son los parámetros de una tarea de YouTube (una descarga completa o una
// parte). Se guarda como JSON en storage.external_tasks.
type Task struct {
	VideoID    string  `json:"video_id"`
	Title      string  `json:"title"`
	FormatID   string  `json:"format_id"`
	Container  string  `json:"container"`
	NeedsMerge bool    `json:"needs_merge"`
	Duration   float64 `json:"duration"`
	EstBytes   int64   `json:"est_bytes"`
	// BaseName es el nombre del archivo final sin extensión, ya saneado.
	BaseName string `json:"base_name"`
	// Part es nil cuando se descarga el vídeo entero.
	Part *Part `json:"part,omitempty"`
}

// FileName es el nombre del archivo final de la tarea.
func (t Task) FileName() string {
	return t.BaseName + "." + t.Container
}

// RunOptions es lo que depende del entorno y no de la tarea.
type RunOptions struct {
	DestDir string
	// FFmpegDir es la carpeta del ejecutable de ffmpeg; vacío si no hay.
	FFmpegDir string
	// JSRuntime es el runtime de JavaScript extra que se habilita en yt-dlp
	// ("node", "bun"...). Vacío si se usa el predeterminado (deno) o ninguno.
	JSRuntime string
	// RateLimit en bytes por segundo; 0 sin límite.
	RateLimit int64
	// Overwrite fuerza a sobrescribir el archivo final si ya existe.
	Overwrite bool
	// InfoJSON es el JSON de `yt-dlp -J` guardado al leer las calidades. Si
	// está, yt-dlp arranca con --load-info-json y no vuelve a preguntar a
	// YouTube por el vídeo (ver infocache.go).
	InfoJSON string
	// CookiesBrowser es el navegador del que yt-dlp lee las cookies de
	// YouTube; vacío para no usar cookies.
	CookiesBrowser string
}

// cookiesArgs devuelve --cookies-from-browser solo para navegadores de la
// lista cerrada de config.
func cookiesArgs(browser string) []string {
	if browser == "" || !config.ValidYouTubeCookiesBrowser(browser) {
		return nil
	}
	return []string{"--cookies-from-browser", browser}
}

// ffmpegInputArgs se aplican a cada entrada de ffmpeg al bajar una parte.
// ffmpeg no tiene tiempo de espera de red por defecto: una conexión que se
// queda colgada (wifi, VPN) lo dejaba esperando para siempre, sin bytes y sin
// error. -rw_timeout (en microsegundos) convierte 30 s sin datos en un error,
// y -reconnect* hacen que ffmpeg reconecte y siga desde el mismo punto en vez
// de abortar la parte.
const ffmpegInputArgs = "-rw_timeout 30000000 -reconnect 1 -reconnect_streamed 1 -reconnect_on_network_error 1 -reconnect_delay_max 30"

// progressMarker abre cada línea de progreso que produce la plantilla.
const progressMarker = "[tgdl]"

// progressTemplate hace que yt-dlp escriba una línea por actualización con
// el formato que se está bajando y los bytes. Los campos desconocidos salen
// como "NA".
const progressTemplate = "download:" + progressMarker +
	" %(info.format_id)s %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s"

// escapeTemplate escapa los % del nombre para que yt-dlp no los tome por
// campos de su plantilla de salida.
func escapeTemplate(s string) string {
	return strings.ReplaceAll(s, "%", "%%")
}

// BuildArgs devuelve los argumentos de yt-dlp para una tarea.
func BuildArgs(t Task, o RunOptions) []string {
	args := []string{
		"--ignore-config", // la configuración global del usuario no debe cambiar lo que hace la app
		"--no-playlist",
		"--newline",
		"--no-colors",
		"--progress",
		"--no-mtime",
		"--no-warnings",
		// Redes lentas o con cortes (wifi, VPN): más paciencia antes de rendirse.
		"--retries", "20",
		"--fragment-retries", "20",
		"--socket-timeout", "30",
		"--progress-template", progressTemplate,
		"-f", t.FormatID,
		"-o", filepath.Join(o.DestDir, escapeTemplate(t.BaseName)+".%(ext)s"),
	}
	if t.NeedsMerge {
		args = append(args, "--merge-output-format", t.Container)
	}
	if o.FFmpegDir != "" {
		args = append(args, "--ffmpeg-location", o.FFmpegDir)
	}
	if o.JSRuntime != "" {
		args = append(args, "--js-runtimes", o.JSRuntime)
	}
	if o.RateLimit > 0 {
		args = append(args, "--limit-rate", strconv.FormatInt(o.RateLimit, 10))
	}
	args = append(args, cookiesArgs(o.CookiesBrowser)...)
	if o.Overwrite {
		args = append(args, "--force-overwrites")
	} else {
		// --continue reanuda el .part de una descarga completa a medias; con
		// partes por tiempo (ffmpeg) no hay reanudación a mitad y la parte
		// vuelve a empezar, pero las partes ya terminadas no se tocan.
		args = append(args, "--continue", "--no-overwrites")
	}
	if t.Part != nil {
		args = append(args, "--download-sections", t.Part.SectionArg(),
			"--downloader-args", "ffmpeg_i:"+ffmpegInputArgs)
	}
	if o.InfoJSON != "" {
		return append(args, "--load-info-json", o.InfoJSON)
	}
	// "--" corta el análisis de opciones: el enlace nunca se puede leer como
	// una opción, aunque ya llega canónico (CanonicalURL).
	return append(args, "--", CanonicalURL(t.VideoID))
}

// ProbeArgs son los argumentos para leer la información de un vídeo.
func ProbeArgs(videoID string, o RunOptions) []string {
	// Sin --no-warnings: los avisos («Only images are available», PO token…)
	// son lo único que explica un fallo al leer calidades y van al registro.
	args := []string{"--ignore-config", "--no-playlist", "-J"}
	if o.JSRuntime != "" {
		args = append(args, "--js-runtimes", o.JSRuntime)
	}
	args = append(args, cookiesArgs(o.CookiesBrowser)...)
	return append(args, "--", CanonicalURL(videoID))
}

// ProgressLine es una actualización de progreso de un formato.
type ProgressLine struct {
	FormatID   string
	Downloaded int64
	Total      int64 // 0 si no se conoce
}

// ParseProgress interpreta una línea de la plantilla de progreso.
func ParseProgress(line string) (ProgressLine, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, progressMarker) {
		return ProgressLine{}, false
	}
	fields := strings.Fields(strings.TrimPrefix(line, progressMarker))
	if len(fields) != 4 {
		return ProgressLine{}, false
	}
	downloaded, ok := parseNumber(fields[1])
	if !ok {
		return ProgressLine{}, false
	}
	total, ok := parseNumber(fields[2])
	if !ok || total <= 0 {
		total, _ = parseNumber(fields[3])
	}
	return ProgressLine{FormatID: fields[0], Downloaded: downloaded, Total: total}, true
}

// parseNumber lee un entero o un decimal ("1234", "1234.0"); "NA" no vale.
func parseNumber(s string) (int64, bool) {
	if s == "" || s == "NA" || s == "None" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return int64(f), true
}

// ProgressTracker suma el progreso de los distintos formatos de una tarea:
// con vídeo+audio, yt-dlp baja primero uno y luego el otro y cada uno empieza
// su contador en cero.
type ProgressTracker struct {
	estimate int64
	order    []string
	current  map[string]int64
	totals   map[string]int64
}

// NewProgressTracker crea un acumulador; estimate es el tamaño previsto de la
// tarea, que se usa como total mientras no se conozcan todos los formatos.
func NewProgressTracker(estimate int64) *ProgressTracker {
	return &ProgressTracker{estimate: estimate, current: map[string]int64{}, totals: map[string]int64{}}
}

// Add registra una línea y devuelve los bytes acumulados y el total.
func (p *ProgressTracker) Add(l ProgressLine) (int64, int64) {
	if _, seen := p.current[l.FormatID]; !seen {
		p.order = append(p.order, l.FormatID)
	}
	p.current[l.FormatID] = l.Downloaded
	if l.Total > 0 {
		p.totals[l.FormatID] = l.Total
	}
	var cur, total int64
	for _, id := range p.order {
		cur += p.current[id]
		total += p.totals[id]
	}
	if total < p.estimate {
		total = p.estimate
	}
	return cur, DisplayTotal(cur, total)
}

// DisplayTotal es el total que se enseña mientras la tarea sigue en marcha.
// Con partes el tamaño es una estimación (media del vídeo) y un tramo con más
// bitrate la supera: antes el total pasaba a ser igual a lo bajado y el panel
// marcaba «1,91 GB / 1,91 GB · 100 %» con la descarga todavía creciendo. A
// partir del 98 % de la estimación el total se mantiene un 2 % por delante: la
// barra se queda en ~98 % sin saltos y el 100 % solo llega al terminar.
func DisplayTotal(cur, total int64) int64 {
	if ahead := cur + cur/50 + 1; ahead > total {
		return ahead
	}
	return total
}

// ErrBotCheck indica que YouTube pide iniciar sesión para demostrar que no es
// un bot. Pasa sobre todo con VPN o IPs compartidas.
var ErrBotCheck = errors.New("YouTube asks to sign in to confirm you are not a bot")

// ErrCookies indica que yt-dlp no pudo leer las cookies del navegador elegido
// (base de datos bloqueada con el navegador abierto, o cifrado de Chrome/Edge
// en Windows que no sabe descifrar).
var ErrCookies = errors.New("could not read browser cookies")

// ExtractError saca el mensaje útil de la salida de error de yt-dlp: la última
// línea que empieza por "ERROR:". Si no hay ninguna, la última línea no vacía.
func ExtractError(stderr string) string {
	lines := strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "ERROR:") {
			msg := strings.TrimSpace(strings.TrimPrefix(l, "ERROR:"))
			// Con partes, yt-dlp solo dice «ffmpeg exited with code N» y el
			// motivo real (p. ej. «Server returned 403 Forbidden») está en
			// las líneas de ffmpeg de más arriba. Se rescata para poder
			// reconocerlo y enseñarlo.
			if strings.HasPrefix(strings.ToLower(msg), "ffmpeg exited with code") {
				if cause := ffmpegCause(lines[:i]); cause != "" {
					return "ffmpeg: " + cause
				}
			}
			return msg
		}
		if last == "" {
			last = l
		}
	}
	return last
}

// probeDiagnostics resume la salida de error de yt-dlp para el registro: las
// líneas WARNING y ERROR (las últimas 8), sin URL largas.
func probeDiagnostics(stderr string) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "WARNING:") || strings.HasPrefix(l, "ERROR:") {
			if i := strings.Index(l, "https://"); i > 0 && len(l)-i > 80 {
				l = l[:i] + "https://…"
			}
			keep = append(keep, l)
		}
	}
	if len(keep) > 8 {
		keep = keep[len(keep)-8:]
	}
	return strings.Join(keep, "\n")
}

// logDetail prepara varias líneas para el detalle de una entrada del
// registro. logbus convierte los saltos de línea en «\n» literal a propósito
// (nadie debe poder partir una línea del registro), así que se unen con « | ».
func logDetail(lines string) string {
	return strings.ReplaceAll(lines, "\n", " | ")
}

// ffmpegCause busca, de abajo arriba, la línea de ffmpeg que explica el fallo.
func ffmpegCause(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		lower := strings.ToLower(l)
		if strings.Contains(lower, "server returned") || strings.Contains(lower, "http error") ||
			strings.Contains(lower, "connection") || strings.Contains(lower, "timed out") {
			// Quita el prefijo «[https @ 0x...]» o «Error opening input:».
			if j := strings.Index(l, "] "); strings.HasPrefix(l, "[") && j > 0 {
				l = l[j+2:]
			}
			l = strings.TrimPrefix(l, "Error opening input: ")
			l = strings.TrimPrefix(l, "Error opening input files: ")
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// ErrForbidden: YouTube rechaza el enlace del vídeo (403). Los enlaces van
// atados a la IP con la que se leyeron las calidades: pasa sobre todo si se
// activa o desactiva la VPN entre «Ver calidades» y la descarga.
var ErrForbidden = errors.New("YouTube refused the video link (403)")

// ErrIPBlocked: YouTube rechaza con 403 la API del reproductor desde la IP
// actual. Pasa con IPs de VPN o de servidores en la nube que YouTube ha
// marcado; ni las cookies ni actualizar yt-dlp lo arreglan.
var ErrIPBlocked = errors.New("YouTube blocks the player API from this IP (403)")

// ipBlocked reconoce en la salida de yt-dlp el 403 de la API del reproductor.
func ipBlocked(stderr string) bool {
	return strings.Contains(strings.ToLower(stderr), "unable to download api page: http error 403")
}

// ClassifyError convierte el mensaje de yt-dlp en un error con centinela
// cuando hay uno reconocible.
func ClassifyError(msg string) error {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "not a bot") || strings.Contains(lower, "sign in to confirm") {
		return ErrBotCheck
	}
	if strings.Contains(lower, "cookie database") || strings.Contains(lower, "cookies database") ||
		strings.Contains(lower, "dpapi") || strings.Contains(lower, "failed to load cookies") ||
		strings.Contains(lower, "cookies from browser") {
		return ErrCookies
	}
	if strings.Contains(lower, "403") && (strings.Contains(lower, "forbidden") || strings.Contains(lower, "http error")) {
		return ErrForbidden
	}
	if msg == "" {
		return errors.New("yt-dlp failed")
	}
	return errors.New(msg)
}
