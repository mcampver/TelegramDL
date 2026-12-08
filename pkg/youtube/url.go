package youtube

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// ErrInvalidURL indica que el texto no es un enlace a un vídeo de YouTube.
var ErrInvalidURL = errors.New("not a YouTube video link")

// videoIDPattern es el formato de los IDs de vídeo de YouTube: 11 caracteres
// del alfabeto base64 para URL.
var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// youtubeHosts son los dominios que se aceptan. Todo lo demás se rechaza: el
// enlace lo pega el usuario (o un cliente remoto con token) y acaba en la línea
// de comandos de yt-dlp, que entiende cientos de sitios. Limitarlo a YouTube
// es lo que el panel promete y evita usar la función para otra cosa.
var youtubeHosts = map[string]bool{
	"youtube.com":              true,
	"www.youtube.com":          true,
	"m.youtube.com":            true,
	"music.youtube.com":        true,
	"youtube-nocookie.com":     true,
	"www.youtube-nocookie.com": true,
	"youtu.be":                 true,
}

// ParseVideoURL extrae el ID de vídeo de un enlace de YouTube. Admite
// watch?v=, youtu.be/, shorts/, live/, embed/ y v/. Devuelve ErrInvalidURL si
// el enlace no es de YouTube o no lleva un ID válido.
func ParseVideoURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrInvalidURL
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ErrInvalidURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", ErrInvalidURL
	}
	host := strings.ToLower(u.Hostname())
	if !youtubeHosts[host] {
		return "", ErrInvalidURL
	}

	var id string
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case host == "youtu.be":
		id = segments[0]
	case len(segments) >= 2 && (segments[0] == "shorts" || segments[0] == "live" || segments[0] == "embed" || segments[0] == "v"):
		id = segments[1]
	default:
		id = u.Query().Get("v")
	}
	if !videoIDPattern.MatchString(id) {
		return "", ErrInvalidURL
	}
	return id, nil
}

// CanonicalURL es el enlace que se le pasa a yt-dlp: siempre el mismo formato,
// construido a partir del ID ya validado. Así nada de lo que pegó el usuario
// (listas, marcas de tiempo, parámetros raros) llega a la línea de comandos.
func CanonicalURL(videoID string) string {
	return "https://www.youtube.com/watch?v=" + videoID
}
