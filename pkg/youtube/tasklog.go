package youtube

// Registro detallado de cada tarea: todo lo que dicen yt-dlp y ffmpeg, con
// hora, en <datos>/logs/youtube/<id>.log, más las últimas líneas en memoria
// para el panel «Actividad de yt-dlp». Sirve para saber por dónde va una
// descarga (qué formato baja, si está uniendo vídeo y audio, si reconecta) y
// para diagnosticar un fallo sin tener que reproducirlo.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/i18n"
	"tgdown/pkg/logbus"
)

// taskLogRing es cuántas líneas de cada tarea se guardan en memoria.
const taskLogRing = 400

// taskLogMaxBytes acota el archivo de cada tarea: al pasarlo se trunca y se
// empieza de nuevo (un yt-dlp que reconecta mil veces no debe llenar el disco).
const taskLogMaxBytes = 4 << 20

// progressLogEvery es cada cuánto se escribe el avance en la vista Logs.
var progressLogEvery = time.Minute

// TaskLogView es lo que devuelve el panel: las últimas líneas de una tarea.
type TaskLogView struct {
	ID      string   `json:"id"`
	Running bool     `json:"running"`
	Path    string   `json:"path"`
	Lines   []string `json:"lines"`
}

type taskLog struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	written int64
	lines   []string
	running bool
}

type taskLogs struct {
	mu   sync.Mutex
	dir  string
	logs map[string]*taskLog
}

func (t *taskLogs) path(id string) string {
	if t.dir == "" || id == "" || strings.ContainsAny(id, `/\.`) {
		return ""
	}
	return filepath.Join(t.dir, id+".log")
}

// open abre (o reanuda) el registro de una tarea y la marca en marcha.
func (t *taskLogs) open(id string) *taskLog {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.logs == nil {
		t.logs = map[string]*taskLog{}
	}
	l := t.logs[id]
	if l == nil {
		l = &taskLog{path: t.path(id)}
		t.logs[id] = l
	}
	l.mu.Lock()
	l.running = true
	if l.f == nil && l.path != "" {
		if err := os.MkdirAll(t.dir, 0o700); err == nil {
			if f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				l.f = f
				if st, err := f.Stat(); err == nil {
					l.written = st.Size()
				}
			}
		}
	}
	l.mu.Unlock()
	return l
}

// Line añade una línea con hora al archivo y a la memoria.
func (l *taskLog) Line(format string, args ...any) {
	if l == nil {
		return
	}
	text := strings.TrimRight(fmt.Sprintf(format, args...), "\r\n")
	if text == "" {
		return
	}
	line := time.Now().Format("2006-01-02 15:04:05") + "  " + text
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	if len(l.lines) > taskLogRing {
		l.lines = append([]string(nil), l.lines[len(l.lines)-taskLogRing:]...)
	}
	if l.f == nil {
		return
	}
	if l.written > taskLogMaxBytes {
		_ = l.f.Truncate(0)
		_, _ = l.f.Seek(0, io.SeekStart)
		l.written = 0
	}
	n, _ := l.f.WriteString(line + "\n")
	l.written += int64(n)
}

// close marca la tarea como parada y cierra el archivo.
func (l *taskLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running = false
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

// ErrNoTaskLog: no hay registro de esa tarea (nunca arrancó en esta
// instalación o se borró).
var ErrNoTaskLog = errors.New("no log for this download yet")

// view devuelve las últimas n líneas: de memoria si la tarea corrió en esta
// sesión, si no del archivo.
func (t *taskLogs) view(id string, n int) (TaskLogView, error) {
	if n <= 0 || n > taskLogRing {
		n = 200
	}
	v := TaskLogView{ID: id, Path: t.path(id)}
	t.mu.Lock()
	l := t.logs[id]
	t.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		v.Running = l.running
		lines := l.lines
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		v.Lines = append([]string(nil), lines...)
		l.mu.Unlock()
		return v, nil
	}
	if v.Path == "" {
		return v, ErrNoTaskLog
	}
	data, err := os.ReadFile(v.Path)
	if err != nil {
		return v, ErrNoTaskLog
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	v.Lines = lines
	return v, nil
}

// lineWriter parte en líneas lo que escribe un proceso y llama a fn con cada
// una. Corta también en \r: ffmpeg y yt-dlp reescriben la misma línea.
type lineWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' || b == '\r' {
			if w.buf.Len() > 0 {
				w.fn(w.buf.String())
				w.buf.Reset()
			}
			continue
		}
		if w.buf.Len() < 8<<10 {
			w.buf.WriteByte(b)
		}
	}
	return len(p), nil
}

// shortenURLs recorta las URL larguísimas de googlevideo (llevan firmas y
// la IP) para que el registro se pueda leer.
func shortenURLs(line string) string {
	var b strings.Builder
	for {
		i := strings.Index(line, "https://")
		if i < 0 {
			b.WriteString(line)
			return b.String()
		}
		end := strings.IndexAny(line[i:], " \"'")
		if end < 0 {
			end = len(line) - i
		}
		url := line[i : i+end]
		if len(url) > 90 {
			if j := strings.IndexByte(url[len("https://"):], '/'); j >= 0 {
				url = url[:len("https://")+j] + "/…"
			} else {
				url = url[:90] + "…"
			}
		}
		b.WriteString(line[:i])
		b.WriteString(url)
		line = line[i+end:]
	}
}

// phaseOf reconoce las líneas de yt-dlp que marcan un cambio de fase.
func phaseOf(line string) string {
	switch {
	case strings.HasPrefix(line, "[Merger]"):
		return "merge"
	case strings.HasPrefix(line, "[download] Destination:"):
		return "download"
	case strings.Contains(line, "has already been downloaded"):
		return "done"
	}
	return ""
}

// progressSummary es la línea de avance para la vista Logs.
func progressSummary(name string, cur, total int64, speed float64) string {
	totalTxt := "?"
	if total > 0 {
		totalTxt = config.FormatBytes(float64(total))
	}
	return i18n.T("youtube.logProgress", name, config.FormatBytes(float64(cur)), totalTxt,
		config.FormatBytes(speed)+"/s")
}

// TaskLog devuelve las últimas n líneas del registro de una descarga.
func (s *Service) TaskLog(id string, n int) (TaskLogView, error) {
	return s.logs.view(id, n)
}

func infoSource(infoJSON string) string {
	if infoJSON != "" {
		return i18n.T("youtube.tlLinksSaved")
	}
	return i18n.T("youtube.tlLinksFresh")
}

func orNone(s string) string {
	if s == "" {
		return i18n.T("youtube.tlNone")
	}
	return s
}

func rateText(bps int64) string {
	if bps <= 0 {
		return i18n.T("youtube.tlNoLimit")
	}
	return config.FormatBytes(float64(bps)) + "/s"
}

func logPhase(name, phase string) {
	switch phase {
	case "merge":
		logbus.Info(logbus.CatDownloads, i18n.T("youtube.logMerging", name), "")
	}
}
