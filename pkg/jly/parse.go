// Package jly integra el bot @JLySearch_bot en tgdown: lee su chat con la
// sesión de usuario, entiende sus respuestas (listado de la Pyroshell,
// progreso, errores) y le manda comandos y pulsaciones de botones en nombre
// del usuario.
//
// El bot no tiene API: todo lo que sabemos de su formato sale de respuestas
// reales capturadas el 2026-12-08 (ver testdata/). Si el bot cambia sus textos,
// el chat genérico sigue funcionando porque solo muestra lo que llega; lo único
// que deja de reconocerse es el listado estructurado.
package jly

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/gotd/td/tg"
)

// Segment es un trozo del texto de un mensaje. URL va rellena cuando el trozo
// es un enlace (entidad TextURL o URL en claro).
type Segment struct {
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
	Code bool   `json:"code,omitempty"`
	Bold bool   `json:"bold,omitempty"`
}

// entity es la parte de una entidad de Telegram que nos interesa. Offset y
// Length van en unidades UTF-16, como las manda Telegram.
type entity struct {
	Offset, Length int
	URL            string
	Code, Bold     bool
	PlainURL       bool
}

func entitiesOf(msg *tg.Message) []entity {
	var out []entity
	for _, e := range msg.Entities {
		switch v := e.(type) {
		case *tg.MessageEntityTextURL:
			out = append(out, entity{Offset: v.Offset, Length: v.Length, URL: v.URL})
		case *tg.MessageEntityURL:
			out = append(out, entity{Offset: v.Offset, Length: v.Length, PlainURL: true})
		case *tg.MessageEntityCode:
			out = append(out, entity{Offset: v.Offset, Length: v.Length, Code: true})
		case *tg.MessageEntityPre:
			out = append(out, entity{Offset: v.Offset, Length: v.Length, Code: true})
		case *tg.MessageEntityBold:
			out = append(out, entity{Offset: v.Offset, Length: v.Length, Bold: true})
		}
	}
	return out
}

// buildSegments corta text en trozos según las entidades. Las entidades que se
// solapan con una anterior se ignoran: el bot no las anida en lo que usamos.
func buildSegments(text string, ents []entity) []Segment {
	u := utf16.Encode([]rune(text))
	var out []Segment
	pos := 0
	emit := func(from, to int, e *entity) {
		if from >= to {
			return
		}
		seg := Segment{Text: string(utf16.Decode(u[from:to]))}
		if e != nil {
			seg.URL = e.URL
			if e.PlainURL {
				seg.URL = seg.Text
			}
			seg.Code = e.Code
			seg.Bold = e.Bold
		}
		out = append(out, seg)
	}
	for i := range ents {
		e := ents[i]
		start, end := e.Offset, e.Offset+e.Length
		if start < pos || start > len(u) {
			continue
		}
		if end > len(u) {
			end = len(u)
		}
		emit(pos, start, nil)
		emit(start, end, &e)
		pos = end
	}
	emit(pos, len(u), nil)
	return mergeSegments(out)
}

// mergeSegments junta trozos contiguos sin formato para que el panel pinte
// menos nodos.
func mergeSegments(in []Segment) []Segment {
	var out []Segment
	for _, s := range in {
		if n := len(out); n > 0 && s.URL == "" && !s.Code && !s.Bold &&
			out[n-1].URL == "" && !out[n-1].Code && !out[n-1].Bold {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, s)
	}
	return out
}

// Entry es una línea del listado de la Pyroshell: «2 📄 prueba.dat | 1.0MiB».
type Entry struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  string `json:"size,omitempty"`
	URL   string `json:"url,omitempty"`
}

// Listing es la respuesta estructurada de /ls (y de /back, /mv, /rm, /mkdir,
// que responden con el mismo listado).
type Listing struct {
	MessageID int     `json:"message_id"`
	Plan      string  `json:"plan"`
	Time      string  `json:"time"`
	Code      string  `json:"code"`
	Location  string  `json:"location"`
	DirURL    string  `json:"dir_url,omitempty"`
	Entries   []Entry `json:"entries"`
}

var (
	entryLine    = regexp.MustCompile(`^(\d+) (📂|📄) (.+?)(?: \| (.+?))?\s*$`)
	progressLine = regexp.MustCompile(`\[[■□▪▫█░ ]+\]\s*([\d.]+)%`)
)

// parseListing reconoce el listado de la Pyroshell. Devuelve nil si el texto
// no es un listado.
func parseListing(text string, ents []entity) *Listing {
	if !strings.Contains(text, "Localización:") {
		return nil
	}
	l := &Listing{Entries: []Entry{}}
	offset := 0 // en unidades UTF-16
	for _, line := range strings.Split(text, "\n") {
		lineLen := len(utf16.Encode([]rune(line)))
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.Contains(trimmed, "Plan:"):
			l.Plan = strings.TrimSpace(after(trimmed, "Plan:"))
		case strings.Contains(trimmed, "Tiempo:"):
			l.Time = strings.TrimSpace(after(trimmed, "Tiempo:"))
		case strings.Contains(trimmed, "CODE:"):
			code := strings.TrimSpace(after(trimmed, "CODE:"))
			if i := strings.IndexByte(code, ' '); i >= 0 {
				code = code[:i]
			}
			l.Code = code
		case strings.Contains(trimmed, "Localización:"):
			l.Location = strings.TrimSpace(after(trimmed, "Localización:"))
		case strings.Contains(trimmed, "Enlace del directorio"):
			l.DirURL = urlInRange(ents, offset, offset+lineLen)
		default:
			if m := entryLine.FindStringSubmatch(trimmed); m != nil {
				idx, _ := strconv.Atoi(m[1])
				l.Entries = append(l.Entries, Entry{
					Index: idx,
					Name:  m[3],
					IsDir: m[2] == "📂",
					Size:  strings.TrimSpace(m[4]),
					URL:   urlInRange(ents, offset, offset+lineLen),
				})
			}
		}
		offset += lineLen + 1 // +1 por el salto de línea
	}
	return l
}

func after(s, sep string) string {
	if i := strings.Index(s, sep); i >= 0 {
		return s[i+len(sep):]
	}
	return ""
}

func urlInRange(ents []entity, from, to int) string {
	for _, e := range ents {
		if e.URL != "" && e.Offset >= from && e.Offset < to {
			return e.URL
		}
	}
	return ""
}

// classify pone una etiqueta al mensaje para que el panel lo pinte distinto.
// Devuelve también el porcentaje cuando es un mensaje de progreso.
func classify(text string, listing *Listing) (string, float64) {
	switch {
	case listing != nil:
		return KindListing, 0
	case strings.Contains(text, "#error") || strings.HasPrefix(text, "❌"):
		return KindError, 0
	case strings.Contains(text, "Task has been Completed") || strings.Contains(text, "#done") || strings.Contains(text, "#ok"):
		return KindDone, 0
	}
	if m := progressLine.FindStringSubmatch(text); m != nil {
		pct, _ := strconv.ParseFloat(m[1], 64)
		return KindProgress, pct
	}
	return KindText, 0
}

// Tipos de mensaje que entiende el panel.
const (
	KindText     = "text"
	KindListing  = "listing"
	KindError    = "error"
	KindDone     = "done"
	KindProgress = "progress"
)

// isTaskCompleted indica el cierre de una subida a Telegram: después de este
// mensaje el bot ya no manda más archivos de esa tarea.
func isTaskCompleted(text string) bool {
	return strings.Contains(text, "Task has been Completed")
}
