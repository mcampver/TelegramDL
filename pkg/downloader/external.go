package downloader

// Descargas externas: tareas que no salen de Telegram (hoy, YouTube) pero que
// usan la misma cola, persistencia, progreso, pausa y reintento que el resto.
//
// Contrato: un servicio registra un ExternalExecutor para un Source
// ("youtube") y encola DownloadItem con ese Source, ChatID 0 y MessageID 0.
// El motor decide cuándo arranca cada tarea (límite de concurrencia, orden de
// la cola), la cancela por contexto al pausar o cancelar, y fija el estado
// final. El ejecutor solo descarga, informa del progreso y devuelve la ruta.

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/storage"
)

// ErrAlreadyExists la devuelve un ejecutor externo cuando el archivo final ya
// existe y no se pidió sobrescribir. El motor deja la tarea como "duplicate",
// igual que con Telegram.
var ErrAlreadyExists = errDownloadAlreadyExists

// ExternalJob es lo que el motor le pasa al ejecutor en cada arranque.
type ExternalJob struct {
	Item storage.DownloadItem
	// DestDir es la carpeta de destino ya creada (descargas + subcarpeta).
	DestDir string
	// Overwrite es true cuando el usuario reanuda una tarea completada o
	// duplicada: quiere volver a bajarla aunque el archivo exista.
	Overwrite bool
	// RateLimit es el límite de velocidad de Ajustes en bytes/s (0 = sin
	// límite). El motor no puede frenar a un proceso externo bloque a bloque
	// como hace con Telegram, así que se lo pasa al ejecutor.
	RateLimit int64
}

// ExternalProgressFunc recibe los bytes descargados y el total (0 si no se
// conoce), en valores absolutos. Si devuelve un error, el ejecutor debe parar
// y devolverlo: es la reserva de disco que se ha agotado.
type ExternalProgressFunc func(current, total int64) error

// ExternalExecutor ejecuta las descargas de un origen externo.
type ExternalExecutor interface {
	// Execute descarga la tarea y devuelve la ruta del archivo final. Debe
	// terminar en cuanto ctx se cancele (pausa, cancelación, cierre).
	Execute(ctx context.Context, job ExternalJob, progress ExternalProgressFunc) (string, error)
}

// IsExternalItem informa si la descarga no sale de Telegram. Todo mensaje de
// Telegram tiene MessageID positivo, así que ChatID y MessageID a cero es la
// marca de las tareas externas. No depende de que el ejecutor esté ya
// registrado: al arrancar, el motor carga la cola antes de que los servicios
// se registren.
func IsExternalItem(item storage.DownloadItem) bool {
	return item.ChatID == 0 && item.MessageID == 0 && item.Source != ""
}

// RegisterExternalExecutor asocia un ejecutor a un Source y arranca las tareas
// de ese origen que quedaron en cola de la sesión anterior.
func (e *Engine) RegisterExternalExecutor(source string, ex ExternalExecutor) {
	e.mu.Lock()
	if e.externalExecutors == nil {
		e.externalExecutors = make(map[string]ExternalExecutor)
	}
	e.externalExecutors[source] = ex
	var pending []string
	for id, item := range e.downloads {
		if item.Source == source && item.Status == "queued" && IsExternalItem(*item) {
			pending = append(pending, id)
		}
	}
	e.mu.Unlock()
	for _, id := range pending {
		e.launchDownloadJob(id)
	}
}

func (e *Engine) externalExecutor(source string) ExternalExecutor {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.externalExecutors[source]
}

// errNoExternalExecutor sale si una tarea externa llega a ejecutarse sin que
// su servicio esté registrado (por ejemplo, una importada de otra versión).
var errNoExternalExecutor = errors.New("no executor registered for this download source")

