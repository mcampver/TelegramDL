package youtube

import (
	"os"
	"path/filepath"
	"testing"
)

// Regresión: con partes, yt-dlp baja por ffmpeg y no informa de bytes, así
// que el progreso sale de medir el archivo en disco mientras ffmpeg lo tiene
// abierto. En Windows el tamaño que da el listado de la carpeta
// (os.ReadDir + Info) no se actualiza mientras otro manejador escribe, y el
// panel mostraba «0 B/s» y una ETA de días con la descarga avanzando.
// partialSize tiene que ver el tamaño real con el archivo aún abierto.
func TestPartialSizeSeesGrowthWhileFileIsOpen(t *testing.T) {
	dir := t.TempDir()
	base := "video [abc] - parte 1 de 5"
	f, err := os.Create(filepath.Join(dir, base+".webm.part"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Otro archivo que no es de esta tarea no cuenta.
	os.WriteFile(filepath.Join(dir, "otro.webm"), make([]byte, 999), 0o644)

	chunk := make([]byte, 1<<20)
	for i := 1; i <= 3; i++ {
		if _, err := f.Write(chunk); err != nil {
			t.Fatal(err)
		}
		if got, want := partialSize(dir, base), int64(i)<<20; got != want {
			t.Fatalf("after %d MiB written (file still open): partialSize = %d, want %d", i, got, want)
		}
	}
}
