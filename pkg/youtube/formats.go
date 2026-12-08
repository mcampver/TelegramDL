package youtube

// Parseo de la salida JSON de `yt-dlp -J` y construcción de las calidades que
// se ofrecen en el panel. Todo es determinista: entra el JSON, salen las
// opciones. No hay red ni procesos aquí, para poder probarlo con fixtures.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// rawFormat es un formato tal y como lo describe yt-dlp. Solo se leen los
// campos que se usan.
type rawFormat struct {
	FormatID       string   `json:"format_id"`
	Ext            string   `json:"ext"`
	VCodec         string   `json:"vcodec"`
	ACodec         string   `json:"acodec"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	FPS            float64  `json:"fps"`
	Filesize       int64    `json:"filesize"`
	FilesizeApprox int64    `json:"filesize_approx"`
	TBR            float64  `json:"tbr"`
	ABR            float64  `json:"abr"`
	Protocol       string   `json:"protocol"`
	DynamicRange   string   `json:"dynamic_range"`
	FormatNote     string   `json:"format_note"`
	Language       *string  `json:"language"`
	LanguagePref   *float64 `json:"language_preference"`
}

type rawInfo struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Uploader   string      `json:"uploader"`
	Channel    string      `json:"channel"`
	Duration   float64     `json:"duration"`
	Thumbnail  string      `json:"thumbnail"`
	IsLive     bool        `json:"is_live"`
	LiveStatus string      `json:"live_status"`
	Type       string      `json:"_type"`
	Formats    []rawFormat `json:"formats"`
}

// Option es una calidad elegible en el panel. FormatID es el selector que se
// le pasa a yt-dlp con -f: un formato suelto ("18") o vídeo+audio ("137+140").
type Option struct {
	FormatID    string  `json:"format_id"`
	Container   string  `json:"container"`
	Height      int     `json:"height"`
	Width       int     `json:"width"`
	FPS         int     `json:"fps"`
	VCodec      string  `json:"vcodec"`
	ACodec      string  `json:"acodec"`
	HDR         bool    `json:"hdr"`
	AudioOnly   bool    `json:"audio_only"`
	Size        int64   `json:"size"`
	SizeApprox  bool    `json:"size_approx"`
	NeedsMerge  bool    `json:"needs_merge"`
	BitrateKbps float64 `json:"bitrate_kbps"`
}

// VideoInfo es lo que el panel necesita para mostrar el vídeo y sus calidades.
type VideoInfo struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Uploader  string   `json:"uploader"`
	Duration  float64  `json:"duration"`
	Thumbnail string   `json:"thumbnail"`
	Options   []Option `json:"options"`
	// Limited: YouTube solo dio formatos combinados de 360p o menos (sin
	// vídeo y audio por separado). Pasa cuando YouTube retiene las calidades
	// altas a la conexión o la sesión usada; el panel lo explica.
	Limited bool `json:"limited"`
	// Warnings son los avisos de yt-dlp al leer las calidades.
	Warnings []string `json:"warnings,omitempty"`
}

// ErrNoFormats indica que yt-dlp no devolvió ningún formato descargable.
var ErrNoFormats = errors.New("no downloadable formats")

// ErrLive indica que el enlace es una emisión en directo, que no se puede
// partir ni tiene tamaño.
var ErrLive = errors.New("live streams are not supported")

// ParseInfo interpreta la salida de `yt-dlp -J` y construye las opciones.
func ParseInfo(data []byte) (VideoInfo, error) {
	var raw rawInfo
	if err := json.Unmarshal(data, &raw); err != nil {
		return VideoInfo{}, fmt.Errorf("invalid yt-dlp JSON: %w", err)
	}
	if raw.Type == "playlist" {
		return VideoInfo{}, ErrInvalidURL
	}
	if raw.IsLive || raw.LiveStatus == "is_live" || raw.LiveStatus == "is_upcoming" {
		return VideoInfo{}, ErrLive
	}
	info := VideoInfo{
		ID:        raw.ID,
		Title:     strings.TrimSpace(raw.Title),
		Uploader:  firstNonEmpty(raw.Uploader, raw.Channel),
		Duration:  raw.Duration,
		Thumbnail: raw.Thumbnail,
	}
	info.Options = BuildOptions(raw.Formats, raw.Duration)
	if len(info.Options) == 0 {
		return info, ErrNoFormats
	}
	info.Limited = isLimited(info.Options)
	return info, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasVideo(f rawFormat) bool { return f.VCodec != "" && f.VCodec != "none" }
func hasAudio(f rawFormat) bool { return f.ACodec != "" && f.ACodec != "none" }

// usable descarta lo que no es un medio: storyboards (mhtml), formatos sin
// códec conocido y los que no tienen ni vídeo ni audio.
func usable(f rawFormat) bool {
	if f.FormatID == "" || f.Ext == "mhtml" || strings.HasPrefix(f.FormatID, "sb") {
		return false
	}
	return hasVideo(f) || hasAudio(f)
}

// estimatedSize devuelve el tamaño del formato y si es una estimación. Si
// yt-dlp no da ni filesize ni filesize_approx, se calcula con el bitrate.
func estimatedSize(f rawFormat, duration float64) (int64, bool) {
	if f.Filesize > 0 {
		return f.Filesize, false
	}
	if f.FilesizeApprox > 0 {
		return f.FilesizeApprox, true
	}
	if f.TBR > 0 && duration > 0 {
		return int64(math.Round(f.TBR * 1000 / 8 * duration)), true
	}
	return 0, true
}

// audioScore ordena las pistas de audio: más bitrate es mejor, y la pista
// original gana a los doblajes (yt-dlp le da más language_preference).
func audioScore(f rawFormat) float64 {
	score := f.ABR
	if score == 0 {
		score = f.TBR
	}
	if f.LanguagePref != nil {
		score += *f.LanguagePref * 10000
	}
	if strings.Contains(strings.ToLower(f.FormatID), "drc") {
		// Las pistas con compresión de rango dinámico suenan peor.
		score -= 1
	}
	if strings.HasPrefix(f.Protocol, "m3u8") {
		score -= hlsPenalty
	}
	return score
}

// bestAudio elige la mejor pista de audio solo para cada contenedor.
func bestAudio(formats []rawFormat, ext string) (rawFormat, bool) {
	var best rawFormat
	found := false
	for _, f := range formats {
		if !usable(f) || hasVideo(f) || !hasAudio(f) {
			continue
		}
		if ext != "" && f.Ext != ext {
			continue
		}
		if !found || audioScore(f) > audioScore(best) {
			best = f
			found = true
		}
	}
	return best, found
}

// hlsPenalty hace que, a igual calidad visible, un formato HTTPS gane siempre
// a uno HLS aunque este tenga algo más de bitrate: el HTTPS se reanuda con
// --continue y su tamaño es conocido.
const hlsPenalty = 1e6

// videoScore ordena los formatos de vídeo con la misma calidad visible:
// primero los HTTPS, y entre ellos el de mayor bitrate.
func videoScore(f rawFormat) float64 {
	score := f.TBR
	if strings.HasPrefix(f.Protocol, "m3u8") {
		score -= hlsPenalty
	}
	if f.Filesize > 0 {
		score += 0.25
	}
	return score
}

// BuildOptions agrupa los formatos de yt-dlp en las calidades que se ofrecen:
//   - una por resolución, fps, HDR y contenedor (mp4/webm), con su mejor
//     audio compatible ya emparejado;
//   - los formatos que ya traen vídeo y audio juntos, si no hay uno mejor de
//     la misma calidad;
//   - el mejor audio solo en m4a y en webm (opus).
//
// El orden es de mayor a menor calidad, con el audio al final.
func BuildOptions(formats []rawFormat, duration float64) []Option {
	audioM4A, hasM4A := bestAudio(formats, "m4a")
	audioWebm, hasWebm := bestAudio(formats, "webm")
	audioAny, hasAny := bestAudio(formats, "")

	type key struct {
		height    int
		fps       int
		hdr       bool
		container string
	}
	chosen := map[key]rawFormat{}
	muxed := map[key]rawFormat{}

	for _, f := range formats {
		if !usable(f) || !hasVideo(f) || f.Height <= 0 {
			continue
		}
		container := f.Ext
		if container != "mp4" && container != "webm" {
			container = "mkv"
		}
		k := key{
			height:    f.Height,
			fps:       int(math.Round(f.FPS)),
			hdr:       f.DynamicRange != "" && f.DynamicRange != "SDR",
			container: container,
		}
		target := chosen
		if hasAudio(f) {
			target = muxed
		}
		if prev, ok := target[k]; !ok || videoScore(f) > videoScore(prev) {
			target[k] = f
		}
	}

	options := make([]Option, 0, len(chosen)+len(muxed)+2)
	for k, v := range chosen {
		var audio rawFormat
		var ok bool
		container := k.container
		switch container {
		case "mp4":
			audio, ok = audioM4A, hasM4A
		case "webm":
			audio, ok = audioWebm, hasWebm
		}
		if !ok {
			audio, ok = audioAny, hasAny
			container = "mkv"
		}
		vSize, vApprox := estimatedSize(v, duration)
		opt := Option{
			FormatID:    v.FormatID,
			Container:   container,
			Height:      v.Height,
			Width:       v.Width,
			FPS:         k.fps,
			VCodec:      shortCodec(v.VCodec),
			HDR:         k.hdr,
			Size:        vSize,
			SizeApprox:  vApprox,
			BitrateKbps: v.TBR,
		}
		if ok {
			aSize, aApprox := estimatedSize(audio, duration)
			opt.FormatID = v.FormatID + "+" + audio.FormatID
			opt.ACodec = shortCodec(audio.ACodec)
			opt.Size += aSize
			opt.SizeApprox = opt.SizeApprox || aApprox
			opt.NeedsMerge = true
			opt.BitrateKbps += audio.TBR
		}
		options = append(options, opt)
	}
	for k, v := range muxed {
		// Los combinados por HTTPS (el 360p "18") se ofrecen siempre: son lo
		// único que se puede bajar sin ffmpeg. Los HLS combinados solo si no
		// hay ya una opción separada de la misma calidad, que es mejor.
		if _, dup := chosen[k]; dup && strings.HasPrefix(v.Protocol, "m3u8") {
			continue
		}
		size, approx := estimatedSize(v, duration)
		options = append(options, Option{
			FormatID:    v.FormatID,
			Container:   k.container,
			Height:      v.Height,
			Width:       v.Width,
			FPS:         k.fps,
			VCodec:      shortCodec(v.VCodec),
			ACodec:      shortCodec(v.ACodec),
			HDR:         k.hdr,
			Size:        size,
			SizeApprox:  approx,
			BitrateKbps: v.TBR,
		})
	}
	for _, a := range []struct {
		f  rawFormat
		ok bool
	}{{audioM4A, hasM4A}, {audioWebm, hasWebm}} {
		if !a.ok {
			continue
		}
		size, approx := estimatedSize(a.f, duration)
		options = append(options, Option{
			FormatID:    a.f.FormatID,
			Container:   a.f.Ext,
			ACodec:      shortCodec(a.f.ACodec),
			AudioOnly:   true,
			Size:        size,
			SizeApprox:  approx,
			BitrateKbps: firstPositive(a.f.ABR, a.f.TBR),
		})
	}

	sort.SliceStable(options, func(i, j int) bool {
		a, b := options[i], options[j]
		if a.AudioOnly != b.AudioOnly {
			return !a.AudioOnly
		}
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		if a.FPS != b.FPS {
			return a.FPS > b.FPS
		}
		if a.HDR != b.HDR {
			return a.HDR
		}
		if a.Container != b.Container {
			return containerRank(a.Container) < containerRank(b.Container)
		}
		// A igual calidad, primero la de pistas separadas (la combinada "18"
		// queda como alternativa para quien no tiene ffmpeg).
		if a.NeedsMerge != b.NeedsMerge {
			return a.NeedsMerge
		}
		return a.BitrateKbps > b.BitrateKbps
	})
	return options
}

func firstPositive(values ...float64) float64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func containerRank(c string) int {
	switch c {
	case "mp4", "m4a":
		return 0
	case "webm":
		return 1
	default:
		return 2
	}
}

// shortCodec reduce "avc1.640028" a "avc1" y "mp4a.40.2" a "mp4a".
func shortCodec(codec string) string {
	codec = strings.TrimSpace(codec)
	if i := strings.IndexByte(codec, '.'); i > 0 {
		return codec[:i]
	}
	return codec
}

// isLimited: ninguna opción de vídeo separada y nada por encima de 360p.
func isLimited(opts []Option) bool {
	for _, o := range opts {
		if o.AudioOnly {
			continue
		}
		if o.NeedsMerge || o.Height > 360 {
			return false
		}
	}
	return true
}

// FindOption busca una opción por su selector de formato.
func (v VideoInfo) FindOption(formatID string) (Option, bool) {
	for _, o := range v.Options {
		if o.FormatID == formatID {
			return o, true
		}
	}
	return Option{}, false
}
