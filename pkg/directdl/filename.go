package directdl

// Nombre del archivo de una descarga directa. Orden de preferencia:
//  1. Content-Disposition del servidor (filename* y luego filename).
//  2. Un parámetro de la URL que lleve el nombre (fn, filename, file, name,
//     title): lo usan las webs de descarga, cuya ruta es un identificador.
//  3. El último tramo de la ruta.
//  4. «descarga».
// Si el nombre no trae extensión, se toma del Content-Type. Siempre se
// sanea con downloader.SanitizeFileName: lo elige un tercero.

import (
	"mime"
	"net/url"
	"path"
	"strings"

	"tgdown/pkg/downloader"
)

var nameParams = []string{"fn", "filename", "file", "name", "title"}

// FileName decide el nombre a partir de la URL y las cabeceras de respuesta.
func FileName(u *url.URL, contentDisposition, contentType string) string {
	name := ""
	if contentDisposition != "" {
		if _, params, err := mime.ParseMediaType(contentDisposition); err == nil {
			// mime decodifica filename* (RFC 5987) y lo deja en "filename".
			name = params["filename"]
		}
	}
	if name == "" && u != nil {
		q := u.Query()
		for _, p := range nameParams {
			if v := strings.TrimSpace(q.Get(p)); v != "" && strings.Contains(v, ".") {
				name = v
				break
			}
		}
	}
	if name == "" && u != nil {
		if seg, err := url.PathUnescape(path.Base(u.EscapedPath())); err == nil && seg != "/" && seg != "." {
			name = seg
		}
	}
	name = strings.TrimSpace(path.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "" || name == "/" || name == "." {
		name = "descarga"
	}
	if path.Ext(name) == "" {
		if mt, _, err := mime.ParseMediaType(contentType); err == nil {
			if ext := extFor(mt); ext != "" {
				name += ext
			}
		}
	}
	return downloader.SanitizeFileName(name)
}

// extFor da una extensión razonable para tipos comunes; mime.ExtensionsByType
// en Windows depende del registro y puede devolver rarezas (.m4v, .jfif).
func extFor(mediaType string) string {
	known := map[string]string{
		"video/mp4": ".mp4", "video/webm": ".webm", "video/x-matroska": ".mkv",
		"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/webm": ".weba",
		"application/zip": ".zip", "application/pdf": ".pdf",
		"image/jpeg": ".jpg", "image/png": ".png",
	}
	if ext, ok := known[mediaType]; ok {
		return ext
	}
	if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
		return exts[0]
	}
	return ""
}

// kindFor clasifica la descarga para el icono del panel.
func kindFor(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".mkv", ".webm", ".avi", ".mov", ".m4v", ".ts":
		return "video"
	case ".mp3", ".m4a", ".opus", ".ogg", ".flac", ".wav", ".weba":
		return "audio"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return "photo"
	}
	return "document"
}
