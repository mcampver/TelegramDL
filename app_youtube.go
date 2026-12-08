package main

// Bindings de Wails para YouTube. Hacen lo mismo que /api/youtube/*; el panel
// los usa cuando corre dentro de la ventana nativa (window.go.main.App) y cae
// a la API REST cuando se abre en un navegador o en remoto.

import (
	"context"
	"errors"

	"tgdown/pkg/youtube"
)

var errYouTubeNotReady = errors.New("YouTube service not ready")

func (a *App) youtubeService() (*youtube.Service, error) {
	if a.youtube == nil {
		return nil, errYouTubeNotReady
	}
	return a.youtube, nil
}

// userError devuelve el error con el texto traducido que se enseña en el panel.
func userError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(youtube.UserMessage(err))
}

// YouTubeStatus informa de los ejecutables instalados.
func (a *App) YouTubeStatus() (youtube.Binaries, error) {
	svc, err := a.youtubeService()
	if err != nil {
		return youtube.Binaries{}, err
	}
	return svc.Status(context.Background()), nil
}

// YouTubeInstall instala o actualiza yt-dlp.
func (a *App) YouTubeInstall() (youtube.Binaries, error) {
	svc, err := a.youtubeService()
	if err != nil {
		return youtube.Binaries{}, err
	}
	b, err := svc.Install(context.Background())
	return b, userError(err)
}

// YouTubeProbe lee el título, la duración y las calidades de un vídeo.
func (a *App) YouTubeProbe(url string) (youtube.VideoInfo, error) {
	svc, err := a.youtubeService()
	if err != nil {
		return youtube.VideoInfo{}, err
	}
	info, err := svc.Probe(context.Background(), url)
	return info, userError(err)
}

// YouTubeLog devuelve las últimas líneas de yt-dlp de una descarga.
func (a *App) YouTubeLog(id string, lines int) (youtube.TaskLogView, error) {
	svc, err := a.youtubeService()
	if err != nil {
		return youtube.TaskLogView{}, err
	}
	view, _ := svc.TaskLog(id, lines)
	return view, nil
}

// YouTubeDownload encola la descarga de un vídeo, entera o en partes.
func (a *App) YouTubeDownload(req youtube.QueueRequest) (youtube.QueueResult, error) {
	svc, err := a.youtubeService()
	if err != nil {
		return youtube.QueueResult{}, err
	}
	res, err := svc.Queue(context.Background(), req)
	return res, userError(err)
}