// executeExternal es la rama de executeDownload para las tareas externas.
func (e *Engine) executeExternal(ctx context.Context, itemID string, item storage.DownloadItem) error {
	ex := e.externalExecutor(item.Source)
	if ex == nil {
		return errNoExternalExecutor
	}

	e.mu.RLock()
	destination := e.config.DownloadFolder
	overwrite := e.forceDuplicate[itemID]
	rate := e.config.SpeedLimit.Bytes()
	e.mu.RUnlock()
	if sub := SafeRelativePath(item.SubFolder); sub != "" {
		destination = filepath.Join(destination, sub)
	}
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return err
	}
	if err := e.checkDiskReserve(true); err != nil {
		return err
	}

	// El progreso de una descarga reanudada no empieza en cero: el ejecutor
	// informa en absoluto, así que basta con limpiar la velocidad.
	path, err := ex.Execute(ctx, ExternalJob{
		Item:      item,
		DestDir:   destination,
		Overwrite: overwrite,
		RateLimit: rate,
	}, func(current, total int64) error {
		if err := e.checkDiskReserve(false); err != nil {
			return err
		}
		e.onExternalProgress(itemID, current, total)
		return nil
	})
	if err != nil {
		return err
	}

	var size int64
	if st, statErr := os.Stat(path); statErr == nil {
		size = st.Size()
	}
	e.mu.Lock()
	if it, ok := e.downloads[itemID]; ok {
		it.FilePath = path
		it.FileName = filepath.Base(path)
		if size > 0 {
			it.CurrentBytes = size
			it.TotalBytes = size
			it.CurrentStr = config.FormatBytes(float64(size))
			it.TotalStr = it.CurrentStr
		}
	}
	e.mu.Unlock()
	return nil
}

// onExternalProgress es el equivalente de onProgress para valores absolutos:
// los procesos externos dicen "llevo N de M", no "acabo de escribir este
// bloque". Comparte el suavizado de velocidad, la ETA y los ritmos de envío
// al panel y de guardado en SQLite. No registra chunks: la reanudación es
// cosa del ejecutor.
func (e *Engine) onExternalProgress(itemID string, current, total int64) {
	e.mu.Lock()
	item, ok := e.downloads[itemID]
	if !ok || item.Status != "downloading" {
		e.mu.Unlock()
		return
	}
	now := time.Now()
	item.CurrentBytes = current
	if total > 0 {
		item.TotalBytes = total
		item.TotalStr = config.FormatBytes(float64(total))
		item.Progress = math.Min(99.9, float64(current)/float64(total)*100)
	}
	item.CurrentStr = config.FormatBytes(float64(current))
	item.UpdatedAt = float64(now.Unix())

	lastTime := e.lastProgressTimes[itemID]
	lastBytes := e.lastProgressBytes[itemID]
	if !lastTime.IsZero() {
		elapsed := now.Sub(lastTime).Seconds()
		delta := current - lastBytes
		if elapsed > 0 && delta >= 0 {
			const smoothingWindow = 2.0
			alpha := 1 - math.Exp(-elapsed/smoothingWindow)
			speed := e.itemSpeeds[itemID] + alpha*(float64(delta)/elapsed-e.itemSpeeds[itemID])
			e.itemSpeeds[itemID] = speed
			item.Speed = config.FormatBytes(speed) + "/s"
		}
	}
	item.ETA = ""
	if speed := e.itemSpeeds[itemID]; speed > 0 && item.TotalBytes > current {
		item.ETA = formatETA(float64(item.TotalBytes-current) / speed)
	}
	e.lastProgressTimes[itemID] = now
	e.lastProgressBytes[itemID] = current

	lastBroadcast, hasBroadcast := e.lastBroadcastTimes[itemID]
	shouldBroadcast := !hasBroadcast || now.Sub(lastBroadcast) >= 200*time.Millisecond
	if shouldBroadcast {
		e.lastBroadcastTimes[itemID] = now
	}
	lastSave, hasSave := e.lastSaveTimes[itemID]
	shouldSave := !hasSave || now.Sub(lastSave) >= time.Second
	if shouldSave {
		e.lastSaveTimes[itemID] = now
	}
	cp := *item
	e.mu.Unlock()

	if shouldSave && e.storage != nil {
		e.enqueuePersist(cp)
	}
	if shouldBroadcast {
		e.notifyState(cp)
	}
}
