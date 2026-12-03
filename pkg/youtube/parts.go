package youtube

// Reparto de un vídeo en partes por tiempo. Cada parte se descarga con
// `yt-dlp --download-sections` y queda como un archivo reproducible por sí
// solo. El usuario elige el tamaño aproximado de cada parte; como el bitrate
// de un vídeo no es constante, el corte se hace por duración (todas las partes
// duran lo mismo) y el tamaño de cada una es una estimación.

import (
	"errors"
	"fmt"
	"math"
	"strconv"
)

// MaxParts limita cuántas partes puede generar una sola descarga. Además de
// proteger la cola (cada parte es una tarea), por debajo de unos segundos por
// parte los cortes en fotogramas clave empiezan a solaparse.
const MaxParts = 200

// MinPartSeconds es la duración mínima de una parte.
const MinPartSeconds = 10.0

// Part es un tramo del vídeo.
type Part struct {
	Index    int     `json:"index"` // 1..Count
	Count    int     `json:"count"`
	Start    float64 `json:"start"` // segundos
	End      float64 `json:"end"`   // segundos
	EstBytes int64   `json:"est_bytes"`
}

var (
	// ErrUnknownDuration impide partir un vídeo cuya duración no se conoce.
	ErrUnknownDuration = errors.New("video duration is unknown")
	// ErrUnknownSize impide calcular partes por tamaño sin tamaño estimado.
	ErrUnknownSize = errors.New("video size is unknown")
	// ErrInvalidPartSize indica un tamaño de parte no positivo.
	ErrInvalidPartSize = errors.New("part size must be positive")
)

// PlanParts reparte un vídeo de duration segundos y totalBytes bytes en
// partes de unos partBytes bytes. Devuelve al menos una parte.
//
// El número de partes es ceil(totalBytes/partBytes), acotado por MaxParts y
// por MinPartSeconds. Todas duran lo mismo salvo la última, que acaba
// exactamente en duration para no perder la cola por redondeos.
func PlanParts(duration float64, totalBytes, partBytes int64) ([]Part, error) {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return nil, ErrUnknownDuration
	}
	if totalBytes <= 0 {
		return nil, ErrUnknownSize
	}
	if partBytes <= 0 {
		return nil, ErrInvalidPartSize
	}

	count := int((totalBytes + partBytes - 1) / partBytes)
	if maxBySeconds := int(duration / MinPartSeconds); count > maxBySeconds {
		count = maxBySeconds
	}
	if count > MaxParts {
		count = MaxParts
	}
	if count < 1 {
		count = 1
	}

	step := duration / float64(count)
	parts := make([]Part, count)
	var assigned int64
	for i := 0; i < count; i++ {
		start := roundMillis(step * float64(i))
		end := roundMillis(step * float64(i+1))
		if i == count-1 {
			end = duration
		}
		est := int64(math.Round(float64(totalBytes) * (end - start) / duration))
		if i == count-1 {
			// La última se lleva el resto para que la suma cuadre exacta.
			est = totalBytes - assigned
		}
		assigned += est
		parts[i] = Part{Index: i + 1, Count: count, Start: start, End: end, EstBytes: est}
	}
	return parts, nil
}

func roundMillis(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// SectionArg es el valor de --download-sections para una parte: "*S-E" con
// segundos y tres decimales. La última parte termina en "inf" para que un
// redondeo en la duración nunca deje fuera el último segundo.
func (p Part) SectionArg() string {
	end := strconv.FormatFloat(p.End, 'f', 3, 64)
	if p.Index == p.Count {
		end = "inf"
	}
	return fmt.Sprintf("*%s-%s", strconv.FormatFloat(p.Start, 'f', 3, 64), end)
}
