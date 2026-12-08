package youtube

// Localización e instalación de los ejecutables externos: yt-dlp (obligatorio),
// ffmpeg (para unir vídeo+audio y cortar partes) y un runtime de JavaScript
// (YouTube exige resolver un desafío JS para ver casi todos los formatos).
//
// Rutas: primero la carpeta gestionada por la app (<datos>/bin) y después el
// PATH. No hay ajuste para escribir una ruta a mano a propósito: los ajustes se
// pueden cambiar por la API remota y una ruta libre convertiría eso en
// "ejecuta este .exe". La instalación solo descarga del release oficial de
// yt-dlp en GitHub y verifica el SHA-256 publicado.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Binaries describe lo que hay instalado.
type Binaries struct {
	YtDlp        string `json:"ytdlp_path"`
	YtDlpVersion string `json:"ytdlp_version"`
	YtDlpManaged bool   `json:"ytdlp_managed"`
	FFmpeg       string `json:"ffmpeg_path"`
	JSRuntime    string `json:"js_runtime"`
}

// Ready informa si se puede descargar.
func (b Binaries) Ready() bool { return b.YtDlp != "" }

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// ytdlpAsset es el nombre del ejecutable oficial de cada sistema en el release.
func ytdlpAsset() string {
	switch runtime.GOOS {
	case "windows":
		return "yt-dlp.exe"
	case "darwin":
		return "yt-dlp_macos"
	default:
		return "yt-dlp_linux"
	}
}

// releaseBase es la URL del último release oficial. Es una variable para que
// los tests puedan apuntarla a un servidor local.
var releaseBase = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"

// lookPath es exec.LookPath; los tests lo sustituyen.
var lookPath = exec.LookPath

// locate busca un ejecutable en la carpeta gestionada y luego en el PATH.
func locate(binDir, name string) (path string, managed bool) {
	if binDir != "" {
		p := filepath.Join(binDir, exeName(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p, true
		}
	}
	if p, err := lookPath(name); err == nil {
		return p, false
	}
	return "", false
}

// detectJSRuntime elige el runtime de JavaScript. yt-dlp usa deno por defecto,
// así que si hay deno no hace falta decir nada; si no, se habilita el primero
// que haya de node o bun.
func detectJSRuntime(binDir string) (flag string, name string) {
	if p, _ := locate(binDir, "deno"); p != "" {
		return "", "deno"
	}
	for _, rt := range []string{"node", "bun"} {
		if p, _ := locate(binDir, rt); p != "" {
			return rt + ":" + p, rt
		}
	}
	return "", ""
}

// Detect devuelve lo que hay instalado. No ejecuta nada salvo
// `yt-dlp --version` (con un tiempo máximo) para mostrar la versión.
func Detect(ctx context.Context, binDir string) Binaries {
	var b Binaries
	b.YtDlp, b.YtDlpManaged = locate(binDir, "yt-dlp")
	b.FFmpeg, _ = locate(binDir, "ffmpeg")
	_, b.JSRuntime = detectJSRuntime(binDir)
	if b.YtDlp != "" {
		vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(vctx, b.YtDlp, "--version")
		hideWindow(cmd)
		if out, err := cmd.Output(); err == nil {
			b.YtDlpVersion = strings.TrimSpace(string(out))
		}
	}
	return b
}

// ErrChecksum indica que el ejecutable descargado no coincide con el SHA-256
// publicado en el release.
var ErrChecksum = errors.New("yt-dlp checksum mismatch")

// Install descarga el último yt-dlp oficial a binDir, comprueba su SHA-256
// contra SHA2-256SUMS del mismo release y lo deja en su sitio. Si ya había
// uno gestionado, lo sustituye (es la forma de actualizarlo).
func Install(ctx context.Context, client *http.Client, binDir string) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute}
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	asset := ytdlpAsset()

	sums, err := fetch(ctx, client, releaseBase+"SHA2-256SUMS", 1<<20)
	if err != nil {
		return "", fmt.Errorf("download checksums: %w", err)
	}
	want, err := checksumFor(string(sums), asset)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(binDir, "yt-dlp-*.download")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no hace nada si ya se renombró

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseBase+asset, nil)
	if err != nil {
		tmp.Close()
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		tmp.Close()
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		tmp.Close()
		return "", fmt.Errorf("download yt-dlp: HTTP %d", resp.StatusCode)
	}
	hash := sha256.New()
	// 200 MB de techo: el ejecutable ronda los 20 MB.
	if _, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(resp.Body, 200<<20)); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); !strings.EqualFold(got, want) {
		return "", ErrChecksum
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return "", err
	}
	final := filepath.Join(binDir, exeName("yt-dlp"))
	// En Windows Rename no sobrescribe un archivo existente.
	_ = os.Remove(final)
	if err := os.Rename(tmpPath, final); err != nil {
		return "", err
	}
	return final, nil
}

func fetch(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// checksumFor busca el hash de asset en un SHA2-256SUMS ("<hash>  <nombre>").
func checksumFor(sums, asset string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(sums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset && len(fields[0]) == 64 {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no checksum for %s", asset)
}
