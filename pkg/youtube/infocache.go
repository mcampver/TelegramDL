package youtube

// Caché en disco del JSON de `yt-dlp -J`.
//
// Cada vez que yt-dlp arranca con un enlace vuelve a preguntar a YouTube por
// el vídeo, y YouTube trata las ráfagas de esas consultas como un bot («Sign in
// to confirm you're not a bot»). Un vídeo en 5 partes eran 6 consultas en
// pocos segundos (la de «Ver calidades» y una por parte, tres a la vez). Con
// esta caché solo se pregunta una vez: las partes arrancan con
// --load-info-json y van directas a descargar.
//
// Las URL de los formatos que trae el JSON caducan a las ~6 horas, así que el
// archivo solo se usa durante infoMaxAge. Si aun así una descarga con el JSON
// guardado recibe un 403, se borra y el reintento vuelve a preguntar.

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// infoMaxAge es cuánto se reutiliza el JSON guardado: por debajo de las ~6 h
// que tardan en caducar las URL de YouTube.
const infoMaxAge = 5 * time.Hour

// infoPruneAge es la antigüedad a partir de la que se borran los JSON viejos.
const infoPruneAge = 24 * time.Hour

func (s *Service) infoPath(videoID string) string {
	if s.cacheDir == "" || !videoIDPattern.MatchString(videoID) {
		return ""
	}
	return filepath.Join(s.cacheDir, videoID+".info.json")
}

// saveInfo guarda el JSON de un vídeo (escritura atómica) y de paso borra los
// que ya no sirven.
func (s *Service) saveInfo(videoID string, data []byte) {
	path := s.infoPath(videoID)
	if path == "" || len(data) == 0 {
		return
	}
	if err := os.MkdirAll(s.cacheDir, 0o700); err != nil {
		return
	}
	s.pruneInfo()
	tmp, err := os.CreateTemp(s.cacheDir, videoID+"-*.tmp")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return
	}
	_ = os.Remove(path) // en Windows Rename no sobrescribe
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
	}
}

// freshInfo devuelve la ruta del JSON guardado si existe y aún vale.
func (s *Service) freshInfo(videoID string) string {
	path := s.infoPath(videoID)
	if path == "" {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() == 0 || time.Since(st.ModTime()) > infoMaxAge {
		return ""
	}
	return path
}

// dropInfo borra el JSON guardado de un vídeo.
func (s *Service) dropInfo(videoID string) {
	if path := s.infoPath(videoID); path != "" {
		_ = os.Remove(path)
	}
	s.mu.Lock()
	delete(s.cache, videoID)
	s.mu.Unlock()
}

func (s *Service) pruneInfo() {
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > infoPruneAge {
			_ = os.Remove(filepath.Join(s.cacheDir, e.Name()))
		}
	}
}

// looksExpired reconoce los fallos típicos de una URL de formato caducada.
func looksExpired(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "http error 403") || strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "http error 410") || strings.Contains(lower, "expired")
}
