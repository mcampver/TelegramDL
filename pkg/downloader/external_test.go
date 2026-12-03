package downloader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"tgdown/pkg/config"
	"tgdown/pkg/storage"
)

// fakeExecutor simula un servicio externo: escribe un archivo por tarea y
// puede fallar las veces que se le diga para un ID concreto.
type fakeExecutor struct {
	mu       sync.Mutex
	calls    map[string]int
	failLeft map[string]int
	block    map[string]chan struct{}
}

func newFakeExecutor() *fakeExecutor {
	return &fakeExecutor{calls: map[string]int{}, failLeft: map[string]int{}, block: map[string]chan struct{}{}}
}

type permErr struct{}

func (permErr) Error() string   { return "private video" }
func (permErr) Permanent() bool { return true }

func (f *fakeExecutor) Execute(ctx context.Context, job ExternalJob, progress ExternalProgressFunc) (string, error) {
	f.mu.Lock()
	f.calls[job.Item.ID]++
	fail := f.failLeft[job.Item.ID] > 0
	if fail {
		f.failLeft[job.Item.ID]--
	}
	block := f.block[job.Item.ID]
	f.mu.Unlock()

	if err := progress(50, 100); err != nil {
		return "", err
	}
	if block != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-block:
		}
	}
	if fail {
		return "", permErr{}
	}
	path := filepath.Join(job.DestDir, job.Item.FileName)
	if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func (f *fakeExecutor) callCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[id]
}

func waitStatus(t *testing.T, eng *Engine, id, want string) storage.DownloadItem {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if it, ok := eng.GetItem(id); ok && it.Status == want {
			return *it
		}
		time.Sleep(10 * time.Millisecond)
	}
	it, _ := eng.GetItem(id)
	t.Fatalf("item %s: want status %q, got %+v", id, want, it)
	return storage.DownloadItem{}
}

func newExternalEngine(t *testing.T) *Engine {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DownloadFolder = t.TempDir()
	cfg.MaxConcurrentDownloads = 3
	cfg.MinFreeSpace = config.SpeedLimit{}
	return NewEngine(nil, nil, cfg)
}

// Cada parte es una tarea independiente: si una falla, las demás terminan;
// reanudar la fallida la vuelve a ejecutar solo a ella y las completadas no
// se tocan.
func TestExternalPartsFailAndResumeIndependently(t *testing.T) {
	eng := newExternalEngine(t)
	ex := newFakeExecutor()
	ex.failLeft["p2"] = 1 // error permanente: sin reintento automático
	eng.RegisterExternalExecutor("youtube", ex)

	for _, id := range []string{"p1", "p2", "p3"} {
		got := eng.QueueItem(storage.DownloadItem{ID: id, JobID: "job", FileName: id + ".mp4", Source: "youtube", SubFolder: "YouTube/Video"})
		if got != id {
			t.Fatalf("QueueItem(%s) = %q: external items must not dedupe on chat 0:0", id, got)
		}
	}

	p1 := waitStatus(t, eng, "p1", "completed")
	waitStatus(t, eng, "p3", "completed")
	failed := waitStatus(t, eng, "p2", "failed")
	if failed.Error != "private video" {
		t.Fatalf("failed part error = %q", failed.Error)
	}
	if want := filepath.Join(eng.config.DownloadFolder, "YouTube", "Video", "p1.mp4"); p1.FilePath != want {
		t.Fatalf("FilePath = %q, want %q", p1.FilePath, want)
	}
	if p1.CurrentBytes != 10 || p1.TotalBytes != 10 || p1.Progress != 100 {
		t.Fatalf("completed part should report the real file size: %+v", p1)
	}
	if ex.callCount("p2") != 1 {
		t.Fatalf("permanent error must not be retried, calls = %d", ex.callCount("p2"))
	}

	if err := eng.ResumeDownload(context.Background(), "p2"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, "p2", "completed")
	if ex.callCount("p1") != 1 || ex.callCount("p3") != 1 || ex.callCount("p2") != 2 {
		t.Fatalf("calls p1=%d p2=%d p3=%d, want 1/2/1", ex.callCount("p1"), ex.callCount("p2"), ex.callCount("p3"))
	}
}

