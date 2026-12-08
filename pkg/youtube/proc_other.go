//go:build !windows

package youtube

import (
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) {
	// Grupo de procesos propio para poder matar yt-dlp y su ffmpeg juntos.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// prepareKill hace que cancelar el contexto mate el grupo de procesos entero
// (yt-dlp y el ffmpeg que haya lanzado).
func prepareKill(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
