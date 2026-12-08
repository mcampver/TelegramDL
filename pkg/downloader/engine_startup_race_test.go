package downloader

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/storage"
	"tgdown/pkg/telegram"
)

// Reproduce el cierre de la app al arrancar con muchas descargas en cola
// ("fatal error: concurrent map read and map write" en resolveItemMetadata).
// NewEngine metía cada descarga guardada en e.downloads sin candado y, en el
// mismo bucle, lanzaba el job de las que estaban en cola; ese job lee el mapa
// mientras el bucle sigue escribiendo las siguientes. Con -race se detecta
// siempre; sin -race el runtime lo detecta a veces y mata el proceso.
func TestNewEngineLoadsQueuedDownloadsWithoutRace(t *testing.T) {
	st, err := storage.NewStorage(filepath.Join(t.TempDir(), "startup.db"))
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const n = 300
	for i := 0; i < n; i++ {
		item := storage.DownloadItem{
			ID:        fmt.Sprintf("q%d", i),
			ChatID:    10,
			MessageID: int64(i + 1),
			// Sin nombre real: el job pasa por resolveItemMetadata.
			FileName: fmt.Sprintf("mensaje_%d", i+1),
			Status:   "queued",
			Source:   "manual",
		}
		if err := st.SaveDownload(item); err != nil {
			t.Fatalf("SaveDownload: %v", err)
		}
	}

	cm := telegram.NewClientManager()
	// Cliente con forma válida que nunca conecta: los jobs esperan en
	// WaitReady hasta el Shutdown.
	if err := cm.InitClient("1234567", "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("InitClient: %v", err)
	}
	t.Cleanup(cm.Stop)

	cfg := config.DefaultConfig()
	cfg.DownloadFolder = t.TempDir()
	eng := NewEngine(cm, st, cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = eng.Shutdown(ctx)
	})

	if got := len(eng.GetDownloads()); got != n {
		t.Fatalf("loaded %d downloads, want %d", got, n)
	}
	for i := 0; i < n; i++ {
		if s := eng.statusOf(fmt.Sprintf("q%d", i)); s != "queued" && s != "downloading" {
			t.Fatalf("q%d status %q", i, s)
		}
	}
}
