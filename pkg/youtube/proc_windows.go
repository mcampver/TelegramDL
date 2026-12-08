//go:build windows

package youtube

import (
	"os/exec"
	"strconv"
	"syscall"
)

// createNoWindow evita que yt-dlp y ffmpeg abran una consola visible al
// lanzarse desde la app de escritorio (que no tiene consola propia).
const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// prepareKill hace que cancelar el contexto mate el árbol entero. yt-dlp.exe
// es un ejecutable de PyInstaller: el proceso que lanzamos arranca otro con
// Python y este, a su vez, ffmpeg. Matar solo el primero dejaría los otros
// descargando y con el archivo abierto; taskkill /T se lleva todo el árbol.
func prepareKill(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		hideWindow(kill)
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