// Pausar una parte cancela su contexto (el proceso externo muere) y la deja
// en pausa; reanudarla la relanza. Las otras siguen a lo suyo.
func TestExternalPartPauseAndResume(t *testing.T) {
	eng := newExternalEngine(t)
	ex := newFakeExecutor()
	release := make(chan struct{})
	ex.block["p1"] = release
	eng.RegisterExternalExecutor("youtube", ex)

	eng.QueueItem(storage.DownloadItem{ID: "p1", FileName: "p1.mp4", Source: "youtube"})
	eng.QueueItem(storage.DownloadItem{ID: "p2", FileName: "p2.mp4", Source: "youtube"})

	running := waitStatus(t, eng, "p1", "downloading")
	_ = running
	// El progreso absoluto llega al panel.
	deadline := time.Now().Add(2 * time.Second)
	for {
		it, _ := eng.GetItem("p1")
		if it.CurrentBytes == 50 && it.TotalBytes == 100 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("progress not applied: %+v", it)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := eng.PauseDownload("p1"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, "p1", "paused")
	waitStatus(t, eng, "p2", "completed")

	close(release)
	if err := eng.ResumeDownload(context.Background(), "p1"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, "p1", "completed")
	if ex.callCount("p1") != 2 {
		t.Fatalf("p1 calls = %d, want 2", ex.callCount("p1"))
	}
}

// Las tareas externas guardadas como "queued" no arrancan al cargar el motor
// (todavía no hay ejecutor) sino al registrarse su servicio.
func TestExternalQueuedItemsWaitForExecutor(t *testing.T) {
	st, err := storage.NewStorage(filepath.Join(t.TempDir(), "ext.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveDownload(storage.DownloadItem{ID: "saved", FileName: "saved.mp4", Source: "youtube", Status: "downloading"}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.DownloadFolder = t.TempDir()
	cfg.MinFreeSpace = config.SpeedLimit{}
	eng := NewEngine(nil, st, cfg)
	defer eng.Shutdown(context.Background())

	time.Sleep(100 * time.Millisecond)
	if it, _ := eng.GetItem("saved"); it.Status != "queued" {
		t.Fatalf("without executor the item must stay queued, got %q", it.Status)
	}
	ex := newFakeExecutor()
	eng.RegisterExternalExecutor("youtube", ex)
	waitStatus(t, eng, "saved", "completed")
}

// Una tarea externa sin ejecutor registrado (p. ej. importada) falla con un
// error claro y sin reintentos, en vez de ir a buscar un mensaje 0 a Telegram.
func TestExternalWithoutExecutorFails(t *testing.T) {
	eng := newExternalEngine(t)
	eng.RegisterExternalExecutor("other", newFakeExecutor())
	eng.QueueItem(storage.DownloadItem{ID: "x", FileName: "x.mp4", Source: "youtube"})
	it := waitStatus(t, eng, "x", "failed")
	if it.Error != errNoExternalExecutor.Error() {
		t.Fatalf("error = %q", it.Error)
	}
	if !errors.Is(errNoExternalExecutor, errNoExternalExecutor) || isRetryableDownloadError(errNoExternalExecutor) {
		t.Fatal("missing executor must not be retryable")
	}
}

func TestIsExternalItem(t *testing.T) {
	cases := []struct {
		item storage.DownloadItem
		want bool
	}{
		{storage.DownloadItem{Source: "youtube"}, true},
		{storage.DownloadItem{Source: "youtube", ChatID: 1, MessageID: 2}, false},
		{storage.DownloadItem{Source: "link", ChatID: 1, MessageID: 2}, false},
		{storage.DownloadItem{}, false},
	}
	for _, c := range cases {
		if got := IsExternalItem(c.item); got != c.want {
			t.Errorf("IsExternalItem(%+v) = %v", c.item, got)
		}
	}
}
